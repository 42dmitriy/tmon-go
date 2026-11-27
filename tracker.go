package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
	"golang.org/x/text/encoding/charmap"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func topicURL(raw string) (int64, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return 0, "", fmt.Errorf("некорректная ссылка")
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() != "rutracker.org" || u.Port() != "" || u.User != nil || u.Path != "/forum/viewtopic.php" {
		return 0, "", fmt.Errorf("нужна ссылка https://rutracker.org/forum/viewtopic.php?t=123")
	}
	id, err := strconv.ParseInt(u.Query().Get("t"), 10, 64)
	if err != nil || id <= 0 {
		return 0, "", fmt.Errorf("некорректный номер темы")
	}
	return id, fmt.Sprintf("https://rutracker.org/forum/viewtopic.php?t=%d", id), nil
}
func protectedPage(s string) bool {
	// Successful tracker pages retain Cloudflare's challenge-platform scripts.
	// Inspect visible challenge structure instead of searching script contents.
	challengeTitle := func(text string) bool {
		text = strings.ToLower(strings.TrimSpace(text))
		return strings.Contains(text, "just a moment") || strings.Contains(text, "checking your browser") || strings.Contains(text, "attention required") && strings.Contains(text, "cloudflare")
	}
	if !strings.Contains(s, "<") {
		return challengeTitle(s)
	}
	root, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return false
	}
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.ElementNode {
			if n.Data == "title" && challengeTitle(nodeText(n)) {
				return true
			}
			switch attr(n, "id") {
			case "challenge-form", "cf-challenge-running", "cf-browser-verification":
				return true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	return walk(root)
}
func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		block := false
		if n.Type == html.ElementNode {
			switch n.Data {
			case "br", "p", "div", "li", "ul", "ol", "td", "th", "tr", "h1", "h2", "h3", "h4", "h5", "h6":
				block = true
			}
		}
		if block {
			b.WriteByte(' ')
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if block {
			b.WriteByte(' ')
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}
func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

var datePattern = regexp.MustCompile(`\b\d{1,2}[-.](?:[А-Яа-яЁё]{3}|\d{2})[-.]\d{2,4}\s+\d{1,2}:\d{2}(?::\d{2})?\b`)

func parseTopic(page []byte) (string, string, error) {
	if !utf8.Valid(page) {
		var err error
		page, err = charmap.Windows1251.NewDecoder().Bytes(page)
		if err != nil {
			return "", "", err
		}
	}
	if protectedPage(string(page)) {
		return "", "", fmt.Errorf("защитная проверка не пройдена")
	}
	root, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return "", "", err
	}
	var title, date string
	var download bool
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if attr(n, "id") == "topic-title" || n.Data == "h1" && title == "" {
				title = nodeText(n)
			}
			if n.Data == "a" && strings.Contains(attr(n, "href"), "dl.php?t=") {
				download = true
			}
			if n.Data == "ul" && strings.Contains(attr(n, "class"), "inlined") && strings.Contains(attr(n, "class"), "middot-separated") {
				if v := datePattern.FindString(nodeText(n)); v != "" && date == "" {
					date = v
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if !download {
		return "", "", fmt.Errorf("нет ссылки на торрент: проверьте авторизацию и доступность раздачи")
	}
	if title == "" || date == "" {
		return "", "", fmt.Errorf("не удалось прочитать название или дату регистрации торрента; возможно, изменилась вёрстка")
	}
	sum := sha256.Sum256([]byte(date))
	return title, hex.EncodeToString(sum[:]), nil
}

type Tracker struct {
	browser   *Browser
	client    *http.Client
	config    Config
	byparr    *Byparr
	userAgent string
}

func newTracker(c Config, b *Browser) (*Tracker, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if c.Proxy != "" {
		u, err := url.Parse(c.Proxy)
		if err != nil {
			return nil, err
		}
		transport.Proxy = http.ProxyURL(u)
	}
	jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: transport, Jar: jar, Timeout: 45 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Hostname() != "rutracker.org" || len(via) > 5 {
			return fmt.Errorf("unexpected tracker redirect")
		}
		return nil
	}}
	return &Tracker{browser: b, client: client, config: c, byparr: newByparr(c), userAgent: "TorrentMonitor/0.1"}, nil
}
func (t *Tracker) raw(ctx context.Context, method, link string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, link, bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("не удалось создать запрос RuTracker")
	}
	req.Header.Set("User-Agent", t.userAgent)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", link)
		if req.URL.Path == "/forum/dl.php" {
			req.Header.Set("Referer", "https://rutracker.org/forum/viewtopic.php?t="+req.URL.Query().Get("t"))
		}
	}
	res, err := t.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("RuTracker недоступен: ошибка соединения")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, (16<<20)+1))
	if err != nil || len(data) > 16<<20 {
		return nil, res.StatusCode, fmt.Errorf("слишком большой или неполный ответ RuTracker")
	}
	return data, res.StatusCode, nil
}
func (t *Tracker) request(ctx context.Context, method, link string, body []byte) ([]byte, error) {
	data, status, err := t.raw(ctx, method, link, body)
	if err != nil {
		return nil, err
	}
	if protectedPage(string(data)) {
		if t.byparr == nil {
			return nil, fmt.Errorf("RuTracker требует Cloudflare-проверку; настройте внешний Byparr (TMON_BYPARR_URL)")
		}
		solution, err := t.byparr.get(ctx, link)
		if err != nil {
			return nil, err
		}
		origin, _ := url.Parse(link)
		cookies := []*http.Cookie{}
		for _, c := range solution.Cookies {
			// Preserve our authenticated session; the solver is used only for clearance.
			if c.Name != "cf_clearance" && !strings.HasPrefix(c.Name, "__cf") {
				continue
			}
			domain := strings.TrimPrefix(c.Domain, ".")
			if domain != "" && domain != origin.Hostname() {
				continue
			}
			path := c.Path
			if path == "" {
				path = "/"
			}
			cookie := &http.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: path, Secure: c.Secure}
			if c.Expires > 0 {
				cookie.Expires = time.Unix(int64(c.Expires), 0)
			}
			if cookie.Valid() == nil {
				cookies = append(cookies, cookie)
			}
		}
		t.client.Jar.SetCookies(origin, cookies)
		t.userAgent = solution.UserAgent
		// Byparr currently supports GET navigation, not authenticated POST. Retry
		// the original request ourselves, preserving our own RuTracker cookie jar.
		data, status, err = t.raw(ctx, method, link, body)
		if err != nil {
			return nil, err
		}
		if protectedPage(string(data)) {
			return nil, fmt.Errorf("Cloudflare отклонил запрос после Byparr; проверьте одинаковый внешний IP и совместимость сессии")
		}
	}
	if status != 200 {
		return nil, fmt.Errorf("RuTracker вернул HTTP %d", status)
	}
	return data, nil
}
func (t *Tracker) hasSession() bool {
	origin, _ := url.Parse("https://rutracker.org/forum/")
	for _, c := range t.client.Jar.Cookies(origin) {
		if c.Name == "bb_session" && c.Value != "" {
			return true
		}
	}
	return false
}
func (t *Tracker) login(ctx context.Context) error {
	if t.config.TrackerLogin == "" || t.config.TrackerPassword == "" {
		return fmt.Errorf("задайте RUTRACKER_LOGIN и RUTRACKER_PASSWORD")
	}
	encode := func(s string) (string, error) {
		b, e := charmap.Windows1251.NewEncoder().Bytes([]byte(s))
		return string(b), e
	}
	login, err := encode(t.config.TrackerLogin)
	if err != nil {
		return fmt.Errorf("не удалось преобразовать кодировку логина RuTracker")
	}
	password, err := encode(t.config.TrackerPassword)
	if err != nil {
		return fmt.Errorf("не удалось преобразовать кодировку пароля RuTracker")
	}
	label, _ := encode("Вход")
	form := url.Values{"login_username": {login}, "login_password": {password}, "login": {label}}
	data, err := t.request(ctx, http.MethodPost, "https://rutracker.org/forum/login.php", []byte(form.Encode()))
	if err != nil {
		return err
	}
	if !t.hasSession() {
		if strings.Contains(strings.ToLower(string(data)), "captcha") {
			return fmt.Errorf("RuTracker требует ручного ввода CAPTCHA при входе")
		}
		return fmt.Errorf("RuTracker не подтвердил авторизацию; проверьте учётные данные")
	}
	return nil
}
func (t *Tracker) page(ctx context.Context, link string) ([]byte, error) {
	if t.config.EmbeddedBrowser {
		return t.browser.page(ctx, link)
	}
	if !t.hasSession() {
		if err := t.login(ctx); err != nil {
			return nil, err
		}
	}
	data, err := t.request(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	if strings.Contains(string(data), "login_username") && strings.Contains(string(data), "login_password") {
		if err = t.login(ctx); err != nil {
			return nil, err
		}
		return t.request(ctx, http.MethodGet, link, nil)
	}
	return data, nil
}
func (t *Tracker) torrent(ctx context.Context, id int64) ([]byte, error) {
	if t.config.EmbeddedBrowser {
		return t.browser.torrent(ctx, id)
	}
	if !t.hasSession() {
		if err := t.login(ctx); err != nil {
			return nil, err
		}
	}
	origin, _ := url.Parse("https://rutracker.org/forum/")
	t.client.Jar.SetCookies(origin, []*http.Cookie{{Name: "bb_dl", Value: strconv.FormatInt(id, 10), Path: "/forum/", Secure: true}})
	return t.request(ctx, http.MethodPost, fmt.Sprintf("https://rutracker.org/forum/dl.php?t=%d", id), nil)
}
