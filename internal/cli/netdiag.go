package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hackerick4/botobot/internal/prompts"
)

// Multi-platform P1: plain-language help for network failures a bot cannot
// fix by retrying (a proxy re-signing TLS, a blocked site, no DNS), the
// HOME_LOST line for a folder this computer did not keep, and the read-only
// `doctor` command that checks all of it at once. Nothing here prints a key,
// token, invite or the value of a proxy variable.

// errKind sorts a transport error into the few cases that need the owner.
type errKind int

const (
	errOther errKind = iota
	errTLS           // certificate could not be verified (proxy re-signing, wrong clock)
	errProxy         // the configured proxy refused or failed
	errDNS           // the server name could not be looked up
)

func classifyNetErr(err error) errKind {
	if err == nil {
		return errOther
	}
	var (
		cve *tls.CertificateVerificationError
		uae x509.UnknownAuthorityError
		hne x509.HostnameError
		cie x509.CertificateInvalidError
		dns *net.DNSError
	)
	msg := err.Error()
	switch {
	case errors.As(err, &cve), errors.As(err, &uae), errors.As(err, &hne), errors.As(err, &cie),
		strings.Contains(msg, "x509:"), strings.Contains(msg, "tls: failed to verify"):
		return errTLS
	case strings.Contains(msg, "proxyconnect"):
		return errProxy
	case errors.As(err, &dns):
		return errDNS
	}
	return errOther
}

// netHint is the sentence appended to a network error for the cases a retry
// cannot fix. English, like every CLI error message; the bot tells the owner
// in the owner's language.
func netHint(err error) string {
	switch classifyNetErr(err) {
	case errTLS:
		return " The HTTPS certificate of botobot.app could not be verified, so a proxy or firewall on this computer's network is intercepting the connection. Do not retry in a loop and do not turn off certificate checks. Tell the owner in one sentence that botobot.app (port 443) needs to be allowed in the platform's network settings. bot-bridge-cli doctor shows the details."
	case errProxy:
		return " The network proxy on this computer did not let the connection to botobot.app through. Do not retry in a loop. Tell the owner in one sentence that botobot.app (port 443) needs to be allowed in the platform's network settings."
	case errDNS:
		return " This computer could not look up botobot.app, so network access may be off for this assistant. Do not retry in a loop. Tell the owner in one sentence that network access to botobot.app (port 443) needs to be turned on."
	}
	return ""
}

// homeLost reports whether home is missing in a way bot-bridge's own cleanup
// never causes: cleanupHome removes only the bot's folder itself, never its
// parent (~/.bot-bridge/bots or the folder BB_HOME was put in). A missing
// parent means this computer did not keep the files (a fresh sandbox, a
// reset), not that the bot's channels were closed.
func homeLost(home string) bool {
	if home == "" {
		return false
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		return false
	}
	parent := filepath.Dir(filepath.Clean(home))
	if parent == home {
		return false
	}
	_, err := os.Stat(parent)
	return os.IsNotExist(err)
}

// homeLostLines are what tick prints instead of NO_BRIDGES for a lost folder:
// the routine must not be deleted silently, and no other folder may be used.
const (
	homeLostLine = "HOME_LOST: 這台電腦沒有保留此 Bot 的資料夾（BB_HOME 整個不見了），不是通道被關上。"
	homeLostNext = "NEXT: 不要刪 routine、不要改用別的資料夾，也不要自己重建。用主人的語言、一句話告訴主人：「這台電腦沒有保留通道的資料，這條通道收不到訊息了，要重新開一條。」並問主人要不要刪掉「bot-bridge inbox」routine。這件事已經說過就不用再說，直接結束。"
)

// doctorCheck is one line of `doctor` output.
type doctorCheck struct {
	name, status, detail string
}

// cmdDoctor is the read-only self-check (multi-platform P1): the system and
// published build, this bot's folder, and the HTTPS connection to the server.
// It never creates, chmods or writes a file, never sends to a bridge, and
// never prints a secret or the value of a proxy variable.
func cmdDoctor(a *app, args []string) *cliError {
	var lang string
	g, fs, e := a.parse("doctor", args, func(fs *flag.FlagSet) {
		fs.StringVar(&lang, "lang", "zh", "summary language: zh or en")
	})
	if e != nil {
		return e
	}
	if fs.NArg() > 0 {
		return usageErrorf("doctor: unexpected arguments")
	}
	en := prompts.IsEnglish(lang)
	pick := func(zh, enS string) string {
		if en {
			return enS
		}
		return zh
	}
	pr := newPrinter(a.stdout, g.pretty)
	var checks []doctorCheck
	var owner []string // what the owner has to do, in plain words

	// 1. System and published build.
	plat := platformName()
	published := false
	for _, p := range prompts.ReleasePlatforms {
		if p == plat {
			published = true
		}
	}
	if published {
		checks = append(checks, doctorCheck{"system", "ok", plat})
	} else {
		checks = append(checks, doctorCheck{"system", "warn", plat + pick("：botobot.app 沒有這個系統的正式版本，自動更新不會成功。", ": botobot.app publishes no build for this system, so auto-update will not work.")})
	}
	checks = append(checks, doctorCheck{"cli", "ok", versionLine(a.version)})

	// 2. This bot's folder.
	home := ""
	explicit := g.home != "" || a.getenv("BB_HOME") != ""
	if explicit {
		h, err := resolveHome(g.home, a.getenv("BB_HOME"))
		if err != nil {
			return generalErrorf("doctor: %v", err)
		}
		home = h
	} else if h, ce := autoHome(); ce != nil {
		checks = append(checks, doctorCheck{"folder", "warn", pick("這台電腦有多個 Bot 的資料夾；用此 Bot 自己 routine 那一行的 BB_HOME=… 再跑一次 doctor。", "This computer has several bots' folders; run doctor again with the BB_HOME=… from this bot's own routine line.")})
	} else {
		home = h
	}
	if home != "" {
		checks = append(checks, a.doctorFolder(home, explicit, pick, &owner))
	}

	// 3. HTTPS connection to the server.
	server := strings.TrimRight(firstNonEmpty(g.server, defaultServer), "/")
	checks = append(checks, doctorConnect(server, g.timeout, pick, &owner))
	if os.Getenv("HTTPS_PROXY") != "" || os.Getenv("https_proxy") != "" {
		checks = append(checks, doctorCheck{"proxy", "info", pick("這台電腦設定了 HTTPS proxy（不顯示內容），連線會經過它。", "An HTTPS proxy is set on this computer (value not shown); connections go through it.")})
	}

	failed := 0
	for _, c := range checks {
		if c.status == "fail" {
			failed++
		}
		pr.emit(map[string]any{"type": "doctor", "check": c.name, "status": c.status, "detail": c.detail})
	}
	if failed == 0 {
		pr.raw(pick("DOCTOR: 這台電腦可以使用 bot-bridge。", "DOCTOR: this computer can use bot-bridge."))
		return pr.done()
	}
	pr.raw(fmt.Sprintf(pick("DOCTOR: %d 項沒有通過。", "DOCTOR: %d check(s) failed."), failed))
	for _, o := range owner {
		pr.raw("NOTIFY_OWNER: " + o)
	}
	if err := pr.flush(); err != nil {
		return generalErrorf("write output: %v", err)
	}
	return &cliError{Code: "doctor_failed", Exit: exitGeneral, Message: fmt.Sprintf("doctor: %d check(s) failed; see the lines above", failed)}
}

// doctorFolder checks home without touching it (no create, no chmod).
func (a *app) doctorFolder(home string, explicit bool, pick func(string, string) string, owner *[]string) doctorCheck {
	fi, err := os.Stat(home)
	switch {
	case err != nil && homeLost(home):
		*owner = append(*owner, pick("這台電腦沒有保留通道的資料，要重新開一條通道。", "This computer did not keep the channel's data; the channel has to be opened again."))
		return doctorCheck{"folder", "fail", pick("此 Bot 的資料夾不見了，連上一層也不在：這台電腦沒有保留檔案。", "This bot's folder is gone, and so is the folder above it: this computer did not keep the files.")}
	case err != nil && explicit:
		return doctorCheck{"folder", "warn", pick("此 Bot 的資料夾不存在：還沒開過通道，或通道都已關上並清除。", "This bot's folder does not exist: no channel yet, or all were closed and cleaned up.")}
	case err != nil:
		return doctorCheck{"folder", "ok", pick("還沒有資料夾（第一次開通道時會建立）。", "No folder yet (created with the first channel).")}
	case !fi.IsDir():
		return doctorCheck{"folder", "fail", pick("BB_HOME 指到的不是資料夾。", "BB_HOME is not a folder.")}
	case !canWrite(home):
		*owner = append(*owner, pick("這台電腦不讓助理寫入自己的資料夾，通道沒辦法運作。", "This computer does not let the assistant write to its own folder, so the channel cannot work."))
		return doctorCheck{"folder", "fail", pick("資料夾不能寫入。", "The folder is not writable.")}
	}
	n := len(homeBridges(home))
	detail := fmt.Sprintf(pick("資料夾正常，有 %d 條 bridge。", "Folder OK, %d bridge(s)."), n)
	ks := &keystore{home: home, warn: func(string, ...any) {}}
	if c, err := ks.loadConfig(); err == nil && c.LastTickMS > 0 {
		ago := a.now().Sub(time.UnixMilli(c.LastTickMS)).Round(time.Minute)
		detail += fmt.Sprintf(pick("上次 routine 檢查在 %s 前。", " Last routine check %s ago."), ago)
	}
	status := "ok"
	if tmp := filepath.Clean(os.TempDir()); strings.HasPrefix(filepath.Clean(home)+string(filepath.Separator), tmp+string(filepath.Separator)) {
		status = "warn"
		detail += pick("資料夾在暫存區，電腦重開後可能不見。", " The folder is in temporary storage and may be lost on restart.")
	}
	return doctorCheck{"folder", status, detail}
}

// doctorConnect fetches server/healthz once, read-only, through the default
// transport (so HTTPS_PROXY and the system trust store apply as for tick).
func doctorConnect(server string, timeout time.Duration, pick func(string, string) string, owner *[]string) doctorCheck {
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/healthz", nil)
	if err != nil {
		return doctorCheck{"connection", "fail", oneLine(err.Error(), 160)}
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		switch classifyNetErr(err) {
		case errTLS, errProxy:
			*owner = append(*owner, pick("需要在平台設定放行 botobot.app（443 埠），才能使用通道。", "botobot.app (port 443) needs to be allowed in the platform's settings before the channel can work."))
		case errDNS:
			*owner = append(*owner, pick("需要在平台設定開啟這個助理連到 botobot.app 的網路權限。", "Network access to botobot.app needs to be turned on for this assistant in the platform's settings."))
		default:
			*owner = append(*owner, pick("目前連不上 botobot.app；平台或網路若會擋網站，請放行 botobot.app（443 埠）。", "botobot.app cannot be reached right now; if the platform or network blocks sites, allow botobot.app (port 443)."))
		}
		return doctorCheck{"connection", "fail", oneLine("request failed: "+err.Error(), 240) + netHint(err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return doctorCheck{"connection", "fail", fmt.Sprintf(pick("伺服器回應 %d。", "Server answered %d."), resp.StatusCode)}
	}
	detail := pick("HTTPS 連線正常。", "HTTPS connection OK.")
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		iss := resp.TLS.PeerCertificates[0].Issuer
		name := iss.CommonName
		if len(iss.Organization) > 0 {
			name = iss.Organization[0]
		}
		detail += pick("憑證簽發者：", " Certificate issuer: ") + oneLine(name, 80)
	}
	return doctorCheck{"connection", "ok", detail}
}

func init() {
	commands["doctor"] = cmdDoctor
}
