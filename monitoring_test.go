package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMonitoringSnapshot(t *testing.T) {
	a := testApp(t)
	a.started = time.Now().Add(-time.Minute)
	for _, id := range []int64{1, 2, 3, 4} {
		if err := a.store.addTopic(id, "https://rutracker.org/forum/viewtopic.php?t="+string(rune('0'+id))); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := a.store.topics()
	var one Topic
	for _, v := range list {
		if v.ID == 1 {
			one = v
		}
	}
	if err := a.store.success(one, "private title", "v1", "one.torrent", "private notification", true); err != nil {
		t.Fatal(err)
	}
	list, _ = a.store.topics()
	for _, v := range list {
		if v.ID == 1 {
			one = v
		}
	}
	if err := a.store.success(one, "private title", "v1", "one.torrent", "unchanged", true); err != nil {
		t.Fatal(err)
	}
	if err := a.store.failure(Topic{ID: 2, Title: "secret"}, "secret error", false); err != nil {
		t.Fatal(err)
	}
	a.store.Exec(`UPDATE topics SET paused=1,error='private paused error' WHERE id=3`)
	a.store.Exec(`UPDATE topics SET checked=? WHERE id=2`, time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339))
	if err := a.store.recordMetrics(map[string]int64{"scheduler.runs_total": 2}, map[string]int64{"scheduler.last_duration_ms": 1250}); err != nil {
		t.Fatal(err)
	}
	m, err := a.monitoring(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Topics.Total != 4 || m.Topics.Active != 3 || m.Topics.Paused != 1 || m.Topics.Errors != 2 || m.Topics.ActiveErrors != 1 || m.Topics.Unchecked != 1 || m.Topics.Stale != 1 {
		t.Fatalf("incorrect topics: %+v", m.Topics)
	}
	if m.Tracker.Checks != 3 || m.Tracker.Errors != 1 || m.Tracker.Downloads != 1 {
		t.Fatalf("incorrect tracker: %+v", m.Tracker)
	}
	if m.Telegram.Pending != 1 || m.Scheduler.Runs != 2 || m.Scheduler.Duration != 1.25 || m.Service.Uptime < 59 {
		t.Fatalf("incorrect metrics: %+v", m)
	}
	data, _ := json.Marshal(m)
	for _, secret := range []string{"private", "secret", "one.torrent", "viewtopic"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("sensitive data exposed: %s", secret)
		}
	}
}
func TestMonitoringAccess(t *testing.T) {
	a := testApp(t)
	a.config.Password = "admin-password"
	a.config.MonitoringToken = "read-only-token"
	h := a.handler()
	call := func(method, path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/api/monitoring", "/healthz"} {
		if w := call("GET", path, ""); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
		if w := call("GET", path, "wrong"); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
		if w := call("GET", path, "read-only-token"); w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/api/check", "/api/topics", "/api/telegram/test", "/api/qbittorrent/test", "/api/qbittorrent/retry", "/api/topics/123/client"} {
		if w := call("POST", path, "read-only-token"); w.Code != 403 {
			t.Fatal("monitoring token allowed write", path, w.Code)
		}
	}
	if w := call("GET", "/api/topics", "read-only-token"); w.Code != 403 {
		t.Fatal("monitoring token exposed topics", w.Code)
	}
	a.config.MonitoringToken = ""
	if w := call("GET", "/api/monitoring", "read-only-token"); w.Code != 401 {
		t.Fatal("disabled token worked")
	}
}
func TestMonitoringDatabaseFailure(t *testing.T) {
	a := testApp(t)
	a.store.Close()
	for _, path := range []string{"/healthz", "/api/monitoring"} {
		r := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if w.Code != 503 {
			t.Fatal(path, w.Code)
		}
	}
}
func TestMonitoringPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "monitor.sqlite")
	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.addTopic(1, "https://rutracker.org/forum/viewtopic.php?t=1"); err != nil {
		t.Fatal(err)
	}
	list, _ := s.topics()
	if err = s.success(list[0], "Test", "version", "one.torrent", "Saved", true); err != nil {
		t.Fatal(err)
	}
	var id int64
	s.QueryRow(`SELECT id FROM outbox`).Scan(&id)
	if err = s.deliveryResult(id, "temporary failure", now()); err != nil {
		t.Fatal(err)
	}
	if err = s.deliveryResult(id, "", ""); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := testApp(t)
	a.store = s
	m, err := a.monitoring(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Tracker.Checks != 1 || m.Tracker.Downloads != 1 || m.Telegram.Errors != 1 || m.Telegram.Sent != 1 || m.Telegram.Pending != 0 {
		t.Fatalf("metrics lost on restart: %+v", m)
	}
}
func TestEmptyCheckIsNotTrackerSuccess(t *testing.T) {
	a := testApp(t)
	a.check(context.Background())
	m, err := a.monitoring(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Scheduler.Runs != 1 || m.Scheduler.Finished == 0 || m.Scheduler.Success != 0 || m.Tracker.Checks != 0 {
		t.Fatalf("empty run counted as tracker success: %+v", m)
	}
}

func TestMonitoringDoesNotWaitForBrowser(t *testing.T) {
	a := testApp(t)
	a.browser = &Browser{}
	a.browser.mu.Lock()
	defer a.browser.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := a.monitoring(context.Background()); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("monitoring waited for browser lock")
	}
}
