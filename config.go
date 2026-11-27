package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	QbitURL, QbitUsername, QbitPassword, QbitSavePath, QbitCategory string
	QbitPaused                                                      bool
	EmbeddedBrowser                                                 bool
	ByparrURL                                                       string
	ByparrTimeout                                                   time.Duration
	MonitoringToken                                                 string
	Addr, Password, DataDir, BrowserPath, Proxy                     string
	TrackerLogin, TrackerPassword, TelegramToken, TelegramChat      string
	TelegramThread                                                  int64
	Interval                                                        time.Duration
}

func loadConfig() (Config, error) {
	c := Config{Addr: env("TMON_ADDR", "127.0.0.1:8080"), Password: os.Getenv("TMON_PASSWORD"), DataDir: env("TMON_DATA", "data"), BrowserPath: os.Getenv("TMON_BROWSER"), Proxy: os.Getenv("TMON_PROXY"), TrackerLogin: os.Getenv("RUTRACKER_LOGIN"), TrackerPassword: os.Getenv("RUTRACKER_PASSWORD"), TelegramToken: os.Getenv("TELEGRAM_BOT_TOKEN"), TelegramChat: os.Getenv("TELEGRAM_CHAT_ID")}
	var err error
	c.MonitoringToken = os.Getenv("TMON_MONITORING_TOKEN")
	c.QbitURL = strings.TrimRight(os.Getenv("QBITTORRENT_URL"), "/")
	c.QbitUsername = os.Getenv("QBITTORRENT_USERNAME")
	c.QbitPassword = os.Getenv("QBITTORRENT_PASSWORD")
	c.QbitSavePath = os.Getenv("QBITTORRENT_SAVE_PATH")
	c.QbitCategory = os.Getenv("QBITTORRENT_CATEGORY")
	c.QbitPaused, err = strconv.ParseBool(env("QBITTORRENT_PAUSED", "false"))
	if err != nil {
		return c, fmt.Errorf("QBITTORRENT_PAUSED must be true or false")
	}
	if c.QbitURL != "" {
		u, e := url.Parse(c.QbitURL)
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return c, fmt.Errorf("QBITTORRENT_URL must be an http(s) address without credentials or query")
		}
	}
	if (c.QbitUsername == "") != (c.QbitPassword == "") {
		return c, fmt.Errorf("set both QBITTORRENT_USERNAME and QBITTORRENT_PASSWORD")
	}
	c.EmbeddedBrowser, err = strconv.ParseBool(env("TMON_EMBEDDED_BROWSER", "false"))
	if err != nil {
		return c, fmt.Errorf("TMON_EMBEDDED_BROWSER must be true or false")
	}
	c.ByparrURL = strings.TrimRight(os.Getenv("TMON_BYPARR_URL"), "/")
	if c.ByparrURL != "" {
		u, e := url.Parse(c.ByparrURL)
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimRight(u.Path, "/") != "" {
			return c, fmt.Errorf("TMON_BYPARR_URL must be a base http(s) address without credentials or /v1")
		}
	}
	c.ByparrTimeout, err = time.ParseDuration(env("TMON_BYPARR_TIMEOUT", "120s"))
	if err != nil || c.ByparrTimeout < time.Second || c.ByparrTimeout > 5*time.Minute {
		return c, fmt.Errorf("TMON_BYPARR_TIMEOUT must be between 1s and 5m")
	}
	if c.EmbeddedBrowser && c.ByparrURL != "" {
		return c, fmt.Errorf("disable TMON_EMBEDDED_BROWSER when using external Byparr")
	}
	c.Interval, err = time.ParseDuration(env("TMON_INTERVAL", "30m"))
	if err != nil || c.Interval < time.Minute {
		return c, fmt.Errorf("TMON_INTERVAL must be at least 1m")
	}
	if v := os.Getenv("TELEGRAM_THREAD_ID"); v != "" {
		c.TelegramThread, err = strconv.ParseInt(v, 10, 64)
		if err != nil || c.TelegramThread <= 0 {
			return c, fmt.Errorf("invalid TELEGRAM_THREAD_ID")
		}
	}
	if (c.TrackerLogin == "") != (c.TrackerPassword == "") {
		return c, fmt.Errorf("set both RUTRACKER_LOGIN and RUTRACKER_PASSWORD")
	}
	if (c.TelegramToken == "") != (c.TelegramChat == "") {
		return c, fmt.Errorf("set both TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID")
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return c, fmt.Errorf("invalid TMON_ADDR")
	}
	ip := net.ParseIP(host)
	if c.Password == "" && !(host == "localhost" || ip != nil && ip.IsLoopback()) {
		return c, fmt.Errorf("TMON_PASSWORD is required for a non-loopback listener")
	}
	for _, d := range []string{c.DataDir, filepath.Join(c.DataDir, "torrents")} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return c, err
		}
	}
	return c, nil
}
func env(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}
