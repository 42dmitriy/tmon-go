package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Byparr struct {
	proxy    string
	endpoint string
	timeout  time.Duration
	client   *http.Client
}
type ByparrSolution struct {
	URL       string `json:"url"`
	Status    int    `json:"status"`
	Response  string `json:"response"`
	UserAgent string `json:"userAgent"`
	Cookies   []struct {
		Name    string  `json:"name"`
		Value   string  `json:"value"`
		Domain  string  `json:"domain"`
		Path    string  `json:"path"`
		Secure  bool    `json:"secure"`
		Expires float64 `json:"expires"`
	} `json:"cookies"`
}

func newByparr(c Config) *Byparr {
	if c.ByparrURL == "" {
		return nil
	}
	timeout := c.ByparrTimeout
	if timeout == 0 {
		timeout = 120 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Byparr{proxy: c.Proxy, endpoint: strings.TrimRight(c.ByparrURL, "/") + "/v1", timeout: timeout, client: &http.Client{Transport: transport, Timeout: timeout + 10*time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (b *Byparr) get(ctx context.Context, link string) (ByparrSolution, error) {
	var result struct {
		Status   string         `json:"status"`
		Solution ByparrSolution `json:"solution"`
	}
	payload := map[string]any{"cmd": "request.get", "url": link, "maxTimeout": b.timeout.Milliseconds()}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, bytes.NewReader(jsonBytes(payload)))
	if err != nil {
		return result.Solution, fmt.Errorf("не удалось создать запрос Byparr")
	}
	req.Header.Set("Content-Type", "application/json")
	if u, e := proxyURL(b.proxy); e != nil {
		return result.Solution, fmt.Errorf("Некорректный прокси Byparr")
	} else if u != nil {
		if u.User != nil {
			req.Header.Set("X-Proxy-Username", u.User.Username())
			p, _ := u.User.Password()
			req.Header.Set("X-Proxy-Password", p)
		}
		u.User = nil
		if u.Scheme == "socks5h" {
			u.Scheme = "socks5"
		}
		req.Header.Set("X-Proxy-Server", u.String())
	}
	res, err := b.client.Do(req)
	if err != nil {
		return result.Solution, fmt.Errorf("внешний Byparr недоступен или превысил время ожидания")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return result.Solution, fmt.Errorf("внешний Byparr вернул HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
	if err != nil || len(data) > 8<<20 {
		return result.Solution, fmt.Errorf("слишком большой или неполный ответ Byparr")
	}
	if err = json.Unmarshal(data, &result); err != nil || result.Status != "ok" || result.Solution.Status != 200 {
		return result.Solution, fmt.Errorf("Byparr не подтвердил успешное прохождение проверки")
	}
	target, e := url.Parse(link)
	final, e2 := url.Parse(result.Solution.URL)
	if e != nil || e2 != nil || final.Scheme != "https" || final.Host != target.Host || final.User != nil {
		return result.Solution, fmt.Errorf("Byparr вернул неожиданный адрес страницы")
	}
	if protectedPage(result.Solution.Response) {
		return result.Solution, fmt.Errorf("Byparr вернул непройденную проверку Cloudflare")
	}
	if result.Solution.UserAgent == "" || len(result.Solution.UserAgent) > 1024 || strings.ContainsAny(result.Solution.UserAgent, "\r\n") {
		return result.Solution, fmt.Errorf("Byparr вернул некорректный User-Agent")
	}
	return result.Solution, nil
}
