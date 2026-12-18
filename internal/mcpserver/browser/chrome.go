package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type options struct {
	headless, diagnostics, eval, uploads bool
	endpoint, profile, path              string
	width, height, maxWidth              int
}

type chrome struct {
	*cdp
	cmd    *exec.Cmd
	temp   string
	exited chan struct{}
}

type browser struct {
	options
	*chrome
	mu      sync.Mutex
	active  string
	pages   map[string]*page
	nextRef atomic.Uint64
}

type page struct {
	owner          *browser
	id, session    string
	refs           map[string]reference
	generation     atomic.Uint64
	document       atomic.Uint64
	logs           diagnostics
	scale          float64
	clip           params
	shotGeneration uint64
	detached       atomic.Bool
	unsubscribe    func()
}

type target struct {
	TargetID, Type, Title, URL string
}

func (t target) footer() string {
	if t.TargetID == "" {
		return "[tab -] No tabs — about:blank"
	}

	return fmt.Sprintf("[tab %s] %s — %s", t.TargetID, strings.Join(strings.Fields(t.Title), " "), t.URL)
}

func (b *browser) targets(ctx context.Context) ([]target, error) {
	var out struct{ TargetInfos []target }
	if err := b.call(ctx, "", "Target.getTargets", nil, &out); err != nil {
		return nil, err
	}

	var pages []target
	active := false

	for _, t := range out.TargetInfos {
		if t.Type == "page" {
			pages = append(pages, t)
			active = active || t.TargetID == b.active
		}
	}

	if !active {
		b.active = ""
		if len(pages) > 0 {
			b.active = pages[0].TargetID
		}
	}

	return pages, nil
}

func (b *browser) state(ctx context.Context, id string) (target, error) {
	pages, err := b.targets(ctx)
	if err != nil {
		return target{}, err
	}

	if id == "" {
		id = b.active
	}

	for _, t := range pages {
		if t.TargetID == id {
			return t, nil
		}
	}

	return target{}, fmt.Errorf("no page tab %q; use tab new or list_tabs", id)
}

func (b *browser) tabs(ctx context.Context, a tabInput) (string, error) {
	switch a.Action {
	case "new":
		if a.URL == "" {
			a.URL = "about:blank"
		}

		addr, err := validateURL(a.URL)
		if err != nil {
			return "", err
		}

		var created struct{ TargetID string }
		if err := b.call(ctx, "", "Target.createTarget", params{"url": addr}, &created); err != nil {
			return "", err
		}
		b.active = created.TargetID
	case "switch", "close":
		if a.Action == "switch" && a.TabID == "" {
			return "", errors.New("switch requires tab_id")
		}

		t, err := b.state(ctx, a.TabID)
		if err != nil {
			return "", err
		}

		method := "Target.activateTarget"
		if a.Action == "close" {
			method = "Target.closeTarget"
		}

		if err := b.call(ctx, "", method, params{"targetId": t.TargetID}, nil); err != nil {
			return "", err
		}

		if a.Action == "switch" {
			b.active = t.TargetID
		} else {
			b.forget(t.TargetID)
		}
	}

	pages, err := b.targets(ctx)
	if err != nil {
		return "", err
	}

	var current target

	rows := make([]params, 0, len(pages))
	for _, t := range pages {
		if t.TargetID == b.active {
			current = t
		}
		rows = append(rows, params{
			"tab_id": t.TargetID,
			"title":  t.Title,
			"url":    t.URL,
			"active": t.TargetID == b.active,
		})
	}

	data, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}

	if a.Action != "" {
		return string(data) + "\n" + current.footer(), nil
	}

	return string(data), nil
}

func (b *browser) forget(id string) {
	if p := b.pages[id]; p != nil {
		p.unsubscribe()
		delete(b.pages, id)
	}
}

func (p *page) call(ctx context.Context, method string, args params, out any) error {
	return p.owner.call(ctx, p.session, method, args, out)
}

func (p *page) event(m message) {
	if m.Method == "Target.targetDestroyed" || m.Method == "Target.detachedFromTarget" {
		var e struct{ TargetID, SessionID string }
		if json.Unmarshal(m.Params, &e) == nil && (e.TargetID == p.id || e.SessionID == p.session) {
			p.detached.Store(true)
		}
	}

	if m.SessionID != p.session {
		return
	}

	switch m.Method {
	case "Page.frameNavigated", "Page.navigatedWithinDocument":
		p.generation.Add(1)
		p.document.Add(1)
	default:
		if p.owner.diagnostics {
			p.logs.record(m)
		}
	}
}

func (b *browser) attach(ctx context.Context, t target) (*page, error) {
	if p := b.pages[t.TargetID]; p != nil && !p.detached.Load() {
		return p, nil
	}
	b.forget(t.TargetID)

	var result struct{ SessionID string }

	args := params{"targetId": t.TargetID, "flatten": true}
	if err := b.call(ctx, "", "Target.attachToTarget", args, &result); err != nil {
		return nil, err
	}

	p := &page{
		owner:   b,
		id:      t.TargetID,
		session: result.SessionID,
	}

	p.unsubscribe = b.subscribe(p.event)
	if err := p.enable(ctx); err != nil {
		p.unsubscribe()

		return nil, err
	}
	b.pages[p.id] = p

	return p, nil
}

func (p *page) enable(ctx context.Context) error {
	methods := []string{"Page.enable", "Network.enable"}
	if p.owner.diagnostics {
		methods = append(methods, "Runtime.enable")
	}

	for _, method := range methods {
		if err := p.call(ctx, method, nil, nil); err != nil {
			return err
		}
	}

	if err := p.call(ctx, "Page.setLifecycleEventsEnabled", params{"enabled": true}, nil); err != nil {
		return err
	}

	if p.owner.endpoint != "" {
		return nil
	}

	return p.call(ctx, "Emulation.setDeviceMetricsOverride", params{
		"width":             p.owner.width,
		"height":            p.owner.height,
		"deviceScaleFactor": 1,
		"mobile":            false,
	}, nil)
}

func validateURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "about:blank" {
		return raw, nil
	}

	u, err := url.Parse(raw)
	host, _, hasColon := strings.Cut(raw, ":")

	withPort := hasColon && (strings.Contains(host, ".") || strings.EqualFold(host, "localhost"))
	if withPort ||
		strings.HasPrefix(raw, "[") ||
		(err == nil && u.Scheme == "") {
		u, err = url.Parse("https://" + strings.TrimPrefix(raw, "//"))
	}

	if err != nil ||
		u.Hostname() == "" ||
		(u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("URL must use http://, https:// or about:blank")
	}

	return u.String(), nil
}

func (p *page) navigation(ctx context.Context, a navigateInput) (string, params, error) {
	switch a.Action {
	case "reload":
		return "Page.reload", nil, nil
	case "back", "forward":
		var history struct {
			CurrentIndex int
			Entries      []struct {
				ID  int
				URL string
			}
		}
		if err := p.call(ctx, "Page.getNavigationHistory", nil, &history); err != nil {
			return "", nil, err
		}

		idx := history.CurrentIndex - 1
		if a.Action == "forward" {
			idx += 2
		}

		if idx < 0 || idx >= len(history.Entries) {
			return "", nil, errors.New("no history entry in that direction")
		}

		if _, err := validateURL(history.Entries[idx].URL); err != nil {
			return "", nil, err
		}

		return "Page.navigateToHistoryEntry", params{"entryId": history.Entries[idx].ID}, nil
	default:
		addr, err := validateURL(a.URL)

		return "Page.navigate", params{"url": addr}, err
	}
}

func (p *page) navigate(ctx context.Context, a navigateInput) (string, error) {
	method, args, err := p.navigation(ctx, a)
	if err != nil {
		return "", err
	}

	want := "load"

	switch a.WaitUntil {
	case "domcontentloaded":
		want = "DOMContentLoaded"
	case "networkidle":
		want = "networkIdle"
	}

	var status atomic.Int32
	ready := make(chan string, 8)

	stop := p.owner.subscribe(func(m message) {
		if m.SessionID != p.session {
			return
		}
		var e struct {
			Name, LoaderID, Type string
			Response             struct{ Status int32 }
		}

		switch m.Method {
		case "Network.responseReceived":
			if json.Unmarshal(m.Params, &e) == nil && e.Type == "Document" {
				status.Store(e.Response.Status)
			}
		case "Page.lifecycleEvent":
			if json.Unmarshal(m.Params, &e) != nil || e.Name != want {
				return
			}
		case "Page.loadEventFired":
			if want != "load" {
				return
			}
		case "Page.domContentEventFired":
			if want != "DOMContentLoaded" {
				return
			}
		case "Page.navigatedWithinDocument":
		default:
			return
		}

		select {
		case ready <- e.LoaderID:
		default:
		}
	})
	defer stop()

	var out struct {
		LoaderID, ErrorText string
		IsDownload          bool
	}
	if err := p.call(ctx, method, args, &out); err != nil {
		return "", err
	}

	if out.ErrorText != "" {
		return "", errors.New(out.ErrorText)
	}
	p.generation.Add(1)
	p.document.Add(1)

	if out.IsDownload {
		return "download started", nil
	}

	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("waiting for %s: %w", want, ctx.Err())
		case <-p.owner.done:
			return "", p.owner.err
		case loader := <-ready:
			if loader == "" || out.LoaderID == "" || loader == out.LoaderID {
				if code := status.Load(); code != 0 {
					return fmt.Sprintf("status %d", code), nil
				}

				return "status: " + want, nil
			}
		}
	}
}

func discover() (string, error) {
	names := []string{
		"google-chrome",
		"google-chrome-stable",
		"chromium",
		"chromium-browser",
		"microsoft-edge",
		"brave-browser",
	}
	var paths []string

	switch runtime.GOOS {
	case "darwin":
		apps := []string{"Google Chrome", "Chromium", "Brave Browser", "Microsoft Edge"}
		for _, app := range apps {
			paths = append(paths, filepath.Join("/Applications", app+".app", "Contents", "MacOS", app))
		}
	case "windows":
		names = []string{"chrome.exe", "msedge.exe", "chromium.exe"}
		binaries := []string{`Google\Chrome\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`,
			`Chromium\Application\chrome.exe`, `Chromium\Application\chromium.exe`}

		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if base := os.Getenv(key); base != "" {
				for _, bin := range binaries {
					paths = append(paths, filepath.Join(base, bin))
				}
			}
		}
	}

	for _, name := range append(paths, names...) {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}

	return "", errors.New("no Chromium-family browser found; set --chrome-path or --cdp-url")
}

func endpointURL(ctx context.Context, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errors.New("invalid --cdp-url")
	}

	switch u.Scheme {
	case "ws", "wss":
		return raw, nil
	case "http", "https":
		if !strings.HasSuffix(u.Path, "/json/version") {
			u = u.JoinPath("json/version")
		}
	default:
		return "", errors.New("--cdp-url requires http(s) or ws(s)")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CDP version: %s", resp.Status)
	}

	var version struct{ WebSocketDebuggerURL string }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&version); err != nil {
		return "", err
	}

	if version.WebSocketDebuggerURL == "" {
		return "", errors.New("missing webSocketDebuggerUrl in CDP version")
	}

	return version.WebSocketDebuggerURL, nil
}

func connect(ctx context.Context, o options) (*chrome, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	c := new(chrome)
	var endpoint string
	var err error

	if o.endpoint != "" {
		endpoint, err = endpointURL(ctx, o.endpoint)
	} else {
		endpoint, err = c.launch(ctx, o)
	}

	if err == nil {
		c.cdp, err = dial(ctx, endpoint)
	}

	if err != nil {
		return nil, errors.Join(err, c.Close())
	}

	return c, nil
}

func (c *chrome) launch(ctx context.Context, o options) (string, error) {
	var err error
	if o.path == "" {
		o.path, err = discover()
		if err != nil {
			return "", err
		}
	}

	if o.profile == "" {
		c.temp, err = os.MkdirTemp("", "tasksmith-browser-*")
		if err != nil {
			return "", err
		}
		o.profile = c.temp
	}

	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + o.profile,
		fmt.Sprintf("--window-size=%d,%d", o.width, o.height),
		"--no-first-run", "--no-default-browser-check",
	}
	if o.headless {
		args = append(args, "--headless=new")
	}

	cmd := exec.Command(o.path, append(args, "about:blank")...)

	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start Chrome: %w", err)
	}

	c.cmd = cmd
	c.exited = make(chan struct{})
	ready := make(chan string, 1)

	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			if _, addr, ok := strings.Cut(scanner.Text(), "DevTools listening on "); ok {
				ready <- strings.TrimSpace(addr)

				break
			}
		}
		_, _ = io.Copy(io.Discard, stderr)
	}()

	go func() {
		_ = cmd.Wait()
		close(c.exited)
	}()

	select {
	case addr := <-ready:
		return addr, nil
	case <-c.exited:
		return "", fmt.Errorf("browser exited before CDP became available: %s", cmd.ProcessState)
	case <-ctx.Done():
		return "", fmt.Errorf("waiting for Chrome: %w", ctx.Err())
	}
}

func (c *chrome) Close() error {
	var err error

	if c.cdp != nil {
		if c.cmd != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = c.call(ctx, "", "Browser.close", nil, nil)
			cancel()
		}
		err = c.cdp.Close()
	}

	if c.cmd != nil {
		select {
		case <-c.exited:
		case <-time.After(2 * time.Second):
			if killErr := c.cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
				return errors.Join(err, killErr)
			}
			<-c.exited
		}
	}

	if c.temp != "" {
		err = errors.Join(err, os.RemoveAll(c.temp))
	}

	return err
}
