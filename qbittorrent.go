package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var errQbitAuth = errors.New("qBittorrent: вход не подтверждён; проверьте логин и пароль Web UI")
var qbitVersionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+[0-9A-Za-z.+_-]*$`)

type QbitResult struct {
	Hash           string
	AlreadyPresent bool
}
type QBittorrent struct {
	gate          chan struct{}
	config        Config
	client        *http.Client
	authenticated bool
	authFailedAt  time.Time
}

func newQBittorrent(c Config) *QBittorrent {
	if c.QbitURL == "" {
		return nil
	}
	jar, _ := cookiejar.New(nil)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &QBittorrent{gate: make(chan struct{}, 1), config: c, client: &http.Client{Transport: transport, Jar: jar, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (q *QBittorrent) lock(ctx context.Context) error {
	select {
	case q.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (q *QBittorrent) raw(ctx context.Context, method, path, contentType string, data []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, q.config.QbitURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, 0, fmt.Errorf("qBittorrent: некорректный адрес API")
	}
	origin := req.URL.Scheme + "://" + req.URL.Host
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", q.config.QbitURL+"/")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := q.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("qBittorrent недоступен: проверьте адрес, порт и сетевой экран")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return nil, res.StatusCode, fmt.Errorf("qBittorrent вернул неполный или слишком большой ответ")
	}
	return body, res.StatusCode, nil
}
func (q *QBittorrent) login(ctx context.Context, force bool) error {
	if q.authenticated && !force {
		return nil
	}
	if q.config.QbitUsername == "" && q.config.QbitPassword == "" {
		q.authenticated = true
		return nil
	}
	if !q.authFailedAt.IsZero() && time.Since(q.authFailedAt) < time.Minute {
		return errQbitAuth
	}
	body, status, err := q.raw(ctx, http.MethodPost, "/api/v2/auth/login", "application/x-www-form-urlencoded", []byte(url.Values{"username": {q.config.QbitUsername}, "password": {q.config.QbitPassword}}.Encode()))
	if err != nil {
		return err
	}
	// Older Web API versions return 200 + Ok.; modern versions return 204.
	// The next authenticated API request still has to succeed with the cookie jar.
	legacyOK := status == http.StatusOK && strings.TrimSpace(string(body)) == "Ok."
	modernOK := status == http.StatusNoContent && len(bytes.TrimSpace(body)) == 0
	if !legacyOK && !modernOK {
		q.authenticated = false
		q.authFailedAt = time.Now()
		return errQbitAuth
	}
	q.authenticated = true
	q.authFailedAt = time.Time{}
	return nil
}
func (q *QBittorrent) request(ctx context.Context, method, path, contentType string, data []byte) ([]byte, error) {
	if err := q.login(ctx, false); err != nil {
		return nil, err
	}
	body, status, err := q.raw(ctx, method, path, contentType, data)
	if err != nil {
		return nil, err
	}
	if status == 401 || status == 403 {
		q.authenticated = false
		if q.config.QbitUsername == "" {
			return nil, errQbitAuth
		}
		if err = q.login(ctx, true); err != nil {
			return nil, err
		}
		body, status, err = q.raw(ctx, method, path, contentType, data)
		if err != nil {
			return nil, err
		}
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("qBittorrent API вернул HTTP %d", status)
	}
	return body, nil
}
func (q *QBittorrent) check(ctx context.Context) (string, error) {
	if err := q.lock(ctx); err != nil {
		return "", err
	}
	defer func() { <-q.gate }()
	body, err := q.request(ctx, http.MethodGet, "/api/v2/app/version", "", nil)
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(body))
	if len(version) > 64 || !qbitVersionPattern.MatchString(version) {
		return "", fmt.Errorf("по указанному адресу не подтверждён Web API qBittorrent")
	}
	return version, nil
}
func (q *QBittorrent) contains(ctx context.Context, hash string) (bool, error) {
	body, err := q.request(ctx, http.MethodGet, "/api/v2/torrents/info?hashes="+url.QueryEscape(hash), "", nil)
	if err != nil {
		return false, err
	}
	var torrents []struct {
		Hash string `json:"hash"`
	}
	if err = json.Unmarshal(body, &torrents); err != nil {
		return false, fmt.Errorf("qBittorrent вернул некорректный список торрентов")
	}
	for _, torrent := range torrents {
		if strings.EqualFold(torrent.Hash, hash) {
			return true, nil
		}
	}
	return false, nil
}
func (q *QBittorrent) add(ctx context.Context, data []byte) (QbitResult, error) {
	if err := q.lock(ctx); err != nil {
		return QbitResult{}, err
	}
	defer func() { <-q.gate }()
	hash, err := torrentInfoHash(data)
	if err != nil {
		return QbitResult{}, err
	}
	present, err := q.contains(ctx, hash)
	if err != nil {
		return QbitResult{}, err
	}
	if present {
		return QbitResult{Hash: hash, AlreadyPresent: true}, nil
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("torrents", hash+".torrent")
	if err != nil {
		return QbitResult{}, err
	}
	if _, err = part.Write(data); err != nil {
		return QbitResult{}, err
	}
	fields := map[string]string{"paused": strconv.FormatBool(q.config.QbitPaused), "stopped": strconv.FormatBool(q.config.QbitPaused)}
	if q.config.QbitSavePath != "" {
		fields["savepath"] = q.config.QbitSavePath
		fields["autoTMM"] = "false"
	}
	if q.config.QbitCategory != "" {
		fields["category"] = q.config.QbitCategory
	}
	for key, value := range fields {
		if err = writer.WriteField(key, value); err != nil {
			return QbitResult{}, err
		}
	}
	if err = writer.Close(); err != nil {
		return QbitResult{}, err
	}
	response, err := q.request(ctx, http.MethodPost, "/api/v2/torrents/add", writer.FormDataContentType(), body.Bytes())
	if err != nil {
		return QbitResult{}, err
	}
	if strings.EqualFold(strings.TrimSpace(string(response)), "Fails.") {
		return QbitResult{}, fmt.Errorf("qBittorrent отказался добавить torrent-файл")
	}
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return QbitResult{}, ctx.Err()
			case <-timer.C:
			}
		}
		present, err = q.contains(ctx, hash)
		if err != nil {
			return QbitResult{}, err
		}
		if present {
			return QbitResult{Hash: hash}, nil
		}
	}
	return QbitResult{}, fmt.Errorf("qBittorrent ещё не подтвердил торрент по info-hash; запрос останется в очереди")
}
