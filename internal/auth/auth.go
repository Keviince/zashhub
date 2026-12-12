// Package auth implements a single-administrator Authentik login for ZashHub.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"
)

const (
	flowLifetime    = 10 * time.Minute
	sessionLifetime = 8 * time.Hour
)

type Config struct {
	Origin, Issuer, ClientID, ClientSecret, AllowedSub string
	HS256                                              bool
}

type Session struct {
	Name string `json:"name"`
	CSRF string `json:"csrfToken"`
	// Use this context to interrupt active requests and upgraded connections.
	Context context.Context `json:"-"`
	cancel  context.CancelFunc
}

type loginFlow struct {
	state, nonce, verifier string
	expires                time.Time
}

type Manager struct {
	origin, allowedSub string
	client             *http.Client
	oauth              oauth2.Config
	verifier           *oidc.IDTokenVerifier
	secure             bool

	mu       sync.Mutex
	flows    map[string]loginFlow
	sessions map[string]Session
}

// Only a loopback development server is allowed to use a loopback HTTP IdP.
func validURL(raw string, allowHTTP bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	addr, _ := netip.ParseAddr(u.Hostname())
	return allowHTTP && u.Scheme == "http" && (addr.IsLoopback() || u.Hostname() == "localhost")
}

// HS256 is opt-in. The client secret never doubles as a public verification
// key and a token's untrusted header cannot change the selected key type.
type secretKey []byte

func (k secretKey) VerifySignature(_ context.Context, raw string) ([]byte, error) {
	signed, err := jose.ParseSigned(raw, []jose.SignatureAlgorithm{jose.HS256})
	if err != nil {
		return nil, err
	}
	return signed.Verify([]byte(k))
}

func New(ctx context.Context, c Config) (*Manager, error) {
	u, err := url.Parse(c.Origin)
	if err != nil || !validURL(c.Origin, true) || c.Origin != u.Scheme+"://"+u.Host {
		return nil, errors.New("控制台地址应使用 HTTPS，且不包含路径")
	}
	secure := u.Scheme == "https"
	if !validURL(c.Issuer, !secure) || strings.ContainsAny(c.Issuer, "?#") {
		return nil, errors.New("请填写有效的 Authentik HTTPS issuer")
	}
	if strings.TrimSpace(c.ClientID) == "" || strings.TrimSpace(c.ClientSecret) == "" || strings.TrimSpace(c.AllowedSub) == "" {
		return nil, errors.New("必须配置 OIDC Client ID、Client Secret 和唯一允许登录的 subject")
	}
	if c.HS256 && len(c.ClientSecret) < 32 {
		return nil, errors.New("HS256 模式需要至少 32 字节的随机 Client Secret")
	}
	client := &http.Client{
		Timeout: 12 * time.Second,
		// Do not follow redirects with a token exchange body.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, client), c.Issuer)
	if err != nil {
		return nil, errors.New("无法读取 Authentik OIDC 配置，请检查网络、证书和 issuer（包括末尾斜杠）")
	}
	var metadata struct {
		JWKS    string   `json:"jwks_uri"`
		Methods []string `json:"token_endpoint_auth_methods_supported"`
	}
	endpoint := provider.Endpoint()
	if provider.Claims(&metadata) != nil || !validURL(endpoint.AuthURL, !secure) ||
		!validURL(endpoint.TokenURL, !secure) || (!c.HS256 && !validURL(metadata.JWKS, !secure)) {
		return nil, errors.New("Authentik 的授权、令牌或公钥端点配置无效")
	}
	endpoint.AuthStyle = oauth2.AuthStyleInHeader
	if slices.Contains(metadata.Methods, "client_secret_post") && !slices.Contains(metadata.Methods, "client_secret_basic") {
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	config := &oidc.Config{ClientID: c.ClientID}
	var verifier *oidc.IDTokenVerifier
	if c.HS256 {
		config.SupportedSigningAlgs = []string{string(jose.HS256)}
		verifier = oidc.NewVerifier(c.Issuer, secretKey(c.ClientSecret), config)
	} else {
		verifier = provider.Verifier(config)
	}
	return &Manager{
		origin: c.Origin, allowedSub: c.AllowedSub, secure: secure,
		client: client, verifier: verifier,
		oauth: oauth2.Config{
			ClientID: c.ClientID, ClientSecret: c.ClientSecret, Endpoint: endpoint,
			RedirectURL: c.Origin + "/auth/callback", Scopes: []string{oidc.ScopeOpenID, oidc.ScopeProfile},
		},
		flows: make(map[string]loginFlow), sessions: make(map[string]Session),
	}, nil
}

func (m *Manager) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", m.login)
	mux.HandleFunc("GET /auth/callback", m.callback)
	mux.HandleFunc("POST /auth/logout", m.logout)
}

func randomID() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (m *Manager) cookieName(kind string) string {
	if m.secure {
		return "__Host-zashhub-" + kind
	}
	return "zashhub-" + kind
}

func (m *Manager) cookie(r *http.Request, kind string) string {
	c, err := r.Cookie(m.cookieName(kind))
	if err != nil {
		return ""
	}
	return c.Value
}

func (m *Manager) setCookie(w http.ResponseWriter, kind, id string, lifetime time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: m.cookieName(kind), Value: id, Path: "/", MaxAge: int(lifetime / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: m.secure,
	})
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func (m *Manager) login(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	now := time.Now()
	id := randomID()
	f := loginFlow{state: randomID(), nonce: randomID(), verifier: oauth2.GenerateVerifier(), expires: now.Add(flowLifetime)}
	m.mu.Lock()
	delete(m.flows, m.cookie(r, "login"))
	for key, pending := range m.flows {
		if !pending.expires.After(now) {
			delete(m.flows, key)
		}
	}
	if len(m.flows) >= 1024 {
		m.mu.Unlock()
		fail(w, http.StatusTooManyRequests, "登录请求过多，请稍后重试。", "")
		return
	}
	m.flows[id] = f
	m.mu.Unlock()
	m.setCookie(w, "login", id, flowLifetime)
	loc := m.oauth.AuthCodeURL(f.state, oidc.Nonce(f.nonce), oauth2.S256ChallengeOption(f.verifier))
	http.Redirect(w, r, loc, http.StatusFound)
}

func (m *Manager) consume(id, state string) (loginFlow, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.flows[id]
	if !ok || !f.expires.After(time.Now()) || subtle.ConstantTimeCompare([]byte(state), []byte(f.state)) != 1 {
		return loginFlow{}, false
	}
	delete(m.flows, id)
	return f, true
}

var errorPage = template.Must(template.New("error").Parse(`<!doctype html><html lang="zh-CN">
<meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>登录未完成 · ZashHub</title><main><h1>登录未完成</h1><p>{{.Message}}</p>
{{if .Subject}}<p>本次登录的 subject 为 <code>{{.Subject}}</code>。</p>
<p>若你是管理员，请确认当前账号正确，再将此值填入 OIDC_ALLOWED_SUB 并重新创建容器。</p>{{end}}
<a href="/">返回控制台</a></main></html>`))

func fail(w http.ResponseWriter, status int, message, subject string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_ = errorPage.Execute(w, struct{ Message, Subject string }{message, subject})
}

func (m *Manager) callback(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	q := r.URL.Query()
	f, ok := m.consume(m.cookie(r, "login"), q.Get("state"))
	if !ok {
		fail(w, 400, "本次登录已过期或无法验证，请从原浏览器重新登录。", "")
		return
	}
	m.setCookie(w, "login", "", -time.Second)
	if q.Has("error") || q.Get("code") == "" || len(q["code"]) != 1 || len(q["state"]) != 1 {
		fail(w, 400, "Authentik 未完成授权，请确认当前账号有权访问此应用。", "")
		return
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(r.Context(), m.client), 20*time.Second)
	defer cancel()
	result, err := m.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(f.verifier))
	if err != nil {
		fail(w, 502, "未能向 Authentik 换取令牌，请检查客户端凭据和回调地址。", "")
		return
	}
	raw, _ := result.Extra("id_token").(string)
	token, err := m.verifier.Verify(ctx, raw)
	var profile struct {
		Name     string `json:"name"`
		Username string `json:"preferred_username"`
		Party    string `json:"azp"`
	}
	if err != nil || token.Subject == "" || token.Nonce != f.nonce || token.Claims(&profile) != nil ||
		((len(token.Audience) > 1 || profile.Party != "") && profile.Party != m.oauth.ClientID) {
		fail(w, 401, "身份令牌验证失败，请检查 Authentik 签名方式、issuer、Client ID 和服务器时间。", "")
		return
	}
	// The template value is permanently locked, even if an account has this sub.
	if m.allowedSub == "__discover__" || token.Subject != m.allowedSub {
		// Display only the authenticated user's own subject. Never expose
		// the allowlist, token, authorization code, or exchange errors.
		fail(w, 403, "当前 Authentik 账号没有控制台权限。", token.Subject)
		return
	}
	name := strings.TrimSpace(profile.Name)
	if name == "" {
		name = strings.TrimSpace(profile.Username)
	}
	if name == "" {
		name = "管理员"
	}
	m.revoke(m.cookie(r, "session"))
	id := m.newSession(name)
	m.setCookie(w, "session", id, sessionLifetime)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (m *Manager) newSession(name string) string {
	id := randomID()
	ctx, cancel := context.WithTimeout(context.Background(), sessionLifetime)
	s := Session{Name: name, CSRF: randomID(), Context: ctx, cancel: cancel}
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
	context.AfterFunc(ctx, func() {
		m.mu.Lock()
		delete(m.sessions, id)
		m.mu.Unlock()
	})
	return id
}

func (m *Manager) Session(r *http.Request) (Session, bool) {
	id := m.cookie(r, "session")
	m.mu.Lock()
	s, ok := m.sessions[id]
	m.mu.Unlock()
	return s, ok && s.Context.Err() == nil
}

func (m *Manager) CheckCSRF(r *http.Request, s Session) bool {
	return s.Context != nil && s.Context.Err() == nil && s.CSRF != "" &&
		len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == m.origin &&
		len(r.Header.Values("X-CSRF-Token")) == 1 &&
		subtle.ConstantTimeCompare([]byte(s.CSRF), []byte(r.Header.Get("X-CSRF-Token"))) == 1
}

func (m *Manager) revoke(id string) {
	m.mu.Lock()
	s, ok := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if ok {
		s.cancel()
	}
}

func (m *Manager) logout(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	s, ok := m.Session(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"登录已过期"}`))
		return
	}
	if !m.CheckCSRF(r, s) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error":"请求校验失败，请刷新页面重试"}`))
		return
	}
	m.revoke(m.cookie(r, "session"))
	m.setCookie(w, "session", "", -time.Second)
	w.Write([]byte(`{"ok":true}`))
}
