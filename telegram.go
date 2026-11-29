package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type Telegram struct {
	token, chat, endpoint string
	thread                int64
	client                *http.Client
}

func newTelegram(c Config) (*Telegram, error) {
	proxy := ""
	if c.ProxyTelegram {
		proxy = c.Proxy
	}
	transport, err := proxyTransport(proxy)
	if err != nil {
		return nil, err
	}
	return &Telegram{token: c.TelegramToken, chat: c.TelegramChat, thread: c.TelegramThread, client: &http.Client{Transport: transport, Timeout: 20 * time.Second}}, nil
}

func (t *Telegram) enabled() bool { return t.token != "" && t.chat != "" }
func (t *Telegram) send(ctx context.Context, text string) (time.Duration, error) {
	if !t.enabled() {
		return 0, fmt.Errorf("Telegram не настроен")
	}
	payload := map[string]any{"chat_id": t.chat, "text": text, "link_preview_options": map[string]bool{"is_disabled": true}}
	if t.thread > 0 {
		payload["message_thread_id"] = t.thread
	}
	endpoint := t.endpoint
	if endpoint == "" {
		endpoint = "https://api.telegram.org"
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint+"/bot"+t.token+"/sendMessage", bytes.NewReader(jsonBytes(payload)))
	if err != nil {
		return 0, fmt.Errorf("не удалось создать запрос Telegram")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := t.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Telegram недоступен; сообщение осталось в очереди")
	}
	defer res.Body.Close()
	var result struct {
		OK         bool `json:"ok"`
		Parameters struct {
			Retry int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err = json.NewDecoder(res.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("некорректный ответ Telegram")
	}
	if res.StatusCode != 200 || !result.OK {
		delay := time.Duration(result.Parameters.Retry) * time.Second
		if delay > 24*time.Hour {
			delay = 24 * time.Hour
		}
		return delay, fmt.Errorf("Telegram отклонил сообщение (HTTP %d); проверьте токен и получателя", res.StatusCode)
	}
	return 0, nil
}
func (a *App) deliver(ctx context.Context) {
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	if !a.telegram.enabled() {
		return
	}
	// Read before making network calls: SQLite has one connection.
	rows, err := a.store.Query(`SELECT id,body,attempts FROM outbox WHERE next_attempt<=? ORDER BY id LIMIT 10`, now())
	if err != nil {
		return
	}
	type pending struct {
		id       int64
		body     string
		attempts int
	}
	items := []pending{}
	for rows.Next() {
		var p pending
		if err = rows.Scan(&p.id, &p.body, &p.attempts); err != nil {
			rows.Close()
			return
		}
		items = append(items, p)
	}
	rows.Close()
	for _, p := range items {
		if ctx.Err() != nil {
			return
		}
		delay, err := a.telegram.send(ctx, p.body)
		if err == nil {
			if e := a.store.deliveryResult(p.id, "", ""); e != nil {
				a.logError(e)
			}
			continue
		}
		exp := p.attempts
		if exp > 7 {
			exp = 7
		}
		backoff := time.Duration(1<<exp) * 30 * time.Second
		if backoff > time.Hour {
			backoff = time.Hour
		}
		if delay < backoff {
			delay = backoff
		}
		if e := a.store.deliveryResult(p.id, err.Error(), time.Now().Add(delay).UTC().Format(time.RFC3339)); e != nil {
			a.logError(e)
		}
		if p.attempts == 0 {
			a.logError(a.store.event("error", err.Error()))
		}
	}
}
