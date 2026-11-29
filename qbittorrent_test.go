package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var fixtureTorrent = []byte("d4:infod4:name4:test6:lengthi123eee")

func TestTorrentHashUsesRawInfoDictionary(t *testing.T) {
	info := []byte("d4:name4:test6:lengthi123ee")
	sum := sha1.Sum(info)
	actual, err := torrentInfoHash(fixtureTorrent)
	if err != nil || actual != hex.EncodeToString(sum[:]) {
		t.Fatal(actual, err)
	}
	withExtra := []byte("d8:announce9:https://x4:infod4:name4:test6:lengthi123eee")
	other, err := torrentInfoHash(withExtra)
	if err != nil || other != actual {
		t.Fatal("tracker metadata changed info hash", other, err)
	}
}
func TestQbitLoginUploadConfirmAndDuplicate(t *testing.T) {
	hash, _ := torrentInfoHash(fixtureTorrent)
	present := false
	loginCalls, uploads, lookups := 0, 0, 0
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != server.URL || r.Header.Get("Referer") != server.URL+"/" {
			t.Error("CSRF origin headers missing")
		}
		if r.URL.Path == "/api/v2/auth/login" {
			loginCalls++
			r.ParseForm()
			if r.Form.Get("username") != "user" || r.Form.Get("password") != "private&password" {
				t.Error("invalid credentials payload")
			}
			http.SetCookie(w, &http.Cookie{Name: "QBT_SID_8081", Value: "session", Path: "/"})
			w.Write([]byte("Ok."))
			return
		}
		cookie, err := r.Cookie("QBT_SID_8081")
		if err != nil || cookie.Value != "session" {
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/api/v2/app/version":
			w.Write([]byte("v5.1.0"))
		case "/api/v2/torrents/info":
			lookups++
			if r.URL.Query().Get("hashes") != hash {
				t.Error("must query exact torrent hash")
			}
			if present {
				reply(w, 200, []map[string]string{{"hash": hash}})
			} else {
				reply(w, 200, []any{})
			}
		case "/api/v2/torrents/add":
			uploads++
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			file, header, err := r.FormFile("torrents")
			if err != nil {
				t.Error(err)
				return
			}
			defer file.Close()
			data, _ := io.ReadAll(file)
			if !bytes.Equal(data, fixtureTorrent) || header.Filename != hash+".torrent" {
				t.Error("binary torrent not uploaded")
			}
			if r.FormValue("savepath") != "/downloads" || r.FormValue("autoTMM") != "false" || r.FormValue("category") != "series" || r.FormValue("stopped") != "true" || r.FormValue("paused") != "true" {
				t.Error("download options were not passed")
			}
			present = true
			w.Write([]byte("Ok."))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	q := newQBittorrent(Config{QbitURL: server.URL, QbitUsername: "user", QbitPassword: "private&password", QbitSavePath: "/downloads", QbitCategory: "series", QbitPaused: true})
	version, err := q.check(context.Background())
	if err != nil || version != "v5.1.0" {
		t.Fatal(version, err)
	}
	result, err := q.add(context.Background(), fixtureTorrent)
	if err != nil || result.Hash != hash || result.AlreadyPresent {
		t.Fatal(result, err)
	}
	duplicate, err := q.add(context.Background(), fixtureTorrent)
	if err != nil || !duplicate.AlreadyPresent {
		t.Fatal(duplicate, err)
	}
	if loginCalls != 1 || uploads != 1 || lookups != 3 {
		t.Fatal(loginCalls, uploads, lookups)
	}
}
func TestQbitDoesNotTrustSuccessfulHTTPWithoutConfirmation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/torrents/info" {
			w.Write([]byte("[]"))
			return
		}
		w.Write([]byte("Ok."))
	}))
	defer server.Close()
	q := newQBittorrent(Config{QbitURL: server.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := q.add(ctx, fixtureTorrent); err == nil {
		t.Fatal("HTTP success without matching hash was accepted")
	}
}
func TestQbitWrongPasswordIsRedactedAndRateLimited(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.Write([]byte("Fails.")) }))
	defer server.Close()
	q := newQBittorrent(Config{QbitURL: server.URL, QbitUsername: "private_user", QbitPassword: "private_password"})
	for i := 0; i < 2; i++ {
		_, err := q.check(context.Background())
		if !errors.Is(err, errQbitAuth) || strings.Contains(err.Error(), "private_password") {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("wrong credentials were repeatedly sent")
	}
}

func TestQbitModernLoginAndUploadNoContent(t *testing.T) {
	hash, _ := torrentInfoHash(fixtureTorrent)
	logins, uploads := 0, 0
	present := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			logins++
			r.ParseForm()
			if r.Form.Get("username") != "user" || r.Form.Get("password") != "private&password" {
				t.Error("credentials not sent correctly")
			}
			http.SetCookie(w, &http.Cookie{Name: "QBT_SID_8081", Value: "modern-session", Path: "/"})
			w.WriteHeader(http.StatusNoContent)
			return
		}
		cookie, err := r.Cookie("QBT_SID_8081")
		if err != nil || cookie.Value != "modern-session" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v2/app/version":
			w.Write([]byte("v5.3.0"))
		case "/api/v2/torrents/info":
			if present {
				reply(w, 200, []map[string]string{{"hash": hash}})
			} else {
				w.Write([]byte("[]"))
			}
		case "/api/v2/torrents/add":
			uploads++
			present = true
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	q := newQBittorrent(Config{QbitURL: server.URL, QbitUsername: "user", QbitPassword: "private&password"})
	if version, err := q.check(context.Background()); err != nil || version != "v5.3.0" {
		t.Fatal("204 login rejected", version, err)
	}
	if result, err := q.add(context.Background(), fixtureTorrent); err != nil || result.Hash != hash {
		t.Fatal("modern upload failed", result, err)
	}
	if result, err := q.add(context.Background(), fixtureTorrent); err != nil || !result.AlreadyPresent {
		t.Fatal("duplicate not detected", result, err)
	}
	if logins != 1 || uploads != 1 {
		t.Fatal("session not reused or duplicate uploaded", logins, uploads)
	}
}

func TestQbitNoContentLoginDoesNotProveAPIAuthentication(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	q := newQBittorrent(Config{QbitURL: server.URL, QbitUsername: "user", QbitPassword: "password"})
	if _, err := q.check(context.Background()); err == nil {
		t.Fatal("login status accepted without usable API session")
	}
}

func TestQbitModernBadCredentialsRateLimited(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(http.StatusUnauthorized) }))
	defer server.Close()
	q := newQBittorrent(Config{QbitURL: server.URL, QbitUsername: "user", QbitPassword: "private-password"})
	for i := 0; i < 2; i++ {
		if _, err := q.check(context.Background()); !errors.Is(err, errQbitAuth) {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("modern bad credentials were retried repeatedly")
	}
}
func TestQbitRenewsExpiredSession(t *testing.T) {
	logins := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			logins++
			w.Write([]byte("Ok."))
			return
		}
		if logins == 1 {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte("v5.1.0"))
	}))
	defer server.Close()
	q := newQBittorrent(Config{QbitURL: server.URL, QbitUsername: "user", QbitPassword: "password"})
	if _, err := q.check(context.Background()); err != nil || logins != 2 {
		t.Fatal(err, logins)
	}
}
func TestClientQueuePersistsRetriesAndAvoidsRepeatedUpload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client.sqlite")
	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	s.addTopic(123, "https://rutracker.org/forum/viewtopic.php?t=123")
	list, _ := s.topics()
	if err = s.saveSuccess(list[0], "Test", "v1", "file.torrent", "Initial", false, true); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dataDir := t.TempDir()
	os.MkdirAll(filepath.Join(dataDir, "torrents"), 0700)
	os.WriteFile(filepath.Join(dataDir, "torrents", "file.torrent"), fixtureTorrent, 0600)
	fail := true
	uploads := 0
	present := false
	hash, _ := torrentInfoHash(fixtureTorrent)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(503)
			return
		}
		if r.URL.Path == "/api/v2/torrents/info" {
			if present {
				reply(w, 200, []map[string]string{{"hash": hash}})
			} else {
				w.Write([]byte("[]"))
			}
			return
		}
		uploads++
		present = true
		w.Write([]byte("Ok."))
	}))
	defer server.Close()
	a := testApp(t)
	a.store = s
	a.config.DataDir = dataDir
	a.qbit = newQBittorrent(Config{QbitURL: server.URL})
	a.deliverClient(context.Background())
	status, err := s.clientQueueStatus()
	if err != nil || status.Pending != 1 || status.Retrying != 1 || status.Error == "" {
		t.Fatal(status, err)
	}
	fail = false
	a.deliverClient(context.Background())
	if uploads != 0 {
		t.Fatal("backoff was ignored")
	}
	s.Exec(`UPDATE client_jobs SET next_attempt=''`)
	a.deliverClient(context.Background())
	status, _ = s.clientQueueStatus()
	list, _ = s.topics()
	if status.Pending != 0 || list[0].ClientState != "sent" || list[0].ClientHash != hash || uploads != 1 {
		t.Fatal(status, list, uploads)
	}
	if err = s.saveSuccess(list[0], "Test", "v1", "file.torrent", "Unchanged", false, true); err != nil {
		t.Fatal(err)
	}
	a.deliverClient(context.Background())
	if uploads != 1 {
		t.Fatal("unchanged topic was uploaded twice")
	}
	found, err := s.deleteTopic(123)
	if !found || err != nil {
		t.Fatal(found, err)
	}
	var count int
	s.QueryRow(`SELECT count(*) FROM client_jobs`).Scan(&count)
	if count != 0 {
		t.Fatal("deleted topic retained a client job")
	}
}
func TestClientQueueCommitsAtomicallyWithTopic(t *testing.T) {
	s := testStore(t)
	s.addTopic(1, "https://rutracker.org/forum/viewtopic.php?t=1")
	list, _ := s.topics()
	s.Exec(`CREATE TRIGGER reject_client BEFORE INSERT ON client_jobs BEGIN SELECT RAISE(ABORT,'test'); END`)
	if err := s.saveSuccess(list[0], "Test", "v1", "file.torrent", "Saved", false, true); err == nil {
		t.Fatal("expected queue failure")
	}
	list, _ = s.topics()
	if list[0].Fingerprint != "" || list[0].File != "" {
		t.Fatal("topic updated without durable client job")
	}
}
func TestOldClientResultDoesNotOverwriteNewVersion(t *testing.T) {
	s := testStore(t)
	s.addTopic(1, "https://rutracker.org/forum/viewtopic.php?t=1")
	list, _ := s.topics()
	s.saveSuccess(list[0], "Test", "v1", "old.torrent", "Old", false, true)
	list, _ = s.topics()
	s.saveSuccess(list[0], "Test", "v2", "new.torrent", "New", false, true)
	if err := s.clientResult(ClientJob{TopicID: 1, File: "old.torrent"}, QbitResult{Hash: "oldhash"}, "", ""); err != nil {
		t.Fatal(err)
	}
	var file, status string
	s.QueryRow(`SELECT file,status FROM client_jobs WHERE topic_id=1`).Scan(&file, &status)
	if file != "new.torrent" || status != "pending" {
		t.Fatal("old acknowledgement overwrote new job", file, status)
	}
}

func TestClientAPIQueuesSavedTopic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("v5.1.0")) }))
	defer server.Close()
	a := testApp(t)
	a.qbit = newQBittorrent(Config{QbitURL: server.URL})
	a.store.addTopic(1, "https://rutracker.org/forum/viewtopic.php?t=1")
	list, _ := a.store.topics()
	a.store.success(list[0], "Test", "v1", "file.torrent", "Saved", false)
	h := a.handler()
	request := httptest.NewRequest(http.MethodPost, "/api/topics/1/client", nil)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	queue, _ := a.store.clientQueueStatus()
	if queue.Pending != 1 {
		t.Fatal(queue)
	}
	response = httptest.NewRecorder()
	h.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/qbittorrent/test", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "v5.1.0") {
		t.Fatal(response.Code, response.Body.String())
	}
}
