package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestProxyCheckCustomURLPersistenceAndDefault(t *testing.T) {
	a := settingsApp(t)
	if connectionValues(a.config)["proxy_check_url"] != "https://ifconfig.co/ip" {
		t.Fatal("unexpected default")
	}
	w := settingsRequest(a, "PUT", `{"values":{"proxy_check_url":"https://ip.example/check?format=json"}}`, "")
	if w.Code != 200 || a.config.ProxyCheckURL != "https://ip.example/check?format=json" {
		t.Fatal("custom URL not applied", w.Body.String())
	}
	saved, err := readSettings(a.config.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := applySettings(a.config, saved)
	if err != nil || restored.ProxyCheckURL != a.config.ProxyCheckURL {
		t.Fatal("URL lost after restart", err)
	}
	for _, address := range []string{"ftp://host/ip", "file:///etc/passwd", "https://user:secret@host/ip", "https://host/ip#fragment", "not a URL"} {
		if _, err := applySettings(a.config, map[string]string{"proxy_check_url": address}); err == nil {
			t.Fatal("invalid check URL accepted", address)
		}
	}
	w = settingsRequest(a, "PUT", `{"values":{"proxy_check_url":""}}`, "")
	if w.Code != 200 || a.config.ProxyCheckURL != "https://ifconfig.co/ip" {
		t.Fatal("default was not restored")
	}
	delete(saved, "proxy_check_url")
	old, err := applySettings(Config{}, saved)
	if err != nil || old.ProxyCheckURL != "https://ifconfig.co/ip" {
		t.Fatal("old settings incompatible", err)
	}
}

func TestProxyCheckResponseFormatsAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body, ip string
		status         int
		networkError   bool
	}{
		{"plain", "198.51.100.23\n", "198.51.100.23", 200, false},
		{"json", `{"ip":"198.51.100.23"}`, "198.51.100.23", 200, false},
		{"ipv6", "2001:db8::23\n", "2001:db8::23", 200, false},
		{"dns-block", "0.0.0.0", "", 200, false},
		{"private", "192.168.1.10", "", 200, false},
		{"html", "<html>Challenge</html>", "", 200, false},
		{"large", strings.Repeat("a", 4097), "", 200, false},
		{"status", "blocked", "", 403, false},
		{"network", "", "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != "https://check.example/ip?plain=1" {
					t.Error("configured URL changed")
				}
				if _, ok := r.Context().Deadline(); !ok {
					t.Error("missing timeout")
				}
				if tc.networkError {
					return nil, fmt.Errorf("socks5://alice:secret-password@host:1080")
				}
				return fakeResponse(tc.status, tc.body, nil), nil
			})}
			ip, err := probeProxyIP(context.Background(), client, "https://check.example/ip?plain=1")
			if ip != tc.ip || (err == nil) != (tc.ip != "") || calls != 1 {
				t.Fatal("unexpected check result", ip, err, calls)
			}
			if err != nil && strings.Contains(err.Error(), "secret-password") {
				t.Fatal("secret leaked")
			}
		})
	}
}

func TestProxyCheckHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("request after cancellation")
		return nil, fmt.Errorf("unexpected")
	})}
	if _, err := probeProxyIP(ctx, client, "https://check.example/ip"); err == nil {
		t.Fatal("cancellation ignored")
	}
}
