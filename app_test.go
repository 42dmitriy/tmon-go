package main

import (
	"context"
	"encoding/json"
	"github.com/chromedp/chromedp"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := openStore(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func testApp(t *testing.T) *App {
	t.Helper()
	return &App{config: Config{Interval: 30 * time.Minute}, store: testStore(t), run: make(chan struct{}, 1), telegram: &Telegram{client: &http.Client{Timeout: time.Second}}}
}
func TestTopicURL(t *testing.T) {
	valid := []string{"https://rutracker.org/forum/viewtopic.php?t=123", "http://rutracker.org/forum/viewtopic.php?t=123&start=30"}
	for _, raw := range valid {
		id, u, e := topicURL(raw)
		if e != nil || id != 123 || u != "https://rutracker.org/forum/viewtopic.php?t=123" {
			t.Fatalf("%s: %v", raw, e)
		}
	}
	for _, raw := range []string{"https://evil.example/forum/viewtopic.php?t=123", "https://rutracker.org.evil.example/forum/viewtopic.php?t=123", "https://rutracker.org:8080/forum/viewtopic.php?t=123", "https://user@rutracker.org/forum/viewtopic.php?t=123", "https://rutracker.org/forum/viewtopic.php?t=-1", "file:///etc/passwd", "https://rutracker.org/forum/dl.php?t=1"} {
		if _, _, e := topicURL(raw); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
func TestParseTopic(t *testing.T) {
	page := `<h1 id="topic-title">Название &amp; ещё текст</h1><ul class="inlined middot-separated"><li>25-Ноя-26 12:34</li></ul><a href="dl.php?t=123">Скачать</a>`
	title, stamp, err := parseTopic([]byte(page))
	if err != nil || title != "Название & ещё текст" || stamp == "" {
		t.Fatalf("%q %q %v", title, stamp, err)
	}
	_, same, e := parseTopic([]byte(strings.ReplaceAll(page, "Название", "Переименовано")))
	if e != nil || same != stamp {
		t.Fatal("renaming must not trigger a torrent update")
	}
	_, changed, e := parseTopic([]byte(strings.ReplaceAll(page, "12:34", "12:35")))
	if e != nil || changed == stamp {
		t.Fatal("new registration date must trigger update")
	}
	for _, p := range []string{"<title>Just a moment...</title>", "<h1>Вход</h1>", strings.ReplaceAll(page, "25-Ноя-26 12:34", "")} {
		if _, _, e := parseTopic([]byte(p)); e == nil {
			t.Fatal("accepted invalid topic page")
		}
	}
}
func TestTorrentValidation(t *testing.T) {
	for _, data := range []string{"d4:infod4:name4:test6:lengthi123eee", "d4:infod4:name4:test6:lengthi123eee<html>", "<html>login</html>", "d4:info4:fakee", "d4:info", "d3:fooi1ee"} {
		err := validTorrent([]byte(data))
		if data == "d4:infod4:name4:test6:lengthi123eee" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil {
			t.Fatalf("accepted invalid torrent %q", data)
		}
	}
}
func TestUpdateAndNotificationsAreAtomic(t *testing.T) {
	s := testStore(t)
	if err := s.addTopic(123, "https://rutracker.org/forum/viewtopic.php?t=123"); err != nil {
		t.Fatal(err)
	}
	list, _ := s.topics()
	topic := list[0]
	if err := s.success(topic, "Test", "version1", "123.torrent", "Initial", true); err != nil {
		t.Fatal(err)
	}
	list, _ = s.topics()
	if err := s.success(list[0], "Test", "version1", "123.torrent", "Unchanged", true); err != nil {
		t.Fatal(err)
	}
	var count int
	s.QueryRow(`SELECT count(*) FROM outbox`).Scan(&count)
	if count != 1 {
		t.Fatalf("duplicate notification: %d", count)
	}
	list, _ = s.topics()
	if err := s.failure(list[0], "Unavailable", true); err != nil {
		t.Fatal(err)
	}
	list, _ = s.topics()
	if err := s.failure(list[0], "Unavailable", true); err != nil {
		t.Fatal(err)
	}
	s.QueryRow(`SELECT count(*) FROM outbox`).Scan(&count)
	if count != 2 {
		t.Fatalf("duplicate error: %d", count)
	}
	// A failed outbox insert must roll back the topic update.
	s.Exec(`CREATE TRIGGER reject_notification BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT,'test'); END`)
	list, _ = s.topics()
	if err := s.success(list[0], "Test", "version2", "new.torrent", "Updated", true); err == nil {
		t.Fatal("expected transaction failure")
	}
	list, _ = s.topics()
	if list[0].Fingerprint != "version1" {
		t.Fatal("update committed without notification")
	}
}
func TestAPIAuthAndOrigin(t *testing.T) {
	a := testApp(t)
	a.config.Password = "secret"
	h := a.handler()
	call := func(method, path, body, origin, pass string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if pass != "" {
			req.SetBasicAuth("admin", pass)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if r := call("GET", "/api/topics", "", "", ""); r.Code != 401 {
		t.Fatal(r.Code)
	}
	if r := call("POST", "/api/topics", `{"url":"https://rutracker.org/forum/viewtopic.php?t=123"}`, "https://evil.example", "secret"); r.Code != 403 {
		t.Fatal(r.Code)
	}
	if r := call("POST", "/api/topics", `{"url":"https://rutracker.org/forum/viewtopic.php?t=123"}`, "http://localhost", "secret"); r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := call("POST", "/api/topics", `{"url":"https://rutracker.org/forum/viewtopic.php?t=123"}`, "", "secret"); r.Code != 409 {
		t.Fatal(r.Code)
	}
	if r := call("PATCH", "/api/topics/123", `{"paused":true}`, "", "secret"); r.Code != 200 {
		t.Fatal(r.Code)
	}
	if r := call("GET", "/api/topics", "", "", "secret"); !strings.Contains(r.Body.String(), `"paused":true`) {
		t.Fatal(r.Body.String())
	}
	if r := call("POST", "/api/telegram/test", "", "", "secret"); r.Code != 400 {
		t.Fatal("must not queue a test without Telegram config")
	}
	if r := call("DELETE", "/api/topics/123", "", "", "secret"); r.Code != 200 {
		t.Fatal(r.Code)
	}
}
func TestTelegramQueueRetry(t *testing.T) {
	a := testApp(t)
	calls := 0
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/botTEST/sendMessage" {
			t.Error("wrong endpoint")
		}
		json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.WriteHeader(429)
			w.Write([]byte(`{"ok":false,"parameters":{"retry_after":90}}`))
			return
		}
		w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer server.Close()
	a.telegram = &Telegram{token: "TEST", chat: "123", thread: 42, endpoint: server.URL, client: server.Client()}
	a.store.Exec(`INSERT INTO outbox(body) VALUES('hello')`)
	a.deliver(context.Background())
	var attempts int
	var next, msg string
	a.store.QueryRow(`SELECT attempts,next_attempt,error FROM outbox`).Scan(&attempts, &next, &msg)
	if attempts != 1 || next == "" || strings.Contains(msg, "TEST") {
		t.Fatal(attempts, next, msg)
	}
	a.deliver(context.Background())
	if calls != 1 {
		t.Fatal("retry ignored delay")
	}
	a.store.Exec(`UPDATE outbox SET next_attempt=''`)
	a.deliver(context.Background())
	var n int
	a.store.QueryRow(`SELECT count(*) FROM outbox`).Scan(&n)
	if n != 0 || calls != 2 {
		t.Fatal("notification was not delivered")
	}
	if payload["message_thread_id"] != float64(42) {
		t.Fatal(payload)
	}
}
func TestBrowserSmoke(t *testing.T) {
	if os.Getenv("TMON_BROWSER_SMOKE") != "1" {
		t.Skip("set TMON_BROWSER_SMOKE=1 to exercise installed Chromium")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := &Browser{config: Config{DataDir: t.TempDir(), EmbeddedBrowser: true}, parent: ctx}
	defer b.close()
	if err := b.ensure(); err != nil {
		t.Fatal(err)
	}
	var text string
	if err := b.run(ctx, chromedp.Navigate("data:text/html,<h1>Browser works</h1>"), chromedp.Text("h1", &text)); err != nil {
		t.Fatal(err)
	}
	if text != "Browser works" {
		t.Fatal(text)
	}
	// A second request must reuse the live browser after the first deadline is cancelled.
	if err := b.run(ctx, chromedp.Evaluate(`document.querySelector('h1').textContent`, &text)); err != nil {
		t.Fatal(err)
	}
}

func TestUIBrowser(t *testing.T) {
	if os.Getenv("TMON_UI_SMOKE") != "1" {
		t.Skip("set TMON_UI_SMOKE=1 for browser UI verification")
	}
	a := testApp(t)
	server := httptest.NewServer(a.handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	b := &Browser{config: Config{DataDir: t.TempDir(), EmbeddedBrowser: true}, parent: ctx}
	defer b.close()
	if err := b.ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(".tools/previews", 0755); err != nil {
		t.Fatal(err)
	}
	var screenshot []byte
	if err := b.run(ctx, chromedp.EmulateViewport(1440, 1050), chromedp.Navigate(server.URL), chromedp.WaitVisible("#topics-content .empty", chromedp.ByQuery), chromedp.FullScreenshot(&screenshot, 90)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".tools/previews/desktop-empty.png", screenshot, 0644); err != nil {
		t.Fatal(err)
	}
	if err := b.run(ctx, chromedp.Click(".heading .add-button", chromedp.ByQuery), chromedp.WaitVisible("#topic-url", chromedp.ByQuery), chromedp.SetValue("#topic-url", "https://rutracker.org/forum/viewtopic.php?t=123", chromedp.ByQuery), chromedp.Click("#submit-add", chromedp.ByQuery), chromedp.WaitVisible("td .topic-title", chromedp.ByQuery), chromedp.Click(`[data-action="pause"]`, chromedp.ByQuery), chromedp.Poll(`document.querySelector('.badge')?.textContent==='На паузе'`, nil)); err != nil {
		t.Fatal(err)
	}
	if err := b.run(ctx, chromedp.EmulateViewport(390, 844), chromedp.FullScreenshot(&screenshot, 90)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".tools/previews/mobile.png", screenshot, 0644); err != nil {
		t.Fatal(err)
	}
	var overflow bool
	if err := b.run(ctx, chromedp.Evaluate(`document.documentElement.scrollWidth>window.innerWidth`, &overflow)); err != nil {
		t.Fatal(err)
	}
	if overflow {
		t.Fatal("mobile layout overflows horizontally")
	}
	if err := b.run(ctx, chromedp.Click(`[data-action="delete"]`, chromedp.ByQuery), chromedp.WaitVisible("#confirm-delete", chromedp.ByQuery), chromedp.Click("#confirm-delete", chromedp.ByQuery), chromedp.WaitVisible("#topics-content .empty", chromedp.ByQuery), chromedp.Click(`[data-view="settings"]`, chromedp.ByQuery), chromedp.WaitVisible("#setting-browser", chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
}

func TestStateSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "persistent.sqlite")
	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.addTopic(123, "https://rutracker.org/forum/viewtopic.php?t=123"); err != nil {
		t.Fatal(err)
	}
	list, _ := s.topics()
	if err = s.success(list[0], "Test", "v1", "123.torrent", "Initial", true); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	list, err = s.topics()
	if err != nil || len(list) != 1 || list[0].Fingerprint != "v1" || list[0].File != "123.torrent" {
		t.Fatalf("state lost after reopening: %+v %v", list, err)
	}
	var n int
	if err = s.QueryRow(`SELECT count(*) FROM outbox`).Scan(&n); err != nil || n != 1 {
		t.Fatal("queue lost after reopening", err)
	}
}
