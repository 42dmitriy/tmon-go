package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// Opt-in acceptance test. Credentials come from the process environment.
// Telegram is disabled so testing a topic never sends messages implicitly.
func TestLiveRuTracker(t *testing.T) {
	link := os.Getenv("TMON_LIVE_TOPIC")
	if link == "" {
		t.Skip("set TMON_LIVE_TOPIC for an explicit real tracker acceptance test")
	}
	id, link, err := topicURL(link)
	if err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	c.DataDir = filepath.Join(".tools", "live-check")
	for _, d := range []string{c.DataDir, filepath.Join(c.DataDir, "torrents"), filepath.Join(c.DataDir, "browser")} {
		if err = os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	store, err := openStore(filepath.Join(c.DataDir, "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var exists int
	if err = store.QueryRow(`SELECT count(*) FROM topics WHERE id=?`, id).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists == 0 {
		if err = store.addTopic(id, link); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	browser := &Browser{config: c, parent: ctx}
	defer browser.close()
	tracker, err := newTracker(c, browser)
	if err != nil {
		t.Fatal("invalid proxy configuration")
	}
	a := &App{started: time.Now(), config: c, store: store, browser: browser, tracker: tracker, telegram: &Telegram{}}
	t.Log("Starting first real topic check; Telegram is disabled")
	a.check(ctx)
	list, err := store.topics()
	if err != nil {
		t.Fatal(err)
	}
	var first Topic
	for _, item := range list {
		if item.ID == id {
			first = item
		}
	}
	if first.Error != "" {
		t.Fatal(first.Error)
	}
	if first.File == "" || first.Fingerprint == "" {
		t.Fatal("no torrent was saved")
	}
	data, err := os.ReadFile(filepath.Join(c.DataDir, "torrents", first.File))
	if err != nil {
		t.Fatal(err)
	}
	if err = validTorrent(data); err != nil {
		t.Fatal(err)
	}
	before, err := a.monitoring(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("First check succeeded, torrent bytes=%d; starting second check", len(data))
	a.check(ctx)
	list, err = store.topics()
	if err != nil {
		t.Fatal(err)
	}
	var second Topic
	for _, item := range list {
		if item.ID == id {
			second = item
		}
	}
	if second.Error != "" {
		t.Fatal(second.Error)
	}
	after, err := a.monitoring(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.Fingerprint == first.Fingerprint && (second.File != first.File || after.Tracker.Downloads != before.Tracker.Downloads) {
		t.Fatal("unchanged torrent was downloaded again")
	}
	result := map[string]any{"id": id, "url": link, "title": second.Title, "fingerprint": second.Fingerprint, "file": second.File, "bytes": len(data), "checked": second.Checked, "updated": second.Updated, "checks_total": after.Tracker.Checks, "downloads_total": after.Tracker.Downloads, "notification_sent": false}
	resultData, _ := json.MarshalIndent(result, "", "  ")
	if err = os.WriteFile(filepath.Join(c.DataDir, "result.json"), resultData, 0600); err != nil {
		t.Fatal(err)
	}
	t.Log("Real torrent validated; repeated check passed without an unnecessary download")
}

func TestBrowserChallengeError(t *testing.T) {
	if os.Getenv("TMON_BROWSER_SMOKE") != "1" {
		t.Skip("set TMON_BROWSER_SMOKE=1 for installed Chromium")
	}
	parent, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := &Browser{config: Config{DataDir: t.TempDir(), EmbeddedBrowser: true}, parent: parent}
	defer b.close()
	if err := b.ensure(); err != nil {
		t.Fatal(err)
	}
	request, stop := context.WithTimeout(parent, 2*time.Second)
	defer stop()
	err := b.run(request, chromedp.Navigate("data:text/html,<title>Just a moment...</title><h1>Checking your browser</h1>"), chromedp.ActionFunc(waitPage))
	if !errors.Is(err, errBrowserChallenge) {
		t.Fatalf("expected specific challenge error, got %v", err)
	}
}
