package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"zashhub/internal/auth"
	"zashhub/internal/devices"
)

type authenticator interface {
	Register(*http.ServeMux)
	Session(*http.Request) (auth.Session, bool)
	CheckCSRF(*http.Request, auth.Session) bool
}

type app struct {
	host, origin, mode string
	auth               authenticator
	store              *devices.Store
	panel              fs.FS
	key                []byte
	transport          http.RoundTripper
	mu                 sync.Mutex
	active             map[string]lifetime
}

type lifetime struct {
	ctx  context.Context
	stop context.CancelFunc
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"error": message})
}

func (a *app) handler() http.Handler {
	a.active = make(map[string]lifetime)
	mux := http.NewServeMux()
	a.auth.Register(mux)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { serveFile(w, r, files, "web/index.html") })
	for _, p := range []string{"style.css", "app.js", "mark.svg"} {
		mux.HandleFunc("GET /"+p, func(w http.ResponseWriter, r *http.Request) { serveFile(w, r, files, "web/"+p) })
	}
	mux.HandleFunc("GET /api/me", a.protected(func(w http.ResponseWriter, r *http.Request, s auth.Session) {
		reply(w, 200, map[string]string{"mode": a.mode, "name": s.Name, "csrfToken": s.CSRF})
	}))
	for _, p := range []string{"GET /api/devices", "POST /api/devices", "PUT /api/devices/{id}", "DELETE /api/devices/{id}"} {
		mux.HandleFunc(p, a.protected(a.inventory))
	}
	mux.HandleFunc("POST /api/devices/{id}/test", a.protected(a.check))
	mux.HandleFunc("GET /panel/{id}/{rev}/{file...}", a.protected(a.showPanel))
	mux.HandleFunc("/r/{id}/{rev}/{path...}", a.protected(a.relay))
	var routes http.Handler = mux
	if direct, ok := a.auth.(*directAccess); ok {
		routes = direct.gate(routes)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'self'")
		if r.URL.Path == "/healthz" && r.Method == "GET" {
			reply(w, 200, map[string]bool{"ok": true})
			return
		}
		if !strings.EqualFold(r.Host, a.host) {
			fail(w, 421, "访问域名与 PUBLIC_URL 不一致")
			return
		}
		routes.ServeHTTP(w, r)
	})
}

type handler func(http.ResponseWriter, *http.Request, auth.Session)

func (a *app) protected(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.auth.Session(r)
		if !ok {
			fail(w, 401, "登录已过期，请重新登录")
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && origin != a.origin {
			fail(w, 403, "请求来源不匹配")
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if strings.HasPrefix(r.URL.Path, "/r/") {
				if origin != a.origin {
					fail(w, 403, "缺少可信来源")
					return
				}
			} else if !a.auth.CheckCSRF(r, s) {
				fail(w, 403, "验证失败，请刷新页面后重试")
				return
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			fail(w, 403, "请从控制台打开")
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(s.Context, cancel)
		defer func() { stop(); cancel() }()
		next(w, r.WithContext(ctx), s)
	}
}

type view struct {
	devices.Device
	Revision string `json:"rev"`
}

// Bind routes to the exact saved target, never a mutable global selection.
func (a *app) describe(d devices.Device) view {
	mac := hmac.New(sha256.New, a.key)
	_, _ = io.WriteString(mac, "zashhub/route/v1\x00")
	_ = json.NewEncoder(mac).Encode([]string{d.ID, d.URL, d.Secret, d.Name, d.Kind, d.Group})
	return view{d, hex.EncodeToString(mac.Sum(nil)[:12])}
}

func (a *app) inventory(w http.ResponseWriter, r *http.Request, _ auth.Session) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		items := a.store.List()
		out := make([]view, 0, len(items))
		for _, d := range items {
			out = append(out, a.describe(d))
		}
		reply(w, 200, out)
		return
	}
	var in devices.Input
	id := r.PathValue("id")
	if r.Method != "DELETE" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF {
			fail(w, 400, "设备资料格式有误")
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if id != "" {
		d, ok := a.store.Get(id)
		if !ok {
			fail(w, 404, "设备已移除")
			return
		}
		if r.Header.Get("If-Match") != "\""+a.describe(d).Revision+"\"" {
			fail(w, 409, "设备信息已变更，请刷新后重试")
			return
		}
	}
	var err error
	var saved devices.Device
	if r.Method == "DELETE" {
		err = a.store.Delete(id)
	} else {
		saved, err = a.store.Save(id, in)
	}
	if err != nil {
		status := 400
		if errors.Is(err, devices.ErrNotFound) {
			status = 404
		}
		fail(w, status, err.Error())
		return
	}
	if live, ok := a.active[id]; ok {
		live.stop()
		delete(a.active, id)
	}
	if r.Method == "DELETE" {
		reply(w, 200, map[string]bool{"ok": true})
		return
	}
	reply(w, 200, a.describe(saved))
}

// Edits and removal revoke existing HTTP and WebSocket streams.
func (a *app) target(w http.ResponseWriter, r *http.Request) (devices.Device, context.Context, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, ok := a.store.Get(r.PathValue("id"))
	if !ok {
		fail(w, 404, "设备已移除")
		return d, nil, false
	}
	expected := a.describe(d).Revision
	actual := r.PathValue("rev")
	if r.Pattern == "POST /api/devices/{id}/test" {
		expected = "\"" + expected + "\""
		actual = r.Header.Get("If-Match")
	}
	if actual != expected {
		fail(w, 409, "设备配置已变更，请刷新控制台")
		return d, nil, false
	}
	live, ok := a.active[d.ID]
	if !ok {
		live.ctx, live.stop = context.WithCancel(context.Background())
		a.active[d.ID] = live
	}
	return d, live.ctx, true
}

func serveFile(w http.ResponseWriter, r *http.Request, root fs.FS, name string) {
	b, err := fs.ReadFile(root, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Explicit MIME types are needed in scratch images and on Windows.
	ext := path.Ext(name)
	content := map[string]string{".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".html": "text/html; charset=utf-8", ".svg": "image/svg+xml", ".webp": "image/webp", ".png": "image/png", ".ico": "image/x-icon", ".json": "application/json", ".md": "text/plain; charset=utf-8", ".txt": "text/plain; charset=utf-8", ".jpg": "image/jpeg", ".woff2": "font/woff2", ".ttf": "font/ttf"}[ext]
	if content == "" {
		content = mime.TypeByExtension(ext)
	}
	if content != "" {
		w.Header().Set("Content-Type", content)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
}

func (a *app) showPanel(w http.ResponseWriter, r *http.Request, s auth.Session) {
	_, _, ok := a.target(w, r)
	if !ok {
		return
	}
	h := w.Header()
	h.Set("X-Frame-Options", "SAMEORIGIN")
	ws := "wss://"
	if strings.HasPrefix(a.origin, "http://") {
		ws = "ws://"
	}
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; connect-src 'self' "+ws+a.host+"; worker-src 'self' blob:; frame-ancestors 'self'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'")
	name := r.PathValue("file")
	switch name {
	case "":
		serveFile(w, r, files, "web/panel.html")
	case "bridge.js":
		serveFile(w, r, files, "web/bridge.js")
	case "LICENSE.txt":
		serveFile(w, r, files, "panel/LICENSE.txt")
	case "favicon.svg", "favicon-dark.svg", "favicon.ico", "THIRD_PARTY_NOTICES.md":
		serveFile(w, r, a.panel, name)
	default:
		if !fs.ValidPath(name) || !strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		h.Set("Cache-Control", "private, max-age=604800, immutable")
		serveFile(w, r, a.panel, name)
	}
}
