package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	_ "modernc.org/sqlite"
	"time"
)

type Topic struct {
	ClientState string `json:"client_state"`
	ClientError string `json:"client_error"`
	ClientHash  string `json:"client_hash"`
	ID          int64  `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Paused      bool   `json:"paused"`
	Fingerprint string `json:"-"`
	Updated     string `json:"updated"`
	Checked     string `json:"checked"`
	Error       string `json:"error"`
	File        string `json:"file"`
}
type Event struct {
	ID      int64  `json:"id"`
	At      string `json:"at"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}
type Store struct{ *sql.DB }

func openStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS topics(id INTEGER PRIMARY KEY, url TEXT UNIQUE NOT NULL, title TEXT NOT NULL DEFAULT '', paused INTEGER NOT NULL DEFAULT 0, fingerprint TEXT NOT NULL DEFAULT '', updated TEXT NOT NULL DEFAULT '', checked TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', file TEXT NOT NULL DEFAULT '');
 CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY, at TEXT NOT NULL, kind TEXT NOT NULL, message TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS outbox(id INTEGER PRIMARY KEY, body TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_attempt TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '');
 CREATE TABLE IF NOT EXISTS monitoring(name TEXT PRIMARY KEY, value INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS client_jobs(topic_id INTEGER PRIMARY KEY, file TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending', hash TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0, next_attempt TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', queued_at TEXT NOT NULL, sent_at TEXT NOT NULL DEFAULT '');
 PRAGMA user_version=1;`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}
func (s *Store) topics() ([]Topic, error) {
	rows, err := s.Query(`SELECT t.id,t.url,t.title,t.paused,t.fingerprint,t.updated,t.checked,t.error,t.file,CASE WHEN j.status='pending' AND j.error!='' THEN 'error' ELSE coalesce(j.status,'') END,coalesce(j.error,''),coalesce(j.hash,'') FROM topics t LEFT JOIN client_jobs j ON j.topic_id=t.id ORDER BY t.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Topic{}
	for rows.Next() {
		var t Topic
		if err = rows.Scan(&t.ID, &t.URL, &t.Title, &t.Paused, &t.Fingerprint, &t.Updated, &t.Checked, &t.Error, &t.File, &t.ClientState, &t.ClientError, &t.ClientHash); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (s *Store) events() ([]Event, error) {
	rows, err := s.Query(`SELECT id,at,kind,message FROM events ORDER BY id DESC LIMIT 80`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err = rows.Scan(&e.ID, &e.At, &e.Kind, &e.Message); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
func now() string { return time.Now().UTC().Format(time.RFC3339) }
func (s *Store) event(kind, msg string) error {
	_, err := s.Exec(`INSERT INTO events(at,kind,message) VALUES(?,?,?)`, now(), kind, msg)
	return err
}
func (s *Store) addTopic(id int64, url string) error {
	_, err := s.Exec(`INSERT INTO topics(id,url,title) VALUES(?,?,?)`, id, url, fmt.Sprintf("Тема #%d", id))
	return err
}
func (s *Store) failure(t Topic, msg string, notify bool) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE topics SET checked=?,error=? WHERE id=?`, now(), msg, t.ID)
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
	if err = metricsTx(tx, map[string]int64{"tracker.checks_total": 1, "tracker.errors_total": 1}, nil); err != nil {
		return err
	}
	if msg != t.Error {
		if _, err = tx.Exec(`INSERT INTO events(at,kind,message) VALUES(?,?,?)`, now(), "error", t.Title+": "+msg); err != nil {
			return err
		}
		if notify {
			if _, err = tx.Exec(`INSERT INTO outbox(body) VALUES(?)`, "Ошибка мониторинга\n"+t.Title+"\n"+msg+"\n"+t.URL); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
func (s *Store) success(t Topic, title, fingerprint, file, message string, notify bool) error {
	return s.saveSuccess(t, title, fingerprint, file, message, notify, false)
}
func (s *Store) saveSuccess(t Topic, title, fingerprint, file, message string, notify, sendClient bool) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed := fingerprint != t.Fingerprint
	updated := t.Updated
	if changed {
		updated = now()
	}
	result, err := tx.Exec(`UPDATE topics SET title=?,fingerprint=?,file=?,updated=?,checked=?,error='' WHERE id=?`, title, fingerprint, file, updated, now(), t.ID)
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
	if sendClient && file != "" {
		if err = queueClientTx(tx, t.ID, file, false); err != nil {
			return err
		}
	}
	increments := map[string]int64{"tracker.checks_total": 1}
	if file != "" && (changed || t.File == "") {
		increments["tracker.downloads_total"] = 1
	}
	if err = metricsTx(tx, increments, map[string]int64{"tracker.last_success_unix": time.Now().Unix()}); err != nil {
		return err
	}
	if changed {
		if _, err = tx.Exec(`INSERT INTO events(at,kind,message) VALUES(?,?,?)`, now(), "update", message); err != nil {
			return err
		}
		if notify {
			if _, err = tx.Exec(`INSERT INTO outbox(body) VALUES(?)`, message+"\n"+t.URL); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
func (s *Store) outboxStatus() (map[string]any, error) {
	var n int
	var last sql.NullString
	if err := s.QueryRow(`SELECT count(*) FROM outbox`).Scan(&n); err != nil {
		return nil, err
	}
	if err := s.QueryRow(`SELECT error FROM outbox WHERE error!='' ORDER BY id DESC LIMIT 1`).Scan(&last); err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	return map[string]any{"pending": n, "error": last.String}, nil
}
func jsonBytes(v any) []byte { b, _ := json.Marshal(v); return b }
