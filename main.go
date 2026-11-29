package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed web/*
var web embed.FS

type App struct {
	configMu   sync.RWMutex
	qbit       *QBittorrent
	clientWake chan struct{}
	clientMu   sync.Mutex
	started    time.Time
	config     Config
	store      *Store
	tracker    *Tracker
	browser    *Browser
	telegram   *Telegram
	running    atomic.Bool
	run        chan struct{}
}

func (a *App) logError(err error) {
	if err != nil {
		log.Printf("storage: %v", err)
	}
}
func (a *App) check(ctx context.Context) {
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	if !a.running.CompareAndSwap(false, true) {
		return
	}
	defer a.running.Store(false)
	started := time.Now()
	attempted, failures := int64(0), int64(0)
	a.logError(a.store.recordMetrics(map[string]int64{"scheduler.runs_total": 1}, map[string]int64{"scheduler.last_started_unix": started.Unix()}))
	defer func() {
		increments := map[string]int64{}
		values := map[string]int64{"scheduler.last_finished_unix": time.Now().Unix(), "scheduler.last_duration_ms": time.Since(started).Milliseconds(), "scheduler.last_topics": attempted, "scheduler.last_errors": failures}
		if failures > 0 || ctx.Err() != nil {
			increments["scheduler.failed_runs_total"] = 1
		} else if attempted > 0 {
			values["scheduler.last_success_unix"] = time.Now().Unix()
		}
		a.logError(a.store.recordMetrics(increments, values))
	}()
	topics, err := a.store.topics()
	if err != nil {
		failures++
		a.logError(err)
		return
	}
	for _, t := range topics {
		if t.Paused {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		data, err := a.tracker.page(ctx, t.URL)
		attempted++
		var title, stamp string
		if err == nil {
			title, stamp, err = parseTopic(data)
		}
		file := t.File
		if err == nil && (stamp != t.Fingerprint || t.File == "") {
			var torrent []byte
			torrent, err = a.tracker.torrent(ctx, t.ID)
			if err == nil {
				err = validTorrent(torrent)
			}
			if err == nil {
				// Content-addressed filename: retrying after a crash does not overwrite a previous version.
				sum := sha256.Sum256(torrent)
				file = fmt.Sprintf("%d-%x.torrent", t.ID, sum[:8])
				dest := filepath.Join(a.config.DataDir, "torrents", file)
				var tmp *os.File
				tmp, err = os.CreateTemp(filepath.Dir(dest), ".torrent-*")
				if err == nil {
					tmpName := tmp.Name()
					_, err = tmp.Write(torrent)
					if e := tmp.Sync(); err == nil {
						err = e
					}
					if e := tmp.Close(); err == nil {
						err = e
					}
					if err == nil {
						err = os.Rename(tmpName, dest)
					}
					if err != nil {
						os.Remove(tmpName)
					}
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			a.logError(a.store.failure(t, err.Error(), a.telegram.enabled()))
			continue
		}
		message := "Обновилась раздача: " + title
		if t.Fingerprint == "" {
			message = "Начато наблюдение: " + title + ". Исходный торрент сохранён."
		}
		if err = a.store.saveSuccess(t, title, stamp, file, message, a.telegram.enabled(), a.qbit != nil); err != nil {
			failures++
			a.logError(err)
		} else {
			a.signalClient()
		}
	}
}
func (a *App) worker(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.configMu.RLock()
			interval := a.config.Interval
			a.configMu.RUnlock()
			if time.Since(last) >= interval {
				a.check(ctx)
				last = time.Now()
			}
		case <-a.run:
			a.check(ctx)
			last = time.Now()
		}
	}
}
func (a *App) notifications(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		a.deliver(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func reply(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(value)
}
func apiError(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		apiError(w, 415, "Ожидается JSON")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		apiError(w, 400, "Некорректный запрос")
		return false
	}
	return true
}
func (a *App) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) { a.settingsView(w) })
	mux.HandleFunc("PUT /api/settings", a.updateSettings)
	mux.HandleFunc("POST /api/proxy/test", a.testProxy)
	mux.HandleFunc("GET /api/monitoring", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		metrics, err := a.monitoring(ctx)
		if err != nil {
			apiError(w, 503, "Хранилище статистики недоступно")
			return
		}
		reply(w, 200, metrics)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := a.store.PingContext(ctx); err != nil {
			reply(w, 503, map[string]int{"up": 0, "database_up": 0})
			return
		}
		reply(w, 200, map[string]int{"up": 1, "database_up": 1})
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		queue, err := a.store.outboxStatus()
		if err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		clientQueue, err := a.store.clientQueueStatus()
		if err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		reply(w, 200, map[string]any{"running": a.running.Load(), "interval": a.config.Interval.String(), "browser_enabled": a.config.EmbeddedBrowser, "browser_available": a.config.EmbeddedBrowser && browserPath(a.config) != "", "byparr_configured": a.config.ByparrURL != "", "tracker_configured": a.config.TrackerLogin != "", "telegram_configured": a.telegram.enabled(), "telegram_queue": queue, "qbittorrent_configured": a.qbit != nil, "qbittorrent_queue": clientQueue})
	})
	mux.HandleFunc("GET /api/topics", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.store.topics()
		if err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		reply(w, 200, v)
	})
	mux.HandleFunc("POST /api/topics", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			URL string `json:"url"`
		}
		if !decode(w, r, &v) {
			return
		}
		id, link, err := topicURL(v.URL)
		if err != nil {
			apiError(w, 400, err.Error())
			return
		}
		if err = a.store.addTopic(id, link); err != nil {
			apiError(w, 409, "Тема уже существует или не удалось сохранить запись")
			return
		}
		a.logError(a.store.event("info", fmt.Sprintf("Добавлена тема #%d", id)))
		reply(w, 201, map[string]any{"id": id})
		select {
		case a.run <- struct{}{}:
		default:
		}
	})
	mux.HandleFunc("PATCH /api/topics/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			apiError(w, 400, "Некорректный ID")
			return
		}
		var v struct {
			Paused bool `json:"paused"`
		}
		if !decode(w, r, &v) {
			return
		}
		result, err := a.store.Exec(`UPDATE topics SET paused=? WHERE id=?`, v.Paused, id)
		if err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		n, _ := result.RowsAffected()
		if n == 0 {
			apiError(w, 404, "Тема не найдена")
			return
		}
		reply(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("DELETE /api/topics/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			apiError(w, 400, "Некорректный ID")
			return
		}
		found, err := a.store.deleteTopic(id)
		if err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		if !found {
			apiError(w, 404, "Тема не найдена")
			return
		}
		reply(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/check", func(w http.ResponseWriter, r *http.Request) {
		select {
		case a.run <- struct{}{}:
		default:
		}
		reply(w, 202, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/qbittorrent/test", func(w http.ResponseWriter, r *http.Request) {
		if a.qbit == nil {
			apiError(w, 400, "qBittorrent не настроен")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		version, err := a.qbit.check(ctx)
		if err != nil {
			apiError(w, 502, err.Error())
			return
		}
		reply(w, 200, map[string]any{"ok": true, "version": version})
	})
	mux.HandleFunc("POST /api/topics/{id}/client", func(w http.ResponseWriter, r *http.Request) {
		if a.qbit == nil {
			apiError(w, 400, "qBittorrent не настроен")
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			apiError(w, 400, "Некорректный ID")
			return
		}
		if err = a.store.enqueueLatestClient(id); err != nil {
			apiError(w, 422, err.Error())
			return
		}
		a.signalClient()
		reply(w, 202, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/qbittorrent/retry", func(w http.ResponseWriter, r *http.Request) {
		if a.qbit == nil {
			apiError(w, 400, "qBittorrent не настроен")
			return
		}
		if _, err := a.store.Exec(`UPDATE client_jobs SET next_attempt='' WHERE status='pending'`); err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		a.signalClient()
		reply(w, 202, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.store.events()
		if err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		reply(w, 200, v)
	})
	mux.HandleFunc("GET /api/topics/{id}/torrent", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			apiError(w, 400, "Некорректный ID")
			return
		}
		var file string
		if err = a.store.QueryRow(`SELECT file FROM topics WHERE id=?`, id).Scan(&file); err != nil || file == "" {
			apiError(w, 404, "Файл ещё не сохранён")
			return
		}
		if filepath.Base(file) != file {
			apiError(w, 500, "Некорректное имя файла")
			return
		}
		w.Header().Set("Content-Type", "application/x-bittorrent")
		w.Header().Set("Content-Disposition", `attachment; filename="`+file+`"`)
		http.ServeFile(w, r, filepath.Join(a.config.DataDir, "torrents", file))
	})
	mux.HandleFunc("POST /api/telegram/test", func(w http.ResponseWriter, r *http.Request) {
		if !a.telegram.enabled() {
			apiError(w, 400, "Telegram не настроен")
			return
		}
		if _, err := a.store.Exec(`INSERT INTO outbox(body) VALUES(?)`, "TorrentMonitor: тестовое уведомление. Связь работает."); err != nil {
			apiError(w, 500, "Ошибка базы данных")
			return
		}
		reply(w, 202, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		data, _ := web.ReadFile("web/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(data)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.configMu.RLock()
		readLocked := true
		defer func() {
			if readLocked {
				a.configMu.RUnlock()
			}
		}()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			expected := sha256.Sum256([]byte(a.config.MonitoringToken))
			actual := sha256.Sum256([]byte(strings.TrimPrefix(auth, "Bearer ")))
			if a.config.MonitoringToken == "" || subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
				apiError(w, 401, "Неверный ключ мониторинга")
				return
			}
			if (r.Method != "GET" && r.Method != "HEAD") || (r.URL.Path != "/api/monitoring" && r.URL.Path != "/healthz") {
				apiError(w, 403, "Ключ предназначен только для чтения статистики")
				return
			}
			mux.ServeHTTP(w, r)
			return
		}
		if a.config.Password != "" {
			user, pass, ok := r.BasicAuth()
			expected := sha256.Sum256([]byte(a.config.Password))
			actual := sha256.Sum256([]byte(pass))
			if !ok || user != "admin" || subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="TorrentMonitor", charset="UTF-8"`)
				apiError(w, 401, "Требуется вход")
				return
			}
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if origin := r.Header.Get("Origin"); origin != "" {
				u, e := url.Parse(origin)
				if e != nil || u.Host != r.Host {
					apiError(w, 403, "Запрос с другого сайта запрещён")
					return
				}
			}
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				apiError(w, 403, "Запрос с другого сайта запрещён")
				return
			}
		}
		if r.URL.Path == "/api/settings" && r.Method == http.MethodPut {
			a.configMu.RUnlock()
			readLocked = false
			if !a.configMu.TryLock() {
				apiError(w, 409, "Идёт проверка или отправка. Дождитесь завершения и сохраните настройки повторно.")
				return
			}
			defer a.configMu.Unlock()
		}
		mux.ServeHTTP(w, r)
	})
}
func main() {
	c, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	store, err := openStore(filepath.Join(c.DataDir, "tmon.sqlite"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	b := &Browser{config: c, parent: ctx}
	tracker, err := newTracker(c, b)
	if err != nil {
		log.Fatal("invalid tracker proxy configuration")
	}
	a := &App{config: c, store: store, browser: b, tracker: tracker, run: make(chan struct{}, 1)}
	a.telegram, err = newTelegram(c)
	if err != nil {
		log.Fatal("invalid Telegram proxy configuration")
	}
	defer func() { a.browser.close() }()
	workerDone := make(chan struct{})
	a.qbit = newQBittorrent(c)
	a.clientWake = make(chan struct{}, 1)
	clientDone := make(chan struct{})
	a.started = time.Now()
	notifyDone := make(chan struct{})
	go func() { defer close(workerDone); a.worker(ctx) }()
	go func() { defer close(notifyDone); a.notifications(ctx) }()
	go func() { defer close(clientDone); a.clientWorker(ctx) }()
	server := &http.Server{Addr: c.Addr, Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		server.Shutdown(shutdown)
	}()
	log.Printf("TorrentMonitor listening on %s", c.Addr)
	if err = server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Print(err)
		cancel()
	}
	cancel()
	<-workerDone
	<-notifyDone
	<-clientDone
}
