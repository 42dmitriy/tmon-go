package main

import (
	"context"
	"github.com/chromedp/chromedp"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSettingsUIBrowser(t *testing.T) {
	if os.Getenv("TMON_UI_SMOKE") != "1" {
		t.Skip("set TMON_UI_SMOKE=1 for UI verification")
	}
	a := settingsApp(t)
	a.config.TrackerLogin = "initial"
	a.config.TrackerPassword = "retained-secret"
	server := httptest.NewServer(a.handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	b := &Browser{config: Config{DataDir: t.TempDir(), EmbeddedBrowser: true}, parent: ctx}
	defer b.close()
	if err := b.ensure(); err != nil {
		t.Fatal(err)
	}
	if err := b.run(ctx, chromedp.EmulateViewport(1440, 1100), chromedp.Navigate(server.URL), chromedp.Click(`[data-view="settings"]`, chromedp.ByQuery), chromedp.Poll(`document.querySelector('#settings-save').disabled===false`, nil), chromedp.SetValue(`#cfg-tracker_login`, "updated", chromedp.ByQuery), chromedp.SetValue(`#cfg-proxy`, "socks5h://proxy.example:1080", chromedp.ByQuery), chromedp.SetValue(`#cfg-proxy_user`, "alice", chromedp.ByQuery), chromedp.SetValue(`#cfg-proxy_password`, "local-fixture-password", chromedp.ByQuery), chromedp.SetValue(`#cfg-interval`, "10m", chromedp.ByQuery), chromedp.Click(`#settings-save`, chromedp.ByQuery), chromedp.Poll(`document.querySelector('#settings-result').textContent.includes('сохранены и применены')`, nil)); err != nil {
		t.Fatal(err)
	}
	if err := b.run(ctx, chromedp.Poll(`document.querySelector('#cfg-proxy_check_url').value==='https://ifconfig.co/ip'`, nil), chromedp.SetValue(`#cfg-proxy_check_url`, "https://ip.example/check?format=json", chromedp.ByQuery), chromedp.Click(`#settings-save`, chromedp.ByQuery), chromedp.Poll(`document.querySelector('#cfg-proxy_check_url').value==='https://ip.example/check?format=json' && document.querySelector('#settings-result').textContent.includes('сохранены и применены')`, nil)); err != nil {
		t.Fatal(err)
	}
	a.configMu.RLock()
	valid := a.config.TrackerLogin == "updated" && a.config.TrackerPassword == "retained-secret" && a.config.Interval == 10*time.Minute && a.config.ProxyCheckURL == "https://ip.example/check?format=json"
	a.configMu.RUnlock()
	if !valid {
		t.Fatal("editor did not apply settings")
	}
	var leaked bool
	if err := b.run(ctx, chromedp.Evaluate(`document.querySelector('#cfg-proxy_password').value!=='' || document.querySelector('#cfg-tracker_password').value!==''`, &leaked)); err != nil || leaked {
		t.Fatal("secret returned into form", err)
	}
	var screenshot []byte
	os.MkdirAll(".tools/previews", 0755)
	if err := b.run(ctx, chromedp.FullScreenshot(&screenshot, 90)); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(".tools/previews", "settings-desktop.png"), screenshot, 0644)
	if err := b.run(ctx, chromedp.Reload(), chromedp.Click(`[data-view="settings"]`, chromedp.ByQuery), chromedp.Poll(`document.querySelector('#cfg-tracker_login').value==='updated'`, nil), chromedp.EmulateViewport(390, 844), chromedp.FullScreenshot(&screenshot, 90)); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(".tools/previews", "settings-mobile.png"), screenshot, 0644)
	var overflow bool
	if err := b.run(ctx, chromedp.Evaluate(`document.documentElement.scrollWidth>innerWidth`, &overflow)); err != nil || overflow {
		t.Fatal("settings overflow on mobile", err)
	}
}
