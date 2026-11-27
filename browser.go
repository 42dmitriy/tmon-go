package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Browser struct {
	active              atomic.Bool
	mu                  sync.Mutex
	config              Config
	parent              context.Context
	ctx                 context.Context
	stop, stopAllocator context.CancelFunc
	cookie, ua          string
}

var errBrowserChallenge = errors.New("Cloudflare требует подтверждения в браузере: автоматическая проверка не пройдена")

func browserPath(c Config) string {
	if c.BrowserPath != "" {
		if path, err := exec.LookPath(c.BrowserPath); err == nil {
			return path
		}
		return ""
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "msedge"} {
		if p, e := exec.LookPath(name); e == nil {
			return p
		}
	}
	return ""
}
func (b *Browser) session() (string, string) { b.mu.Lock(); defer b.mu.Unlock(); return b.cookie, b.ua }
func (b *Browser) ensure() error {
	if !b.config.EmbeddedBrowser {
		return fmt.Errorf("встроенный браузер отключён; используйте внешний Byparr")
	}
	if b.ctx != nil {
		return nil
	}
	path := browserPath(b.config)
	if path == "" {
		return fmt.Errorf("Chromium не найден: задайте TMON_BROWSER")
	}
	profile, err := filepath.Abs(filepath.Join(b.config.DataDir, "browser"))
	if err != nil {
		return err
	}
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts, chromedp.ExecPath(path), chromedp.UserDataDir(profile), chromedp.Flag("disable-dev-shm-usage", true))
	if b.config.Proxy != "" {
		opts = append(opts, chromedp.ProxyServer(b.config.Proxy))
	}
	alloc, cancel := chromedp.NewExecAllocator(b.parent, opts...)
	b.stopAllocator = cancel
	b.ctx, b.stop = chromedp.NewContext(alloc)
	// Allocate against the service context. A per-request timeout must not own
	// the browser process, otherwise cancelling the first request kills it.
	if err := chromedp.Run(b.ctx); err != nil {
		b.reset()
		return fmt.Errorf("не удалось запустить Chromium; проверьте путь и доступность browser sandbox")
	}
	b.active.Store(true)
	return nil
}
func (b *Browser) close() { b.mu.Lock(); defer b.mu.Unlock(); b.reset() }
func (b *Browser) reset() {
	b.active.Store(false)
	if b.ctx != nil && b.ctx.Err() == nil && chromedp.FromContext(b.ctx).Browser != nil {
		shutdown, cancel := context.WithTimeout(b.ctx, 5*time.Second)
		_ = chromedp.Cancel(shutdown)
		cancel()
	}
	if b.stop != nil {
		b.stop()
	}
	if b.stopAllocator != nil {
		b.stopAllocator()
	}
	b.ctx = nil
	b.cookie = ""
	b.ua = ""
}
func (b *Browser) run(ctx context.Context, actions ...chromedp.Action) error {
	run, cancel := context.WithTimeout(b.ctx, 120*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	err := chromedp.Run(run, actions...)
	if err != nil {
		b.reset()
		if errors.Is(err, errBrowserChallenge) {
			return errBrowserChallenge
		}
		return fmt.Errorf("браузер не завершил запрос; проверьте Chromium, сеть и защитную проверку")
	}
	return nil
}
func waitPage(ctx context.Context) error {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	challengeSeen := false
	for {
		var page string
		if err := chromedp.OuterHTML("html", &page).Do(ctx); err != nil {
			if challengeSeen {
				return errBrowserChallenge
			}
			return err
		}
		if !protectedPage(page) {
			return nil
		}
		challengeSeen = true
		select {
		case <-ctx.Done():
			return errBrowserChallenge
		case <-ticker.C:
		}
	}
}
func (b *Browser) capture(ctx context.Context) error {
	cookies, err := network.GetCookies().WithURLs([]string{"https://rutracker.org/forum/"}).Do(ctx)
	if err != nil {
		return err
	}
	pairs := []string{}
	for _, c := range cookies {
		pairs = append(pairs, c.Name+"="+c.Value)
	}
	b.cookie = strings.Join(pairs, "; ")
	return chromedp.Evaluate(`navigator.userAgent`, &b.ua).Do(ctx)
}
func (b *Browser) page(ctx context.Context, link string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ensure(); err != nil {
		return nil, err
	}
	var page string
	if err := b.run(ctx, chromedp.Navigate(link), chromedp.ActionFunc(waitPage), chromedp.OuterHTML("html", &page), chromedp.ActionFunc(b.capture)); err != nil {
		return nil, err
	}
	_, _, parseErr := parseTopic([]byte(page))
	if parseErr != nil || !strings.Contains(b.cookie, "bb_session=") {
		if b.config.TrackerLogin == "" {
			return nil, fmt.Errorf("задайте RUTRACKER_LOGIN и RUTRACKER_PASSWORD для авторизации")
		}
		if err := b.run(ctx, chromedp.Navigate("https://rutracker.org/forum/login.php"), chromedp.ActionFunc(waitPage), chromedp.WaitVisible(`input[name="login_username"]`, chromedp.ByQuery), chromedp.SetValue(`input[name="login_username"]`, b.config.TrackerLogin, chromedp.ByQuery), chromedp.SetValue(`input[name="login_password"]`, b.config.TrackerPassword, chromedp.ByQuery), chromedp.Click(`input[name="login"]`, chromedp.ByQuery), chromedp.Sleep(2*time.Second), chromedp.ActionFunc(waitPage), chromedp.Navigate(link), chromedp.ActionFunc(waitPage), chromedp.OuterHTML("html", &page)); err != nil {
			return nil, err
		}
	}
	if err := b.run(ctx, chromedp.ActionFunc(b.capture)); err != nil {
		return nil, err
	}
	if _, _, err := parseTopic([]byte(page)); err != nil {
		return nil, err
	}
	return []byte(page), nil
}
func (b *Browser) torrent(ctx context.Context, id int64) ([]byte, error) {
	if _, err := b.page(ctx, fmt.Sprintf("https://rutracker.org/forum/viewtopic.php?t=%d", id)); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ensure(); err != nil {
		return nil, err
	}
	var result struct {
		Status int    `json:"status"`
		Data   string `json:"data"`
	}
	script := fmt.Sprintf(`(async()=>{document.cookie='bb_dl=%d; path=/forum/';const r=await fetch('/forum/dl.php?t=%d',{method:'POST',credentials:'same-origin'});const a=new Uint8Array(await r.arrayBuffer());if(a.length>16777216)throw new Error('Torrent too large');let s='';for(let i=0;i<a.length;i+=8192)s+=String.fromCharCode(...a.subarray(i,i+8192));return {status:r.status,data:btoa(s)}})()`, id, id)
	if err := b.run(ctx, chromedp.Evaluate(script, &result, func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) })); err != nil {
		return nil, err
	}
	if result.Status != 200 {
		return nil, fmt.Errorf("скачивание торрента: HTTP %d", result.Status)
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil {
		return nil, err
	}
	return data, nil
}
