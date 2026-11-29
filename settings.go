package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var secretSettings = map[string]bool{"tracker_password": true, "telegram_token": true, "qbit_password": true, "proxy_password": true}

// Proxy credentials are kept separate in the editor and never sent back to it.
func proxyURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Port() == "" || (u.Scheme != "socks5" && u.Scheme != "socks5h" && u.Scheme != "http" && u.Scheme != "https") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("Прокси: укажите socks5://host:port, socks5h://host:port или http(s)://host:port")
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("Прокси: некорректный порт")
	}
	if u.User != nil {
		p, _ := u.User.Password()
		if len(u.User.Username()) > 255 || len(p) > 255 || strings.ContainsAny(u.User.Username()+p, "\r\n") {
			return nil, fmt.Errorf("Прокси: некорректные учётные данные")
		}
	}
	return u, nil
}

func connectionValues(c Config) map[string]string {
	checkURL := c.ProxyCheckURL
	if checkURL == "" {
		checkURL = "https://ifconfig.co/ip"
	}
	v := map[string]string{
		"tracker_login": c.TrackerLogin, "tracker_password": c.TrackerPassword,
		"byparr_url": c.ByparrURL, "byparr_timeout": c.ByparrTimeout.String(),
		"telegram_token": c.TelegramToken, "telegram_chat": c.TelegramChat, "telegram_thread": strconv.FormatInt(c.TelegramThread, 10),
		"qbit_url": c.QbitURL, "qbit_username": c.QbitUsername, "qbit_password": c.QbitPassword, "qbit_save_path": c.QbitSavePath, "qbit_category": c.QbitCategory, "qbit_paused": strconv.FormatBool(c.QbitPaused),
		"interval": c.Interval.String(), "proxy": c.Proxy, "proxy_user": "", "proxy_password": "", "proxy_telegram": strconv.FormatBool(c.ProxyTelegram),
		"proxy_check_url": checkURL,
	}
	if u, e := proxyURL(c.Proxy); e == nil && u != nil {
		if u.User != nil {
			v["proxy_user"] = u.User.Username()
			v["proxy_password"], _ = u.User.Password()
		}
		u.User = nil
		v["proxy"] = u.String()
	}
	return v
}

func applySettings(c Config, v map[string]string) (Config, error) {
	known := connectionValues(c)
	for k, value := range v {
		if _, ok := known[k]; !ok {
			return c, fmt.Errorf("Неизвестный параметр настроек")
		}
		if len(value) > 2048 || strings.ContainsAny(value, "\x00\r\n") {
			return c, fmt.Errorf("Некорректное значение параметра %s", k)
		}
		known[k] = value
	}
	v = known
	c.ProxyCheckURL = strings.TrimSpace(v["proxy_check_url"])
	if c.ProxyCheckURL == "" {
		c.ProxyCheckURL = "https://ifconfig.co/ip"
	}
	check, e := url.Parse(c.ProxyCheckURL)
	if e != nil || (check.Scheme != "http" && check.Scheme != "https") || check.Hostname() == "" || check.User != nil || check.Fragment != "" {
		return c, fmt.Errorf("Адрес проверки IP: нужен URL http(s) без логина, пароля и фрагмента")
	}
	c.TrackerLogin = v["tracker_login"]
	c.TrackerPassword = v["tracker_password"]
	c.TelegramToken = v["telegram_token"]
	c.TelegramChat = v["telegram_chat"]
	var err error
	c.TelegramThread = 0
	if v["telegram_thread"] != "" {
		c.TelegramThread, err = strconv.ParseInt(v["telegram_thread"], 10, 64)
		if err != nil || c.TelegramThread < 0 {
			return c, fmt.Errorf("ID темы Telegram должен быть неотрицательным числом")
		}
	}
	c.ByparrURL = strings.TrimRight(v["byparr_url"], "/")
	c.QbitURL = strings.TrimRight(v["qbit_url"], "/")
	for name, raw := range map[string]string{"Byparr": c.ByparrURL, "qBittorrent": c.QbitURL} {
		if raw == "" {
			continue
		}
		u, e := url.Parse(raw)
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (name == "Byparr" && u.Path != "") {
			return c, fmt.Errorf("%s: нужен адрес http(s) без учётных данных и параметров", name)
		}
	}
	c.ByparrTimeout, err = time.ParseDuration(v["byparr_timeout"])
	if err != nil || c.ByparrTimeout < time.Second || c.ByparrTimeout > 5*time.Minute {
		return c, fmt.Errorf("Ожидание Byparr: от 1s до 5m")
	}
	if c.EmbeddedBrowser && c.ByparrURL != "" {
		return c, fmt.Errorf("Сначала отключите встроенный браузер в окружении службы")
	}
	c.Interval, err = time.ParseDuration(v["interval"])
	if err != nil || c.Interval < time.Minute || c.Interval > 7*24*time.Hour {
		return c, fmt.Errorf("Период проверки: от 1m до 168h")
	}
	c.QbitUsername = v["qbit_username"]
	c.QbitPassword = v["qbit_password"]
	c.QbitSavePath = v["qbit_save_path"]
	c.QbitCategory = v["qbit_category"]
	c.QbitPaused, err = strconv.ParseBool(v["qbit_paused"])
	if err != nil {
		return c, fmt.Errorf("Некорректный режим паузы qBittorrent")
	}
	c.ProxyTelegram, err = strconv.ParseBool(v["proxy_telegram"])
	if err != nil {
		return c, fmt.Errorf("Некорректный режим прокси Telegram")
	}
	for name, pair := range map[string][2]string{"RuTracker": {c.TrackerLogin, c.TrackerPassword}, "Telegram": {c.TelegramToken, c.TelegramChat}, "qBittorrent": {c.QbitUsername, c.QbitPassword}} {
		if (pair[0] == "") != (pair[1] == "") {
			return c, fmt.Errorf("%s: заполните оба поля учётных данных либо очистите оба", name)
		}
	}
	u, e := proxyURL(v["proxy"])
	if e != nil {
		return c, e
	}
	c.Proxy = ""
	if u != nil {
		if v["proxy_password"] != "" && v["proxy_user"] == "" {
			return c, fmt.Errorf("Укажите логин прокси для заданного пароля")
		}
		if u.User != nil {
			return c, fmt.Errorf("Введите логин и пароль прокси в отдельные поля")
		}
		if v["proxy_user"] != "" || v["proxy_password"] != "" {
			u.User = url.UserPassword(v["proxy_user"], v["proxy_password"])
		}
		c.Proxy = u.String()
		if _, e = proxyURL(c.Proxy); e != nil {
			return c, e
		}
	}
	if c.EmbeddedBrowser && u != nil && u.User != nil {
		return c, fmt.Errorf("Прокси с авторизацией поддерживается с внешним Byparr; отключите встроенный браузер")
	}
	return c, nil
}

func readSettings(dir string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Не удалось прочитать settings.json")
	}
	var v map[string]string
	if len(data) > 32768 || json.Unmarshal(data, &v) != nil {
		return nil, fmt.Errorf("Некорректный settings.json")
	}
	return v, nil
}
func saveSettings(dir string, c Config) error {
	data, err := json.MarshalIndent(connectionValues(c), "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "settings.json"))
}

func (a *App) settingsView(w http.ResponseWriter) {
	values := connectionValues(a.config)
	configured := map[string]bool{}
	for k := range secretSettings {
		configured[k] = values[k] != ""
		values[k] = ""
	}
	reply(w, 200, map[string]any{"values": values, "secrets_set": configured})
}

func (a *App) updateSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Values map[string]string `json:"values"`
		Clear  []string          `json:"clear_secrets"`
	}
	if !decode(w, r, &input) {
		return
	}
	values := connectionValues(a.config)
	for k, v := range input.Values {
		if _, ok := values[k]; !ok {
			apiError(w, 400, "Неизвестный параметр настроек")
			return
		}
		if !secretSettings[k] || v != "" {
			values[k] = v
		}
	}
	for _, k := range input.Clear {
		if !secretSettings[k] {
			apiError(w, 400, "Некорректное поле очистки")
			return
		}
		values[k] = ""
	}
	c, err := applySettings(a.config, values)
	if err != nil {
		apiError(w, 400, err.Error())
		return
	}
	parent := context.Background()
	if a.browser != nil && a.browser.parent != nil {
		parent = a.browser.parent
	}
	b := &Browser{config: c, parent: parent}
	tracker, err := newTracker(c, b)
	if err != nil {
		apiError(w, 400, "Некорректная настройка прокси")
		return
	}
	telegram, err := newTelegram(c)
	if err != nil {
		apiError(w, 400, "Некорректная настройка прокси Telegram")
		return
	}
	if err = saveSettings(c.DataDir, c); err != nil {
		tracker.client.CloseIdleConnections()
		apiError(w, 500, "Не удалось сохранить настройки; изменения не применены")
		return
	}
	if a.tracker != nil {
		a.tracker.client.CloseIdleConnections()
		if a.tracker.byparr != nil {
			a.tracker.byparr.client.CloseIdleConnections()
		}
	}
	if a.qbit != nil {
		a.qbit.client.CloseIdleConnections()
	}
	if a.telegram != nil && a.telegram.client != nil {
		a.telegram.client.CloseIdleConnections()
	}
	if a.browser != nil {
		a.browser.close()
	}
	a.config = c
	a.browser = b
	a.tracker = tracker
	a.telegram = telegram
	a.qbit = newQBittorrent(c)
	a.logError(a.store.event("info", "Настройки подключений обновлены"))
	a.settingsView(w)
}

// Use a transport with no environment proxy unless one is explicitly configured.
func proxyTransport(raw string) (*http.Transport, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	u, err := proxyURL(raw)
	if err != nil {
		return nil, err
	}
	if u != nil {
		t.Proxy = http.ProxyURL(u)
	}
	t.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return t, nil
}

func probeProxyIP(ctx context.Context, client *http.Client, address string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(attempt, http.MethodGet, address, nil)
	if err != nil {
		return "", fmt.Errorf("Некорректный адрес проверки IP")
	}
	req.Header.Set("User-Agent", "TorrentMonitor/0.1")
	req.Header.Set("Accept", "text/plain, application/json")
	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("Не удалось обратиться к адресу проверки через прокси. Проверьте DNS/AdGuard, адрес сервиса и настройки прокси.")
	}
	body, readErr := io.ReadAll(io.LimitReader(res.Body, 4097))
	res.Body.Close()
	cancel()
	if res.StatusCode != 200 || readErr != nil || len(body) > 4096 {
		return "", fmt.Errorf("Сервис проверки IP вернул ошибку или неполный ответ")
	}
	ip := strings.TrimSpace(string(body))
	if strings.HasPrefix(ip, "{") {
		var data struct {
			IP string `json:"ip"`
		}
		if json.Unmarshal(body, &data) == nil {
			ip = strings.TrimSpace(data.IP)
		}
	}
	parsed := net.ParseIP(ip)
	if parsed != nil && parsed.IsGlobalUnicast() && !parsed.IsPrivate() {
		return parsed.String(), nil
	}
	return "", fmt.Errorf("Сервис проверки не вернул внешний IP. Укажите URL с IP в тексте или JSON с полем ip; проверьте DNS/AdGuard.")
}

func (a *App) testProxy(w http.ResponseWriter, r *http.Request) {
	if a.config.Proxy == "" {
		apiError(w, 400, "Сначала сохраните адрес прокси")
		return
	}
	transport, err := proxyTransport(a.config.Proxy)
	if err != nil {
		apiError(w, 400, "Некорректный прокси")
		return
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	address := connectionValues(a.config)["proxy_check_url"]
	ip, err := probeProxyIP(r.Context(), client, address)
	if err != nil {
		apiError(w, 502, err.Error())
		return
	}
	reply(w, 200, map[string]string{"ip": ip, "source": address})
}
