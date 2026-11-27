package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Explicit acceptance test: user-selected topic, real qBittorrent, stopped add.
// It never sends Telegram and never changes an already existing torrent's state.
func TestLiveQBittorrent(t *testing.T) {
	if os.Getenv("TMON_LIVE_QBIT") != "1" {
		t.Skip("set TMON_LIVE_QBIT=1 and TMON_LIVE_TOPIC for real qBittorrent acceptance")
	}
	id, link, err := topicURL(os.Getenv("TMON_LIVE_TOPIC"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.QbitURL == "" {
		t.Fatal("QBITTORRENT_URL is required")
	}
	c.QbitPaused = true
	c.DataDir = filepath.Join(".tools", "qbit-live-check", strconv.FormatInt(id, 10))
	for _, dir := range []string{c.DataDir, filepath.Join(c.DataDir, "torrents")} {
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	q := newQBittorrent(c)
	probe, stop := context.WithTimeout(ctx, 15*time.Second)
	version, err := q.check(probe)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("qBittorrent authenticated: %s", version)
	store, err := openStore(filepath.Join(c.DataDir, "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var exists int
	store.QueryRow(`SELECT count(*) FROM topics WHERE id=?`, id).Scan(&exists)
	if exists == 0 {
		if err = store.addTopic(id, link); err != nil {
			t.Fatal(err)
		}
	}
	browser := &Browser{config: c, parent: ctx}
	defer browser.close()
	tracker, err := newTracker(c, browser)
	if err != nil {
		t.Fatal("invalid tracker proxy configuration")
	}
	a := &App{started: time.Now(), config: c, store: store, browser: browser, tracker: tracker, qbit: q, telegram: &Telegram{}}
	a.check(ctx)
	topics, err := store.topics()
	if err != nil {
		t.Fatal(err)
	}
	if len(topics) != 1 || topics[0].Error != "" || topics[0].File == "" {
		t.Fatalf("topic check failed: %+v", topics)
	}
	topic := topics[0]
	data, err := os.ReadFile(filepath.Join(c.DataDir, "torrents", topic.File))
	if err != nil {
		t.Fatal(err)
	}
	hash, err := torrentInfoHash(data)
	if err != nil {
		t.Fatal(err)
	}
	wasPresent, err := q.contains(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.enqueueLatestClient(id); err != nil {
		t.Fatal(err)
	}
	a.deliverClient(ctx)
	topics, err = store.topics()
	if err != nil {
		t.Fatal(err)
	}
	if topics[0].ClientState != "sent" || topics[0].ClientHash != hash {
		t.Fatalf("client did not confirm torrent: state=%s error=%s", topics[0].ClientState, topics[0].ClientError)
	}
	var state string
	for i := 0; i < 6; i++ {
		body, e := q.request(ctx, http.MethodGet, "/api/v2/torrents/info?hashes="+url.QueryEscape(hash), "", nil)
		if e != nil {
			t.Fatal(e)
		}
		var list []struct {
			Hash  string `json:"hash"`
			State string `json:"state"`
		}
		if e = json.Unmarshal(body, &list); e != nil {
			t.Fatal("invalid torrent info response")
		}
		for _, item := range list {
			if strings.EqualFold(item.Hash, hash) {
				state = item.State
			}
		}
		if wasPresent || strings.HasPrefix(state, "stopped") || strings.HasPrefix(state, "paused") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
	if state == "" {
		t.Fatal("torrent is absent from qBittorrent")
	}
	if !wasPresent && !strings.HasPrefix(state, "stopped") && !strings.HasPrefix(state, "paused") {
		t.Fatalf("new torrent was not confirmed stopped: %s", state)
	}
	duplicate, err := q.add(ctx, data)
	if err != nil || !duplicate.AlreadyPresent {
		t.Fatal("duplicate was not detected", err)
	}
	result := map[string]any{"topic_id": id, "hash": hash, "qbittorrent_version": version, "state": state, "was_already_present": wasPresent, "bytes": len(data), "file": topic.File, "duplicate_detected": true, "telegram_sent": false, "checked_at": now()}
	metadata, _ := json.MarshalIndent(result, "", "  ")
	if err = os.WriteFile(filepath.Join(c.DataDir, "result.json"), metadata, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("Real delivery confirmed: bytes=%d state=%s already_present=%t; duplicate detected", len(data), state, wasPresent)
}
