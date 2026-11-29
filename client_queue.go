package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ClientQueueStatus struct {
	Pending  int64  `json:"pending"`
	Retrying int64  `json:"retrying"`
	Error    string `json:"error"`
}
type ClientJob struct {
	TopicID            int64
	File, Title, Error string
	Attempts           int
}

func queueClientTx(tx *sql.Tx, id int64, file string, force bool) error {
	_, err := tx.Exec(`INSERT INTO client_jobs(topic_id,file,queued_at) VALUES(?,?,?) ON CONFLICT(topic_id) DO UPDATE SET file=excluded.file,status='pending',hash='',attempts=0,next_attempt='',error='',queued_at=excluded.queued_at,sent_at='' WHERE client_jobs.file!=excluded.file OR ?`, id, file, now(), force)
	return err
}
func (s *Store) enqueueLatestClient(id int64) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var file string
	if err = tx.QueryRow(`SELECT file FROM topics WHERE id=?`, id).Scan(&file); err != nil {
		return fmt.Errorf("тема не найдена")
	}
	if file == "" {
		return fmt.Errorf("torrent-файл ещё не сохранён")
	}
	if err = queueClientTx(tx, id, file, true); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) deleteTopic(id int64) (bool, error) {
	tx, err := s.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`DELETE FROM client_jobs WHERE topic_id=?`, id); err != nil {
		return false, err
	}
	result, err := tx.Exec(`DELETE FROM topics WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return count > 0, nil
}
func (s *Store) clientQueueStatus() (ClientQueueStatus, error) {
	var status ClientQueueStatus
	if err := s.QueryRow(`SELECT count(*),coalesce(sum(attempts>0),0) FROM client_jobs WHERE status='pending'`).Scan(&status.Pending, &status.Retrying); err != nil {
		return status, err
	}
	err := s.QueryRow(`SELECT error FROM client_jobs WHERE status='pending' AND error!='' ORDER BY queued_at DESC LIMIT 1`).Scan(&status.Error)
	if err == sql.ErrNoRows {
		err = nil
	}
	return status, err
}
func (s *Store) clientResult(job ClientJob, result QbitResult, message, next string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var affected sql.Result
	if message == "" {
		affected, err = tx.Exec(`UPDATE client_jobs SET status='sent',hash=?,sent_at=?,error='',next_attempt='' WHERE topic_id=? AND file=? AND status='pending'`, result.Hash, now(), job.TopicID, job.File)
	} else {
		affected, err = tx.Exec(`UPDATE client_jobs SET attempts=attempts+1,error=?,next_attempt=? WHERE topic_id=? AND file=? AND status='pending'`, message, next, job.TopicID, job.File)
	}
	if err != nil {
		return err
	}
	n, err := affected.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return tx.Commit()
	}
	increments := map[string]int64{}
	values := map[string]int64{"qbittorrent.last_attempt_unix": time.Now().Unix()}
	kind, event := "info", ""
	if message == "" {
		increments["qbittorrent.confirmed_total"] = 1
		values["qbittorrent.last_success_unix"] = time.Now().Unix()
		event = "Торрент добавлен в qBittorrent: " + job.Title
		if result.AlreadyPresent {
			increments["qbittorrent.already_present_total"] = 1
			event = "Торрент уже есть в qBittorrent: " + job.Title
		}
	} else {
		increments["qbittorrent.errors_total"] = 1
		if job.Error != message {
			kind = "error"
			event = job.Title + ": " + message
		}
	}
	if err = metricsTx(tx, increments, values); err != nil {
		return err
	}
	if event != "" {
		if _, err = tx.Exec(`INSERT INTO events(at,kind,message) VALUES(?,?,?)`, now(), kind, event); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (a *App) signalClient() {
	if a.clientWake == nil {
		return
	}
	select {
	case a.clientWake <- struct{}{}:
	default:
	}
}
func (a *App) deliverClient(ctx context.Context) {
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	if a.qbit == nil {
		return
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	rows, err := a.store.QueryContext(ctx, `SELECT j.topic_id,j.file,t.title,j.error,j.attempts FROM client_jobs j JOIN topics t ON t.id=j.topic_id WHERE j.status='pending' AND j.next_attempt<=? ORDER BY j.queued_at LIMIT 5`, now())
	if err != nil {
		a.logError(err)
		return
	}
	jobs := []ClientJob{}
	for rows.Next() {
		var job ClientJob
		if err = rows.Scan(&job.TopicID, &job.File, &job.Title, &job.Error, &job.Attempts); err != nil {
			rows.Close()
			a.logError(err)
			return
		}
		jobs = append(jobs, job)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		a.logError(err)
		return
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return
		}
		var data []byte
		var result QbitResult
		if filepath.Base(job.File) != job.File || !strings.HasSuffix(job.File, ".torrent") {
			err = fmt.Errorf("некорректное имя сохранённого torrent-файла")
		} else {
			data, err = os.ReadFile(filepath.Join(a.config.DataDir, "torrents", job.File))
			if err != nil {
				err = fmt.Errorf("не удалось прочитать сохранённый torrent-файл")
			}
		}
		if err == nil {
			request, cancel := context.WithTimeout(ctx, 45*time.Second)
			result, err = a.qbit.add(request, data)
			cancel()
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			a.logError(a.store.clientResult(job, result, "", ""))
			continue
		}
		attempt := job.Attempts
		if attempt > 7 {
			attempt = 7
		}
		delay := time.Duration(1<<attempt) * 30 * time.Second
		if delay > time.Hour {
			delay = time.Hour
		}
		a.logError(a.store.clientResult(job, QbitResult{}, err.Error(), time.Now().Add(delay).UTC().Format(time.RFC3339)))
	}
}
func (a *App) clientWorker(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		a.deliverClient(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-a.clientWake:
		}
	}
}
