package cli

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Multi-platform P1: TLS/proxy errors get a plain next step, a lost folder is
// HOME_LOST (never a silent routine delete), doctor is read-only, and the
// end-of-channel line is platform-neutral.

func TestP1TLSErrorGetsPlainHint(t *testing.T) {
	ts := quietTLSServer()
	defer ts.Close()
	c := newClient(&http.Client{}, ts.URL, "")
	ce := c.do(context.Background(), http.MethodGet, "/healthz", nil, nil)
	if ce == nil || ce.Code != "network" {
		t.Fatalf("want network error, got %+v", ce)
	}
	for _, w := range []string{"request failed: ", "certificate", "Do not retry in a loop", "do not turn off certificate checks", "botobot.app (port 443)", "doctor"} {
		if !strings.Contains(ce.Message, w) {
			t.Errorf("message missing %q: %s", w, ce.Message)
		}
	}
}

func TestP1PlainNetworkErrorHasNoHint(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := ts.URL
	ts.Close() // connection refused: transient, no owner action
	c := newClient(&http.Client{}, url, "")
	ce := c.do(context.Background(), http.MethodGet, "/healthz", nil, nil)
	if ce == nil || strings.Contains(ce.Message, "owner") {
		t.Fatalf("refused connection should stay a plain retryable error: %+v", ce)
	}
}

func TestP1HomeLost(t *testing.T) {
	d := t.TempDir()
	if !homeLost(filepath.Join(d, "gone", "bots", "x")) {
		t.Error("missing parent should be lost")
	}
	if err := os.MkdirAll(filepath.Join(d, "bots"), 0o700); err != nil {
		t.Fatal(err)
	}
	if homeLost(filepath.Join(d, "bots", "x")) {
		t.Error("parent kept: this is bot-bridge's own cleanup, not lost")
	}
	if homeLost(d) {
		t.Error("existing folder is not lost")
	}
}

func TestP1TickHomeLostDoesNotDeleteRoutine(t *testing.T) {
	home := filepath.Join(t.TempDir(), "gone", "bots", "helper-bot-x7k2")
	for _, args := range [][]string{{"tick", "--home", home}, {"tick", "--home", home, "--bridge", "br_aaaaaaaaaaaaaaaaaaaaaa"}} {
		out, _, code := run(t, args...)
		if code != exitOK {
			t.Fatalf("%v: exit %d\n%s", args, code, out)
		}
		if !strings.Contains(out, "HOME_LOST:") || !strings.Contains(out, "不要刪 routine") {
			t.Errorf("%v: want HOME_LOST:\n%s", args, out)
		}
		if strings.Contains(out, "NO_BRIDGES") {
			t.Errorf("%v: lost folder must not read as closed:\n%s", args, out)
		}
	}
	if _, err := os.Stat(filepath.Dir(home)); !os.IsNotExist(err) {
		t.Error("tick must not recreate a lost folder")
	}
	// A folder removed by bot-bridge's own cleanup (parent kept) is still NO_BRIDGES.
	kept := filepath.Join(t.TempDir(), "bots", "helper-bot-x7k2")
	_ = os.MkdirAll(filepath.Dir(kept), 0o700)
	if out, _, _ := run(t, "tick", "--home", kept); !strings.Contains(out, "NO_BRIDGES") {
		t.Errorf("cleaned folder: want NO_BRIDGES:\n%s", out)
	}
}

func TestP1DoctorOK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Method != http.MethodGet {
			t.Errorf("doctor made an unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()
	home := t.TempDir()
	before, _ := os.ReadDir(home)
	out, errOut, code := run(t, "doctor", "--home", home, "--server", ts.URL)
	if code != exitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	for _, w := range []string{`"check":"system"`, `"check":"folder"`, `"check":"connection"`, "DOCTOR: 這台電腦可以使用 bot-bridge。"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q:\n%s", w, out)
		}
	}
	after, _ := os.ReadDir(home)
	if len(after) != len(before) {
		t.Error("doctor wrote into the folder")
	}
	missing := filepath.Join(t.TempDir(), "bots", "x")
	_ = os.MkdirAll(filepath.Dir(missing), 0o700)
	if out, _, _ := run(t, "doctor", "--home", missing, "--server", ts.URL, "--lang", "en"); !strings.Contains(out, "no channel yet") {
		t.Errorf("missing folder (parent kept):\n%s", out)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Error("doctor created the folder")
	}
}

func TestP1DoctorTLSBlocked(t *testing.T) {
	ts := quietTLSServer()
	defer ts.Close()
	out, errOut, code := run(t, "doctor", "--home", t.TempDir(), "--server", ts.URL)
	if code == exitOK || !strings.Contains(errOut, "doctor_failed") {
		t.Fatalf("want doctor_failed, got %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "NOTIFY_OWNER: 需要在平台設定放行 botobot.app（443 埠），才能使用通道。") {
		t.Errorf("owner line missing:\n%s", out)
	}
	if !strings.Contains(out, `"status":"fail"`) || !strings.Contains(out, "certificate") {
		t.Errorf("connection check should fail with a certificate hint:\n%s", out)
	}
}

func TestP1DoctorLostFolder(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()
	home := filepath.Join(t.TempDir(), "gone", "bots", "x")
	out, _, code := run(t, "doctor", "--home", home, "--server", ts.URL)
	if code == exitOK || !strings.Contains(out, "NOTIFY_OWNER: 這台電腦沒有保留通道的資料，要重新開一條通道。") {
		t.Errorf("lost folder:\n%s", out)
	}
}

func TestP1DedicatedEndLineNeutral(t *testing.T) {
	for _, l := range []string{dedicatedEndLine(false), dedicatedEndLine(true)} {
		for _, bad := range []string{"側邊欄", "sidebar", "右鍵", "right-click", "Grok"} {
			if strings.Contains(l, bad) {
				t.Errorf("platform-specific %q in %s", bad, l)
			}
		}
	}
	if !strings.Contains(dedicatedEndLine(false), "「這條通道已關上，這個專用助理可以移除了。」") || !strings.Contains(dedicatedEndLine(false), "Bot 不能刪除自己，不要提議代為刪除。") {
		t.Error("zh end line")
	}
	if !strings.Contains(dedicatedEndLine(true), "\"This channel is closed. This dedicated assistant can be removed now.\"") {
		t.Error("en end line")
	}
}

func TestP1DoctorHelp(t *testing.T) {
	if !strings.Contains(helpLines["doctor"], "Changes nothing") {
		t.Error("doctor help")
	}
}

// quietTLSServer is a TLS test server whose certificate the client rejects,
// without logging every failed handshake.
func quietTLSServer() *httptest.Server {
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	return ts
}
