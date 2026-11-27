package main

import (
	"context"
	"database/sql"
	"runtime"
	"time"
)

// All counters are persisted alongside the state changes they describe.
func metricsTx(tx *sql.Tx, increments, values map[string]int64) error {
	for name, value := range increments {
		if _, err := tx.Exec(`INSERT INTO monitoring(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=value+excluded.value`, name, value); err != nil {
			return err
		}
	}
	for name, value := range values {
		if _, err := tx.Exec(`INSERT INTO monitoring(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`, name, value); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) recordMetrics(increments, values map[string]int64) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = metricsTx(tx, increments, values); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) deliveryResult(id int64, message, next string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	values := map[string]int64{"telegram.last_attempt_unix": time.Now().Unix()}
	var result sql.Result
	if message == "" {
		result, err = tx.Exec(`DELETE FROM outbox WHERE id=?`, id)
	} else {
		result, err = tx.Exec(`UPDATE outbox SET attempts=attempts+1,next_attempt=?,error=? WHERE id=?`, next, message, id)
	}
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return tx.Commit()
	}
	key := "telegram.errors_total"
	if message == "" {
		key = "telegram.sent_total"
		values["telegram.last_sent_unix"] = time.Now().Unix()
	}
	if err = metricsTx(tx, map[string]int64{key: 1}, values); err != nil {
		return err
	}
	return tx.Commit()
}

type Monitoring struct {
	SchemaVersion int   `json:"schema_version"`
	Timestamp     int64 `json:"timestamp"`
	Service       struct {
		Up      int   `json:"up"`
		Started int64 `json:"started_unix"`
		Uptime  int64 `json:"uptime_seconds"`
	} `json:"service"`
	Database struct {
		Up int `json:"up"`
	} `json:"database"`
	Scheduler struct {
		Running    int     `json:"running"`
		Interval   int64   `json:"interval_seconds"`
		Runs       int64   `json:"runs_total"`
		FailedRuns int64   `json:"failed_runs_total"`
		Started    int64   `json:"last_started_unix"`
		Finished   int64   `json:"last_finished_unix"`
		Success    int64   `json:"last_success_unix"`
		Duration   float64 `json:"last_duration_seconds"`
		Topics     int64   `json:"last_topics"`
		Errors     int64   `json:"last_errors"`
	} `json:"scheduler"`
	Topics struct {
		Total        int64 `json:"total"`
		Active       int64 `json:"active"`
		Paused       int64 `json:"paused"`
		Errors       int64 `json:"errors"`
		ActiveErrors int64 `json:"active_errors"`
		Unchecked    int64 `json:"unchecked"`
		Stale        int64 `json:"stale"`
	} `json:"topics"`
	Tracker struct {
		Checks    int64 `json:"checks_total"`
		Errors    int64 `json:"errors_total"`
		Downloads int64 `json:"downloads_total"`
		Success   int64 `json:"last_success_unix"`
	} `json:"tracker"`
	Telegram struct {
		Enabled     int   `json:"enabled"`
		Pending     int64 `json:"pending"`
		Retrying    int64 `json:"retrying"`
		Sent        int64 `json:"sent_total"`
		Errors      int64 `json:"errors_total"`
		LastSent    int64 `json:"last_sent_unix"`
		LastAttempt int64 `json:"last_attempt_unix"`
	} `json:"telegram"`
	Browser struct {
		Enabled   int `json:"enabled"`
		Available int `json:"available"`
		Running   int `json:"running"`
	} `json:"browser"`
	Byparr struct {
		Configured int `json:"configured"`
	} `json:"byparr"`
	QBittorrent struct {
		Enabled        int   `json:"enabled"`
		Pending        int64 `json:"pending"`
		Retrying       int64 `json:"retrying"`
		Confirmed      int64 `json:"confirmed_total"`
		AlreadyPresent int64 `json:"already_present_total"`
		Errors         int64 `json:"errors_total"`
		LastAttempt    int64 `json:"last_attempt_unix"`
		LastSuccess    int64 `json:"last_success_unix"`
	} `json:"qbittorrent"`
	Runtime struct {
		Goroutines int    `json:"goroutines"`
		Heap       uint64 `json:"heap_alloc_bytes"`
	} `json:"runtime"`
}

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (a *App) monitoring(ctx context.Context) (Monitoring, error) {
	m := Monitoring{SchemaVersion: 1, Timestamp: time.Now().Unix()}
	// A read transaction gives one SQLite snapshot; polling makes no network calls
	// and never waits for the browser mutex.
	tx, err := a.store.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	cutoff := time.Now().Add(-2 * a.config.Interval).UTC().Format(time.RFC3339)
	err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(paused=0),0),coalesce(sum(paused!=0),0),coalesce(sum(error!=''),0),coalesce(sum(paused=0 AND error!=''),0),coalesce(sum(paused=0 AND checked=''),0),coalesce(sum(paused=0 AND checked!='' AND checked<?),0) FROM topics`, cutoff).Scan(&m.Topics.Total, &m.Topics.Active, &m.Topics.Paused, &m.Topics.Errors, &m.Topics.ActiveErrors, &m.Topics.Unchecked, &m.Topics.Stale)
	if err != nil {
		return m, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(attempts>0),0) FROM outbox`).Scan(&m.Telegram.Pending, &m.Telegram.Retrying); err != nil {
		return m, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(attempts>0),0) FROM client_jobs WHERE status='pending'`).Scan(&m.QBittorrent.Pending, &m.QBittorrent.Retrying); err != nil {
		return m, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT name,value FROM monitoring`)
	if err != nil {
		return m, err
	}
	values := map[string]int64{}
	for rows.Next() {
		var key string
		var value int64
		if err = rows.Scan(&key, &value); err != nil {
			rows.Close()
			return m, err
		}
		values[key] = value
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return m, err
	}
	if err = tx.Commit(); err != nil {
		return m, err
	}
	m.Service.Up = 1
	m.Database.Up = 1
	if !a.started.IsZero() {
		m.Service.Started = a.started.Unix()
		m.Service.Uptime = int64(time.Since(a.started).Seconds())
	}
	m.Scheduler.Running = flag(a.running.Load())
	m.Scheduler.Interval = int64(a.config.Interval.Seconds())
	m.Scheduler.Runs = values["scheduler.runs_total"]
	m.Scheduler.FailedRuns = values["scheduler.failed_runs_total"]
	m.Scheduler.Started = values["scheduler.last_started_unix"]
	m.Scheduler.Finished = values["scheduler.last_finished_unix"]
	m.Scheduler.Success = values["scheduler.last_success_unix"]
	m.Scheduler.Duration = float64(values["scheduler.last_duration_ms"]) / 1000
	m.Scheduler.Topics = values["scheduler.last_topics"]
	m.Scheduler.Errors = values["scheduler.last_errors"]
	m.Tracker.Checks = values["tracker.checks_total"]
	m.Tracker.Errors = values["tracker.errors_total"]
	m.Tracker.Downloads = values["tracker.downloads_total"]
	m.Tracker.Success = values["tracker.last_success_unix"]
	m.Telegram.Enabled = flag(a.telegram.enabled())
	m.Telegram.Sent = values["telegram.sent_total"]
	m.Telegram.Errors = values["telegram.errors_total"]
	m.Telegram.LastSent = values["telegram.last_sent_unix"]
	m.Telegram.LastAttempt = values["telegram.last_attempt_unix"]
	m.Browser.Enabled = flag(a.config.EmbeddedBrowser)
	m.Browser.Available = flag(a.config.EmbeddedBrowser && browserPath(a.config) != "")
	m.Byparr.Configured = flag(a.config.ByparrURL != "")
	m.QBittorrent.Enabled = flag(a.qbit != nil)
	m.QBittorrent.Confirmed = values["qbittorrent.confirmed_total"]
	m.QBittorrent.AlreadyPresent = values["qbittorrent.already_present_total"]
	m.QBittorrent.Errors = values["qbittorrent.errors_total"]
	m.QBittorrent.LastAttempt = values["qbittorrent.last_attempt_unix"]
	m.QBittorrent.LastSuccess = values["qbittorrent.last_success_unix"]
	if a.browser != nil {
		m.Browser.Running = flag(a.browser.active.Load())
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	m.Runtime.Heap = mem.HeapAlloc
	m.Runtime.Goroutines = runtime.NumGoroutine()
	return m, nil
}
