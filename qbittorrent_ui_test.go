package main

import (
	"context"
	"github.com/chromedp/chromedp"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestQBittorrentUIBrowser(t *testing.T) {
	if os.Getenv("TMON_UI_SMOKE") != "1" {
		t.Skip("set TMON_UI_SMOKE=1 for UI verification")
	}
	hash, _ := torrentInfoHash(fixtureTorrent)
	present := false
	qserver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/version":
			w.Write([]byte("v5.1.0"))
		case "/api/v2/torrents/info":
			if present {
				reply(w, 200, []map[string]string{{"hash": hash}})
			} else {
				w.Write([]byte("[]"))
			}
		case "/api/v2/torrents/add":
			present = true
			w.Write([]byte("Ok."))
		default:
			http.NotFound(w, r)
		}
	}))
	defer qserver.Close()
	a := testApp(t)
	a.config.DataDir = t.TempDir()
	a.qbit = newQBittorrent(Config{QbitURL: qserver.URL, QbitPaused: true})
	os.MkdirAll(filepath.Join(a.config.DataDir, "torrents"), 0700)
	os.WriteFile(filepath.Join(a.config.DataDir, "torrents", "file.torrent"), fixtureTorrent, 0600)
	a.store.addTopic(123, "https://rutracker.org/forum/viewtopic.php?t=123")
	topics, _ := a.store.topics()
	a.store.saveSuccess(topics[0], "Тестовая раздача", "v1", "file.torrent", "Initial", false, true)
	server := httptest.NewServer(a.handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	b := &Browser{config: Config{DataDir: t.TempDir(), EmbeddedBrowser: true}, parent: ctx}
	defer b.close()
	if err := b.ensure(); err != nil {
		t.Fatal(err)
	}
	if err := b.run(ctx, chromedp.EmulateViewport(1440, 1050), chromedp.Navigate(server.URL), chromedp.WaitVisible(`[data-action="send-client"]`, chromedp.ByQuery), chromedp.Click(`[data-view="settings"]`, chromedp.ByQuery), chromedp.WaitVisible("#qbit-test", chromedp.ByQuery), chromedp.Click("#qbit-test", chromedp.ByQuery), chromedp.Poll(`document.querySelector('#qbit-result').textContent.includes('v5.1.0')`, nil)); err != nil {
		t.Fatal(err)
	}
	var screenshot []byte
	if err := b.run(ctx, chromedp.FullScreenshot(&screenshot, 90)); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(".tools/previews", 0755)
	os.WriteFile(".tools/previews/qbittorrent-settings.png", screenshot, 0644)
	if err := b.run(ctx, chromedp.Click(`[data-view="topics"]`, chromedp.ByQuery), chromedp.WaitVisible(`[data-action="send-client"]`, chromedp.ByQuery), chromedp.Click(`[data-action="send-client"]`, chromedp.ByQuery), chromedp.Poll(`document.querySelector('#toast').textContent.includes('очередь qBittorrent')`, nil)); err != nil {
		t.Fatal(err)
	}
	a.deliverClient(ctx)
	if err := b.run(ctx, chromedp.Poll(`Array.from(document.querySelectorAll('.topic-meta')).some(x=>x.textContent==='В qBittorrent')`, nil), chromedp.EmulateViewport(390, 844), chromedp.FullScreenshot(&screenshot, 90)); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(".tools/previews/qbittorrent-mobile.png", screenshot, 0644)
	var overflow bool
	if err := b.run(ctx, chromedp.Evaluate(`document.documentElement.scrollWidth>innerWidth`, &overflow)); err != nil {
		t.Fatal(err)
	}
	if overflow {
		t.Fatal("qBittorrent row actions overflow the mobile layout")
	}
}
