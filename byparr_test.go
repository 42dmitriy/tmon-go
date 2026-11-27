package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fakeResponse(status int, body string, header http.Header) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: header}
}

func TestEmbeddedBrowserDisabled(t *testing.T) {
	b := &Browser{config: Config{}, parent: context.Background()}
	if err := b.ensure(); err == nil || b.ctx != nil || b.active.Load() {
		t.Fatal("disabled browser was allocated")
	}
}

func TestCloudflareScriptOnNormalPageIsNotChallenge(t *testing.T) {
	page := `<html><head><title>rutracker.org</title></head><body><form><input name="login_username"><input name="login_password"></form><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script><script>const marker='Just a moment cf-chl-';</script></body></html>`
	if protectedPage(page) {
		t.Fatal("normal login page with Cloudflare script was rejected")
	}
	for _, challenge := range []string{`<title>Just a moment...</title>`, `<form id="challenge-form"></form>`, `<div id="cf-browser-verification"></div>`} {
		if !protectedPage(challenge) {
			t.Fatal("missed challenge page")
		}
	}
}

func TestTrackerTitlePreservesInlineWordBreaks(t *testing.T) {
	page := `<h1 id="topic-title">Шершни / Yellowjacket<wbr>s / Сезон 4</h1><ul class="inlined middot-separated"><li>25-Ноя-26 12:34</li></ul><a href="dl.php?t=123">Download</a>`
	title, _, err := parseTopic([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	if title != "Шершни / Yellowjackets / Сезон 4" {
		t.Fatalf("inline word was split: %s", title)
	}
}
func TestRuTrackerWithoutSolverDoesNotLaunchBrowser(t *testing.T) {
	c := Config{TrackerLogin: "login", TrackerPassword: "password"}
	b := &Browser{config: c, parent: context.Background()}
	tracker, err := newTracker(c, b)
	if err != nil {
		t.Fatal(err)
	}
	tracker.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return fakeResponse(403, "<title>Just a moment...</title>", nil), nil
	})
	_, err = tracker.page(context.Background(), "https://rutracker.org/forum/viewtopic.php?t=123")
	if err == nil || !strings.Contains(err.Error(), "TMON_BYPARR_URL") || b.ctx != nil {
		t.Fatal("expected fast external solver error", err)
	}
}
func TestExternalByparrGetAndDirectAuthenticatedPost(t *testing.T) {
	solverCalls := 0
	loginCalls := 0
	solver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		solverCalls++
		if r.URL.Path != "/v1" || r.Method != "POST" {
			t.Error("unexpected solver request")
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request["cmd"] != "request.get" || request["postData"] != nil || request["cookies"] != nil {
			t.Error("must not send login POST or credentials to Byparr")
		}
		if strings.Contains(string(jsonBytes(request)), "PRIVATE_PASSWORD") {
			t.Error("password was sent to solver")
		}
		reply(w, 200, map[string]any{"status": "ok", "solution": map[string]any{"url": request["url"], "status": 200, "response": "<html>Passed</html>", "userAgent": "TEST_BROWSER", "cookies": []map[string]any{{"name": "cf_clearance", "value": "CLEAR", "domain": ".rutracker.org", "path": "/", "secure": true}, {"name": "bb_session", "value": "SOLVER_USER", "domain": "rutracker.org", "path": "/"}}}})
	}))
	defer solver.Close()
	c := Config{TrackerLogin: "User", TrackerPassword: "PRIVATE_PASSWORD", ByparrURL: solver.URL, ByparrTimeout: time.Second}
	b := &Browser{config: c, parent: context.Background()}
	tracker, err := newTracker(c, b)
	if err != nil {
		t.Fatal(err)
	}
	tracker.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.Header.Get("Cookie"), "SOLVER_USER") {
			t.Error("solver session overwrote app authentication")
		}
		if r.URL.Path == "/forum/login.php" {
			loginCalls++
			if r.Method != "POST" {
				t.Error("login must be a direct POST")
			}
			if loginCalls == 1 {
				return fakeResponse(403, "<title>Just a moment...</title>", nil), nil
			}
			if r.UserAgent() != "TEST_BROWSER" || !strings.Contains(r.Header.Get("Cookie"), "cf_clearance=CLEAR") {
				t.Error("clearance or user agent was not reused")
			}
			r.ParseForm()
			if r.Form.Get("login_password") != "PRIVATE_PASSWORD" {
				t.Error("password was not delivered to tracker")
			}
			return fakeResponse(200, "OK", http.Header{"Set-Cookie": []string{"bb_session=APP_USER; Path=/forum/; Secure"}}), nil
		}
		if !strings.Contains(r.Header.Get("Cookie"), "bb_session=APP_USER") {
			t.Error("tracker authenticated cookie missing")
		}
		if r.URL.Path == "/forum/dl.php" {
			if r.Method != "POST" || !strings.Contains(r.Header.Get("Cookie"), "bb_dl=123") {
				t.Error("download request incorrect")
			}
			return fakeResponse(200, "d4:infod4:name4:test6:lengthi123eee", nil), nil
		}
		return fakeResponse(200, `<h1 id="topic-title">Test</h1><ul class="inlined middot-separated"><li>25-Ноя-26 12:34</li></ul><a href="dl.php?t=123">Download</a>`, nil), nil
	})
	page, err := tracker.page(context.Background(), "https://rutracker.org/forum/viewtopic.php?t=123")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = parseTopic(page); err != nil {
		t.Fatal(err)
	}
	torrent, err := tracker.torrent(context.Background(), 123)
	if err != nil {
		t.Fatal(err)
	}
	if err = validTorrent(torrent); err != nil {
		t.Fatal(err)
	}
	if solverCalls != 1 || loginCalls != 2 || b.ctx != nil {
		t.Fatal("unexpected requests or local browser allocation", solverCalls, loginCalls)
	}
}
func TestByparrRejectsUnsuccessfulOrForeignResponse(t *testing.T) {
	for _, body := range []string{`{"status":"error","solution":{"status":200}}`, `{"status":"ok","solution":{"url":"https://evil.example/","status":200,"userAgent":"TEST"}}`, `{"status":"ok","solution":{"url":"https://rutracker.org/forum/","status":200,"userAgent":"TEST","response":"Just a moment"}}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		solver := newByparr(Config{ByparrURL: server.URL, ByparrTimeout: time.Second})
		if _, err := solver.get(context.Background(), "https://rutracker.org/forum/"); err == nil {
			t.Fatal("accepted unsafe solver response")
		}
		server.Close()
	}
}
