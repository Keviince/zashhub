package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zashhub/internal/auth"
	"zashhub/internal/devices"
)

const testOrigin = "https://hub.test"

type testAuth struct{ ctx context.Context }

func (testAuth) Register(*http.ServeMux) {}
func (a testAuth) Session(r *http.Request) (auth.Session, bool) {
	c, err := r.Cookie("session")
	return auth.Session{Name: "Tester", CSRF: "csrf-value", Context: a.ctx}, err == nil && c.Value == "signed-in" && a.ctx.Err() == nil
}
func (testAuth) CheckCSRF(r *http.Request, s auth.Session) bool {
	return r.Header.Get("Origin") == testOrigin && r.Header.Get("X-CSRF-Token") == s.CSRF
}

type hubFixture struct {
	handler http.Handler
	logout  context.CancelFunc
}

// Exercise the real store and HTTP transport, directing all controller dials
// to a loopback test server. Host headers still identify distinct devices.
func newHub(t *testing.T, upstream http.HandlerFunc) hubFixture {
	t.Helper()
	if upstream == nil {
		upstream = func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected controller call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}
	backend := httptest.NewServer(upstream)
	t.Cleanup(backend.Close)
	tr := deviceTransport()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", backend.Listener.Addr().String())
	}
	t.Cleanup(tr.CloseIdleConnections)
	key := bytes.Repeat([]byte{1}, 32)
	store, err := devices.Open(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	a := &app{host: "hub.test", origin: testOrigin, auth: testAuth{ctx}, store: store, key: key, transport: tr}
	return hubFixture{a.handler(), cancel}
}

func testRequest(method, path, body, rev string) *http.Request {
	req := httptest.NewRequest(method, testOrigin+path, strings.NewReader(body))
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("X-CSRF-Token", "csrf-value")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "session", Value: "signed-in"})
	if rev != "" {
		req.Header.Set("If-Match", strconv.Quote(rev))
	}
	return req
}

func (f hubFixture) send(req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}
func (f hubFixture) expect(t *testing.T, req *http.Request, code int) *httptest.ResponseRecorder {
	t.Helper()
	w := f.send(req)
	if w.Code != code {
		t.Fatalf("%s %s: got %d, want %d: %s", req.Method, req.URL.Path, w.Code, code, w.Body)
	}
	return w
}

func deviceJSON(name, host, secret string) string {
	in := devices.Input{Name: name, Kind: "nikki", Group: "路由器", URL: "http://" + host + ":9090/ui/"}
	if secret != "" {
		in.Secret = &secret
	}
	data, _ := json.Marshal(in)
	return string(data)
}
func (f hubFixture) add(t *testing.T, host, secret string) view {
	t.Helper()
	w := f.expect(t, testRequest("POST", "/api/devices", deviceJSON(host, host, secret), ""), 200)
	var d view
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || d.ID == "" || d.Revision == "" || d.HasSecret != (secret != "") || d.URL != "http://"+host+":9090" {
		t.Fatalf("unexpected public device %s: %v", w.Body, err)
	}
	if secret != "" && strings.Contains(w.Body.String(), secret) {
		t.Fatal("public device contains credential")
	}
	return d
}
func route(d view) string    { return "/r/" + d.ID + "/" + d.Revision + "/" }
func editPath(d view) string { return "/api/devices/" + d.ID }

func TestHubAccess(t *testing.T) {
	f := newHub(t, nil)
	d := f.add(t, "alpha.test", "alpha-key")
	panel := "/panel/" + d.ID + "/" + d.Revision + "/LICENSE.txt"
	for _, path := range []string{"/api/me", "/api/devices", route(d) + "version", panel} {
		req := testRequest("GET", path, "", "")
		req.Header.Del("Cookie")
		f.expect(t, req, 401)
	}
	for _, tc := range []struct {
		method, path, header, value string
		code                        int
	}{
		{"GET", "/api/me", "Host", "other.test", 421},
		{"POST", "/api/devices", "X-CSRF-Token", "", 403},
		{"DELETE", editPath(d), "X-CSRF-Token", "incorrect", 403},
		{"POST", editPath(d) + "/test", "Origin", "https://other.test", 403},
		{"GET", route(d) + "version", "Origin", "null", 403},
		{"GET", route(d) + "version", "Sec-Fetch-Site", "same-site", 403},
		{"PATCH", route(d) + "configs", "Origin", "", 403},
		{"GET", route(d) + "traffic", "Upgrade", "other", 403},
		{"GET", route(d) + "ui/", "", "", 404},
		{"GET", route(d) + "proxies/%2e%2e/settings", "", "", 404},
	} {
		r := testRequest(tc.method, tc.path, "", d.Revision)
		switch tc.header {
		case "Host":
			r.Host = tc.value
		case "":
		default:
			r.Header.Set(tc.header, tc.value)
		}
		f.expect(t, r, tc.code)
	}
	req := testRequest("GET", route(d)+"traffic", "", "")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Del("Origin")
	f.expect(t, req, 403)
	w := f.expect(t, testRequest("GET", panel, "", ""), 200)
	if w.Header().Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Fatal("panel frame policy")
	}
}

func TestHubConcurrentEdit(t *testing.T) {
	f := newHub(t, nil)
	d := f.add(t, "alpha.test", "credential-only")
	path := editPath(d)
	f.expect(t, testRequest("PUT", path, deviceJSON("edit", "alpha.test", ""), ""), 409)
	f.expect(t, testRequest("POST", "/api/devices", `{"unexpected":1}`, ""), 400)
	f.expect(t, testRequest("POST", "/api/devices", deviceJSON("edit", "alpha.test", "")+"{}", ""), 400)

	start := make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, 2)
	for _, name := range []string{"新名称 A", "新名称 B"} {
		req := testRequest("PUT", path, deviceJSON(name, "alpha.test", ""), d.Revision)
		go func() { <-start; done <- f.send(req) }()
	}
	close(start)
	success, conflict := <-done, <-done
	if success.Code == 409 {
		success, conflict = conflict, success
	}
	var updated view
	if success.Code != 200 || conflict.Code != 409 || json.Unmarshal(success.Body.Bytes(), &updated) != nil || updated.Revision == d.Revision || !updated.HasSecret {
		t.Fatalf("competing edits: %d, %d", success.Code, conflict.Code)
	}
	list := f.expect(t, testRequest("GET", "/api/devices", "", ""), 200)
	var rows []view
	if strings.Contains(list.Body.String(), "credential-only") || json.Unmarshal(list.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0] != updated {
		t.Fatal("stale or unsafe inventory")
	}
	f.expect(t, testRequest("GET", route(d)+"version", "", ""), 409)
	f.expect(t, testRequest("GET", "/panel/"+d.ID+"/"+d.Revision+"/LICENSE.txt", "", ""), 409)
	f.expect(t, testRequest("POST", path+"/test", "", d.Revision), 409)
	f.expect(t, testRequest("DELETE", path, "", d.Revision), 409)
	f.expect(t, testRequest("DELETE", path, "", updated.Revision), 200)
	f.expect(t, testRequest("GET", route(updated)+"version", "", ""), 404)
	f.expect(t, testRequest("POST", path+"/test", "", updated.Revision), 404)
	list = f.expect(t, testRequest("GET", "/api/devices", "", ""), 200)
	if strings.TrimSpace(list.Body.String()) != "[]" {
		t.Fatal("deleted row remains")
	}
}

func TestHubProbe(t *testing.T) {
	for _, tc := range []struct {
		code                 int
		body, state, version string
	}{
		{200, `{"version":"v1.19.0"}`, "online", "v1.19.0"},
		{200, "<html>Not an API</html>", "invalid", ""},
		{401, "private", "denied", ""},
		{403, "private", "denied", ""},
		{302, "private", "invalid", ""},
	} {
		t.Run(strconv.Itoa(tc.code)+"-"+tc.state, func(t *testing.T) {
			f := newHub(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.RequestURI() != "/version" || r.Host != "alpha.test:9090" || r.Header.Get("Authorization") != "Bearer device-key" || r.Header.Get("Cookie") != "" {
					t.Error("incorrect probe")
				}
				if tc.code == 302 {
					w.Header().Set("Location", "http://beta.test:9090/private")
				}
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			})
			d := f.add(t, "alpha.test", "device-key")
			w := f.expect(t, testRequest("POST", editPath(d)+"/test", "", d.Revision), 200)
			var got result
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.State != tc.state || got.Version != tc.version || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("probe: %s", w.Body)
			}
		})
	}
}

func TestHubRelayIsolation(t *testing.T) {
	path := "/proxies/" + url.PathEscape("香港 / 日本 #1")
	const body = `{"name":"东京 01"}`
	backends := map[string]string{"alpha.test": "first-key", "beta.test": "second-key", "free.test": ""}
	f := newHub(t, func(w http.ResponseWriter, r *http.Request) {
		secret, ok := backends[strings.TrimSuffix(r.Host, ":9090")]
		want := ""
		if secret != "" {
			want = "Bearer " + secret
		}
		if !ok || r.Header.Get("Authorization") != want {
			t.Error("controller credentials crossed device boundaries")
		}
		for _, h := range []string{"Cookie", "Origin", "Referer", "X-CSRF-Token", "X-Forwarded-For", "X-Test"} {
			if r.Header.Get(h) != "" {
				t.Errorf("controller received %s", h)
			}
		}
		if r.URL.Path == "/version" {
			w.Header().Set("Location", "http://beta.test:9090/other")
			w.WriteHeader(307)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || string(data) != body || r.Method != "PUT" || r.URL.EscapedPath() != path || r.URL.RawQuery != "timeout=3000" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("controller request %s %s %q: %v", r.Method, r.URL.RequestURI(), data, err)
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Set-Cookie", "session=other")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Location", "/login")
		w.Header().Set("Refresh", "0;url=/login")
		w.Header().Set("X-Device", "private")
		replyBody, _ := json.Marshal(r.Host)
		w.Write(replyBody)
	})
	var first view
	for host, key := range backends {
		d := f.add(t, host, key)
		if first.ID == "" {
			first = d
		} else {
			f.expect(t, testRequest("GET", "/r/"+d.ID+"/"+first.Revision+"/version", "", ""), 409)
		}
		req := testRequest("PUT", route(d)+path[1:]+"?token=one&timeout=3000&secret=two&token=three", body, "")
		req.Header.Del("X-CSRF-Token") // Zashboard sends only a same-origin Origin header.
		req.Header.Set("Authorization", "Bearer from-browser")
		req.Header.Set("Referer", testOrigin+"/panel/")
		req.Header.Set("X-Test", "private")
		req.Header.Set("X-Forwarded-For", "192.0.2.1")
		w := f.expect(t, req, 200)
		if w.Body.String() != strconv.Quote(host+":9090") || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || !strings.Contains(strings.Join(w.Header().Values("Content-Security-Policy"), ","), "sandbox") {
			t.Fatalf("incorrect device response: %s %v", w.Body, w.Header())
		}
		for _, h := range []string{"Set-Cookie", "Access-Control-Allow-Origin", "Location", "Refresh", "X-Device"} {
			if w.Header().Get(h) != "" {
				t.Errorf("browser received %s", h)
			}
		}
	}
	w := f.expect(t, testRequest("GET", route(first)+"version", "", ""), 502)
	if w.Header().Get("Location") != "" {
		t.Error("forwarded a redirect")
	}
}

func TestHubEditCancelsStream(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	f := newHub(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "{}\n")
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(5 * time.Second):
		}
	})
	d := f.add(t, "alpha.test", "before")
	done := make(chan struct{})
	go func() { defer close(done); f.send(testRequest("GET", route(d)+"traffic", "", "")) }()
	awaitSignal(t, started, "stream did not open")
	f.expect(t, testRequest("PUT", editPath(d), deviceJSON("alpha.test", "alpha.test", "after"), d.Revision), 200)
	awaitSignal(t, stopped, "editing credential did not close controller stream")
	awaitSignal(t, done, "relay remained open")
	f.expect(t, testRequest("GET", route(d)+"version", "", ""), 409)
}

func awaitSignal(t *testing.T, ch <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal(failure)
	}
}

// RFC 6455 sample handshake and one unmasked text frame. Use a real TCP
// connection on both sides so cancellation also tests upgraded connections.
func TestHubWebSocket(t *testing.T) {
	for _, action := range []string{"delete", "logout"} {
		t.Run(action, func(t *testing.T) {
			var count atomic.Int32
			closed := make(chan struct{})
			f := newHub(t, func(w http.ResponseWriter, r *http.Request) {
				if count.Add(1) != 1 || r.URL.RequestURI() != "/traffic" || r.Header.Get("Authorization") != "Bearer socket-key" || r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" {
					t.Error("incorrect upstream websocket handshake")
				}
				c, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\nSet-Cookie: session=upstream\r\n\r\n")
				rw.Write([]byte{0x81, 2, '{', '}'})
				rw.Flush()
				if _, err := rw.ReadByte(); err != nil {
					close(closed)
				}
			})
			d := f.add(t, "alpha.test", "socket-key")
			server := httptest.NewServer(f.handler)
			defer server.Close()
			c, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(4 * time.Second))
			req := testRequest("GET", route(d)+"traffic?token=browser-token", "", "")
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			req.Header.Set("Sec-WebSocket-Version", "13")
			if err := req.Write(c); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(c)
			res, err := http.ReadResponse(reader, req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != 101 || res.Header.Get("Set-Cookie") != "" || res.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
				t.Fatalf("websocket response %d %v", res.StatusCode, res.Header)
			}
			var frame [4]byte
			if _, err := io.ReadFull(reader, frame[:]); err != nil || frame != [4]byte{0x81, 2, '{', '}'} {
				t.Fatalf("traffic frame: %x, %v", frame, err)
			}
			if action == "delete" {
				f.expect(t, testRequest("DELETE", editPath(d), "", d.Revision), 200)
			} else {
				f.logout()
			}
			awaitSignal(t, closed, "upgraded connection left open on controller")
			if _, err := reader.ReadByte(); err == nil {
				t.Fatal("browser continued receiving data")
			} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("browser connection remained open")
			}
		})
	}
}
