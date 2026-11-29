package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
	ProxyTelegram                                                   bool
	ProxyCheckURL                                                   string
}

func loadConfig() (Config, error) {
	c := Config{Addr: env("TMON_ADDR", "127.0.0.1:8080"), Password: os.Getenv("TMON_PASSWORD"), DataDir: env("TMON_DATA", "data"), BrowserPath: os.Getenv("TMON_BROWSER"), MonitoringToken: os.Getenv("TMON_MONITORING_TOKEN"), Interval: 30 * time.Minute, ByparrTimeout: 120 * time.Second}
	var err error
	c.EmbeddedBrowser, err = strconv.ParseBool(env("TMON_EMBEDDED_BROWSER", "false"))
	if err != nil {
		return c, fmt.Errorf("TMON_EMBEDDED_BROWSER must be true or false")
	}
	values := connectionValues(c)
	keys := map[string]string{
		"tracker_login": "RUTRACKER_LOGIN", "tracker_password": "RUTRACKER_PASSWORD",
		"byparr_url": "TMON_BYPARR_URL", "byparr_timeout": "TMON_BYPARR_TIMEOUT",
		"telegram_token": "TELEGRAM_BOT_TOKEN", "telegram_chat": "TELEGRAM_CHAT_ID", "telegram_thread": "TELEGRAM_THREAD_ID",
		"qbit_url": "QBITTORRENT_URL", "qbit_username": "QBITTORRENT_USERNAME", "qbit_password": "QBITTORRENT_PASSWORD", "qbit_save_path": "QBITTORRENT_SAVE_PATH", "qbit_category": "QBITTORRENT_CATEGORY", "qbit_paused": "QBITTORRENT_PAUSED",
		"interval": "TMON_INTERVAL", "proxy": "TMON_PROXY", "proxy_telegram": "TMON_PROXY_TELEGRAM",
		"proxy_check_url": "TMON_PROXY_CHECK_URL",
	}
	for key, name := range keys {
		if v := os.Getenv(name); v != "" {
			values[key] = v
		}
	}
	// Legacy environment URLs may contain userinfo; the editor uses separate fields.
	if u, e := url.Parse(values["proxy"]); e == nil && u.User != nil {
		values["proxy_user"] = u.User.Username()
		values["proxy_password"], _ = u.User.Password()
		u.User = nil
		values["proxy"] = u.String()
	}
	saved, err := readSettings(c.DataDir)
	if err != nil {
		return c, err
	}
	for k, v := range saved {
		if _, ok := values[k]; !ok {
			return c, fmt.Errorf("Unknown settings.json field")
		}
		values[k] = v
	}
	c, err = applySettings(c, values)
	if err != nil {
		return c, err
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
