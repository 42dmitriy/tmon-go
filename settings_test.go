package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func settingsApp(t *testing.T) *App {
	t.Helper()
	a := testApp(t)
	a.config.DataDir = t.TempDir()
	a.config.Addr = "127.0.0.1:8080"
	a.config.ByparrTimeout = 120 * time.Second
	a.browser = &Browser{config: a.config, parent: context.Background()}
	var err error
	a.tracker, err = newTracker(a.config, a.browser)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func settingsRequest(a *App, method, body, auth string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/settings", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	return w
}
func TestSettingsPersistenceAndSecretLifecycle(t *testing.T) {
	a := settingsApp(t)
	a.config.TrackerLogin = "old"
	a.config.TrackerPassword = "old-password-secret"
	body := `{"values":{"tracker_login":"new","tracker_password":"","proxy":"socks5h://proxy.example:1080","proxy_user":"alice","proxy_password":"p@ss:word","interval":"5m"}}`
	w := settingsRequest(a, "PUT", body, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if a.config.TrackerPassword != "old-password-secret" || a.config.Interval != 5*time.Minute || !strings.Contains(a.config.Proxy, "p%40ss%3Aword") {
		t.Fatal("settings not applied")
	}
	if strings.Contains(w.Body.String(), "old-password-secret") || strings.Contains(w.Body.String(), "p@ss") {
		t.Fatal("secret returned to browser")
	}
	saved, err := readSettings(a.config.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := applySettings(Config{ByparrTimeout: time.Second, Interval: time.Minute}, saved)
	if err != nil || restored.Proxy != a.config.Proxy || restored.TrackerPassword != a.config.TrackerPassword {
		t.Fatal("restart did not restore configuration", err)
	}
	info, _ := os.Stat(filepath.Join(a.config.DataDir, "settings.json"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("settings file is not private")
	}
	t.Setenv("TMON_DATA", a.config.DataDir)
	t.Setenv("TMON_ADDR", "127.0.0.1:8080")
	t.Setenv("RUTRACKER_LOGIN", "")
	t.Setenv("RUTRACKER_PASSWORD", "")
	t.Setenv("QBITTORRENT_URL", "")
	t.Setenv("QBITTORRENT_USERNAME", "")
	t.Setenv("QBITTORRENT_PASSWORD", "")
	t.Setenv("TMON_BYPARR_URL", "")
	t.Setenv("TMON_EMBEDDED_BROWSER", "false")
	t.Setenv("TMON_PROXY", "")
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	t.Setenv("TELEGRAM_CHAT_ID", "")
	loaded, err := loadConfig()
	if err != nil || loaded.Proxy != a.config.Proxy || loaded.TrackerLogin != "new" {
		t.Fatal("loadConfig lost saved settings", err)
	}
	w = settingsRequest(a, "PUT", `{"values":{"tracker_login":"","proxy_user":""},"clear_secrets":["tracker_password","proxy_password"]}`, "")
	if w.Code != 200 || a.config.TrackerPassword != "" || a.config.TrackerLogin != "" {
		t.Fatal("explicit secret removal failed", w.Body.String())
	}
}
func TestSettingsRejectInvalidAndUnauthorizedWithoutChangingState(t *testing.T) {
	a := settingsApp(t)
	a.config.MonitoringToken = "monitor"
	a.config.Password = "admin-password"
	for _, method := range []string{"GET", "PUT"} {
		if w := settingsRequest(a, method, `{"values":{}}`, ""); w.Code != 401 {
			t.Fatal("unauthenticated settings access")
		}
		if w := settingsRequest(a, method, `{"values":{}}`, "Bearer monitor"); w.Code != 403 {
			t.Fatal("monitor can access settings")
		}
	}
	a.config.Password = ""
	for _, body := range []string{`{"values":{"proxy":"file:///etc/passwd"}}`, `{"values":{"proxy":"socks5://host:99999"}}`, `{"values":{"proxy":"socks5://user:secret@host:1080"}}`, `{"values":{"interval":"1s"}}`, `{"values":{"tracker_login":"alone"}}`, `{"values":{"byparr_url":"http://user:password@host"}}`, `{"values":{"qbit_url":"https://host/?key=secret"}}`, `{"values":{"addr":"0.0.0.0:80"}}`, `{"clear_secrets":["interval"]}`} {
		if w := settingsRequest(a, "PUT", body, ""); w.Code != 400 {
			t.Fatal("invalid settings accepted", body, w.Code)
		}
	}
	if a.config.Proxy != "" || a.config.Interval != 30*time.Minute {
		t.Fatal("invalid update changed live settings")
	}
	if _, err := os.Stat(filepath.Join(a.config.DataDir, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("invalid update was written")
	}
	a.configMu.RLock()
	w := settingsRequest(a, "PUT", `{"values":{"interval":"2m"}}`, "")
	a.configMu.RUnlock()
	if w.Code != 409 {
		t.Fatal("did not reject update while check in progress")
	}
	a.config.DataDir = filepath.Join(t.TempDir(), "missing")
	if w := settingsRequest(a, "PUT", `{"values":{"interval":"2m"}}`, ""); w.Code != 500 || a.config.Interval != 30*time.Minute {
		t.Fatal("failed persistence changed live settings")
	}
}

func TestSettingsConcurrentWorkersAndRequests(t *testing.T) {
	a := settingsApp(t)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				a.deliver(context.Background())
				a.deliverClient(context.Background())
				settingsRequest(a, "GET", "", "")
			}
		}()
	}
	for i := 0; i < 20; i++ {
		w := settingsRequest(a, "PUT", `{"values":{"interval":"2m"}}`, "")
		if w.Code != 200 && w.Code != 409 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	wg.Wait()
}

// A real local SOCKS5 peer verifies that the unresolved hostname and RFC1929
// credentials reach the proxy. It never contacts the internet.
func TestSOCKS5TransportRemoteDNSAndAuthentication(t *testing.T) {
	for _, scheme := range []string{"socks5", "socks5h"} {
		for _, auth := range []bool{false, true} {
			t.Run(scheme+map[bool]string{true: "-auth", false: "-anonymous"}[auth], func(t *testing.T) {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				result := make(chan string, 1)
				go func() {
					conn, e := listener.Accept()
					if e != nil {
						result <- e.Error()
						return
					}
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(5 * time.Second))
					read := func(n int) []byte { b := make([]byte, n); _, e = io.ReadFull(conn, b); return b }
					greeting := read(2)
					methods := read(int(greeting[1]))
					_ = methods
					if auth {
						conn.Write([]byte{5, 2})
						h := read(2)
						user := read(int(h[1]))
						n := read(1)
						password := read(int(n[0]))
						if string(user) != "alice" || string(password) != "p@ss:word" {
							result <- "wrong proxy credentials"
							return
						}
						conn.Write([]byte{1, 0})
					} else {
						conn.Write([]byte{5, 0})
					}
					request := read(4)
					if request[0] != 5 || request[3] != 3 {
						result <- "SOCKS did not receive a domain name"
						return
					}
					n := read(1)
					host := read(int(n[0]))
					read(2)
					if e != nil || string(host) != "unresolvable.invalid" {
						result <- "DNS was not delegated to SOCKS"
						return
					}
					conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
					b := make([]byte, 4096)
					conn.Read(b)
					conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nOK"))
					result <- ""
				}()
				u := &url.URL{Scheme: scheme, Host: listener.Addr().String()}
				if auth {
					u.User = url.UserPassword("alice", "p@ss:word")
				}
				transport, err := proxyTransport(u.String())
				if err != nil {
					t.Fatal(err)
				}
				defer transport.CloseIdleConnections()
				client := &http.Client{Transport: transport, Timeout: 7 * time.Second}
				response, err := client.Get("http://unresolvable.invalid/test")
				if err != nil {
					t.Fatal(err)
				}
				data, _ := io.ReadAll(response.Body)
				response.Body.Close()
				if string(data) != "OK" {
					t.Fatal("proxy response lost")
				}
				if message := <-result; message != "" {
					t.Fatal(message)
				}
			})
		}
	}
}

func TestByparrUsesSameProxyHeadersAndKeepsLocalAPIConnectionDirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Proxy-Server") != "socks5://proxy.invalid:1080" || r.Header.Get("X-Proxy-Username") != "alice" || r.Header.Get("X-Proxy-Password") != "p@ss:word" {
			t.Error("Byparr proxy headers missing")
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "ok", "solution": map[string]any{"url": "https://rutracker.org/forum/", "status": 200, "userAgent": "test", "response": "<title>RuTracker</title>"}})
	}))
	defer server.Close()
	b := newByparr(Config{ByparrURL: server.URL, Proxy: "socks5h://alice:p%40ss%3Aword@proxy.invalid:1080", ByparrTimeout: time.Second})
	if _, err := b.get(context.Background(), "https://rutracker.org/forum/"); err != nil {
		t.Fatal(err)
	}
}

func TestProxyFailureDoesNotFallBackToDirect(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	contacted := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted = true; w.Write([]byte("unexpected")) }))
	defer target.Close()
	tracker, err := newTracker(Config{Proxy: "socks5://alice:private-password@" + address}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = tracker.raw(context.Background(), "GET", target.URL, nil)
	if err == nil || contacted || strings.Contains(err.Error(), "private-password") {
		t.Fatal("proxy failure fell back to direct or leaked a password")
	}
}

func TestProxyScopeTelegramOptInAndLocalServicesDirect(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://environment.invalid:9999")
	c := Config{Proxy: "socks5://proxy.invalid:1080", QbitURL: "http://client.invalid:8080", ByparrURL: "http://byparr.invalid:8191"}
	telegram, err := newTelegram(c)
	if err != nil {
		t.Fatal(err)
	}
	if telegram.client.Transport.(*http.Transport).Proxy != nil || newQBittorrent(c).client.Transport.(*http.Transport).Proxy != nil || newByparr(c).client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("local service or Telegram unexpectedly proxied")
	}
	c.ProxyTelegram = true
	telegram, err = newTelegram(c)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "https://api.telegram.org", nil)
	u, err := telegram.client.Transport.(*http.Transport).Proxy(r)
	if err != nil || u.String() != c.Proxy {
		t.Fatal("Telegram proxy opt-in ignored")
	}
}
