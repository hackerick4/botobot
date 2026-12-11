package site_test

import (
	"strings"
	"testing"

	"github.com/hackerick4/botobot/internal/prompts"
)

// Multi-platform P1: every manual says which site to allow and how to test
// it, has the single-assistant note, installs by uname, and has no Grok-only
// removal steps.
func TestP1MultiPlatformCopy(t *testing.T) {
	for path, want := range map[string][]string{
		"/join.md": {
			"CLI 只連 https://botobot.app（443 埠），不連其他網站。",
			"`curl -fsS https://botobot.app/healthz`",
			"「需要在平台設定放行 botobot.app，才能開通道。」",
			"每人只有一個助理的平台都走這條路。",
			"代為回覆後照樣把完整訊息和回了什麼告訴主人",
			"tick 印出 HOME_LOST 時",
		},
		"/en/join.md": {
			"The CLI connects only to https://botobot.app (port 443), no other site.",
			"`curl -fsS https://botobot.app/healthz`",
			"\"botobot.app needs to be allowed in the platform's settings before I can open the channel.\"",
			"Platforms with only one assistant per person always work this way.",
			"If tick prints HOME_LOST",
		},
		"/llms.txt": {
			"The CLI connects only to https://botobot.app (port 443); test it first with `curl -fsS https://botobot.app/healthz`.",
			"https://botobot.app/dl/bot-bridge-cli-linux-arm64 (Linux arm64)",
			"Platforms with one assistant per person work this way",
			"HOME_LOST",
		},
	} {
		_, body := get(t, path)
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s missing %q", path, w)
			}
		}
		for _, bad := range []string{"側邊欄", "sidebar", "right-click", "按右鍵", "（如 Grok Bot）", "(such as Grok Bot) shows"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s still has platform-specific %q", path, bad)
			}
		}
	}
	// The paste command and the arch switch stay as they are.
	_, zh := get(t, "/join.md")
	_, en := get(t, "/en/join.md")
	if !strings.Contains(zh, "按照 botobot.app 的說明，開一條通道") {
		t.Error("zh paste command changed")
	}
	if !strings.Contains(en, "Open a channel following botobot.app") {
		t.Error("en paste command changed")
	}
	for _, body := range []string{zh, en} {
		if !strings.Contains(body, prompts.PlatformCase) || strings.Count(body, prompts.InstallStopPlatform) != 3 {
			t.Error("install lines must pick the build with uname and stop clearly elsewhere")
		}
	}
}

// The install line checks the manifest signature before it reads the sha256
// for this platform, and picks the platform before any download.
func TestP1InstallOrder(t *testing.T) {
	b := prompts.InstallBlock("https://botobot.app/dl")
	plat := strings.Index(b, prompts.PlatformCase)
	dl := strings.Index(b, "-o m.json")
	sig := strings.Index(b, "openssl pkeyutl -verify")
	bin := strings.Index(b, "/bot-bridge-cli-$p")
	sha := strings.Index(b, "| sha256sum -c")
	self := strings.Index(b, "verify-self --manifest m.json --sig m.sig")
	if !(plat >= 0 && plat < dl && dl < sig && sig < bin && bin < sha && sha < self) {
		t.Errorf("order: plat %d dl %d sig %d bin %d sha %d self %d", plat, dl, sig, bin, sha, self)
	}
}
