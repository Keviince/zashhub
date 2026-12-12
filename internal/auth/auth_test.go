package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"
)

const (
	testSecret = "local-integration-test-secret-32-bytes"
	testAdmin  = "owner-sub-for-test"
	testOrigin = "http://127.0.0.1:8080"
)

// A local issuer that checks confidential client authentication, redirect URI,
// and PKCE. Each test code serializes the expected challenge and nonce.
func issuer(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	base := srv.URL + "/application/o/zash/"
	mux.HandleFunc("GET /application/o/zash/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"issuer": base, "authorization_endpoint": srv.URL + "/authorize/",
			"token_endpoint": srv.URL + "/token/", "jwks_uri": base + "jwks/",
			"id_token_signing_alg_values_supported": []string{"RS256", "HS256"},
		})
	})
	mux.HandleFunc("GET /application/o/zash/jwks/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, Use: "sig", Algorithm: "RS256"}}})
	})
	mux.HandleFunc("POST /token/", func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		code, _ := url.ParseQuery(r.PostFormValue("code"))
		pkce := r.PostFormValue("code_verifier")
		if !ok || id != "zash" || secret != testSecret || r.PostFormValue("redirect_uri") != testOrigin+"/auth/callback" ||
			len(pkce) < 43 || oauth2.S256ChallengeFromVerifier(pkce) != code.Get("challenge") {
			t.Errorf("invalid OAuth client, redirect URI or PKCE verifier")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		claims := map[string]any{
			"aud": "zash", "sub": testAdmin, "name": "测试管理员", "iss": base,
			"exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": code.Get("nonce"),
		}
		signing := jose.SigningKey{Algorithm: jose.RS256, Key: key}
		switch code.Get("case") {
		case "discovery-placeholder":
			claims["sub"] = "__discover__"
		case "denied":
			claims["sub"] = "guest<admin>"
		case "nonce":
			claims["nonce"] = "incorrect"
		case "issuer":
			claims["iss"] = "https://id.example"
		case "expired":
			claims["exp"] = time.Now().Add(-time.Hour).Unix()
		case "party":
			claims["azp"] = "other"
		case "audience":
			claims["aud"] = "other"
		case "exchange":
			http.Error(w, testSecret, http.StatusBadRequest)
			return
		case "hs256":
			signing = jose.SigningKey{Algorithm: jose.HS256, Key: []byte(testSecret)}
		case "wrong-key":
			signing = jose.SigningKey{Algorithm: jose.HS256, Key: []byte("another-unrelated-secret-of-sufficient-length")}
		}
		signer, err := jose.NewSigner(signing, nil)
		if err != nil {
			t.Error(err)
			return
		}
		data, _ := json.Marshal(claims)
		sig, err := signer.Sign(data)
		if err != nil {
			t.Error(err)
			return
		}
		token, err := sig.CompactSerialize()
		if err != nil {
			t.Error(err)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token_type": "Bearer", "access_token": "test-access-token", "id_token": token})
	})
	return base
}

type portal struct {
	*Manager
	mux *http.ServeMux
}

func newPortal(t *testing.T, issuer string, hs bool) portal {
	t.Helper()
	m, err := New(context.Background(), Config{Origin: testOrigin, Issuer: issuer, ClientID: "zash", ClientSecret: testSecret, AllowedSub: testAdmin, HS256: hs})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	return portal{m, mux}
}

func (p portal) request(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	p.mux.ServeHTTP(w, r)
	return w
}

func (p portal) start(t *testing.T, scenario string) *http.Request {
	t.Helper()
	w := p.request(httptest.NewRequest("GET", testOrigin+"/auth/login", nil))
	if w.Code != 302 {
		t.Fatalf("login: %d", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := loc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || q.Get("state") == "" ||
		q.Get("scope") != "openid profile" || q.Get("response_type") != "code" || strings.Contains(loc.String(), testSecret) {
		t.Fatal("invalid authorization request")
	}
	code := url.Values{"nonce": {q.Get("nonce")}, "challenge": {q.Get("code_challenge")}, "case": {scenario}}
	params := url.Values{"state": {q.Get("state")}, "code": {code.Encode()}}
	r := httptest.NewRequest("GET", testOrigin+"/auth/callback?"+params.Encode(), nil)
	for _, c := range w.Result().Cookies() {
		r.AddCookie(c)
	}
	return r
}

func TestOIDCLoginLogout(t *testing.T) {
	p := newPortal(t, issuer(t), false)
	r := p.start(t, "ok")
	if w := p.request(httptest.NewRequest("GET", r.URL.String(), nil)); w.Code != 400 {
		t.Fatal("accepted a callback without its browser cookie")
	}
	bad := r.Clone(t.Context())
	bad.URL.RawQuery = "state=other&code=bad"
	if p.request(bad).Code != 400 {
		t.Fatal("accepted invalid state")
	}
	w := p.request(r)
	if w.Code != 303 || w.Header().Get("Location") != "/" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("callback: %d %s", w.Code, w.Body.String())
	}
	if p.request(r).Code != 400 {
		t.Fatal("accepted a replayed callback")
	}
	req := httptest.NewRequest("POST", testOrigin+"/auth/logout", nil)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge > 0 {
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 8*3600 || c.Domain != "" || c.Path != "/" {
				t.Fatal("session cookie attributes")
			}
			req.AddCookie(c)
		}
	}
	s, ok := p.Session(req)
	if !ok || s.Name != "测试管理员" || s.CSRF == "" || s.Context.Err() != nil {
		t.Fatal("missing session")
	}
	req.Header.Set("Origin", testOrigin)
	if p.request(req).Code != 403 {
		t.Fatal("accepted missing CSRF")
	}
	req.Header.Set("X-CSRF-Token", s.CSRF)
	req.Header.Set("Origin", "https://wrong.example")
	if p.request(req).Code != 403 {
		t.Fatal("accepted cross-origin request")
	}
	req.Header.Set("Origin", testOrigin)
	if p.request(req).Code != 200 {
		t.Fatal("logout failed")
	}
	if _, ok = p.Session(req); ok || s.Context.Err() == nil || p.CheckCSRF(req, s) || p.request(req).Code != 401 {
		t.Fatal("logged-out session still usable")
	}
}

func TestSubjectDiscoveryNeverStartsSession(t *testing.T) {
	p := newPortal(t, issuer(t), false)
	p.allowedSub = "__discover__"
	for scenario, want := range map[string]string{"ok": testAdmin, "discovery-placeholder": "__discover__"} {
		w := p.request(p.start(t, scenario))
		if w.Code != 403 || !strings.Contains(w.Body.String(), want) {
			t.Fatal("discovery should display the authenticated subject only")
		}
		for _, c := range w.Result().Cookies() {
			if c.MaxAge > 0 {
				t.Fatal("discovery must not create a session")
			}
		}
	}
}

func TestOIDCValidation(t *testing.T) {
	iss := issuer(t)
	for _, tc := range []struct {
		scenario string
		hs       bool
		want     int
	}{
		{"denied", false, 403}, {"nonce", false, 401}, {"issuer", false, 401},
		{"party", false, 401}, {"audience", false, 401}, {"expired", false, 401}, {"exchange", false, 502},
		{"hs256", false, 401}, {"hs256", true, 303}, {"wrong-key", true, 401}, {"ok", true, 401},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			p := newPortal(t, iss, tc.hs)
			w := p.request(p.start(t, tc.scenario))
			body := w.Body.String()
			if w.Code != tc.want {
				t.Fatalf("got %d want %d: %s", w.Code, tc.want, body)
			}
			for _, forbidden := range []string{testAdmin, testSecret, "test-access-token", "guest<admin>"} {
				if strings.Contains(body, forbidden) {
					t.Fatal("unsafe response body")
				}
			}
			if tc.want == 403 && !strings.Contains(body, "guest&lt;admin&gt;") {
				t.Fatal("expected escaped authenticated user's subject")
			}
			for _, c := range w.Result().Cookies() {
				if c.MaxAge > 0 {
					if tc.want != 303 {
						t.Fatal("session on failure")
					}
					p.revoke(c.Value)
				}
			}
		})
	}
}

func TestProductionSettings(t *testing.T) {
	m := Manager{secure: true}
	w := httptest.NewRecorder()
	m.setCookie(w, "session", "test", sessionLifetime)
	c := w.Result().Cookies()[0]
	if !c.Secure || !strings.HasPrefix(c.Name, "__Host-") || c.Domain != "" || c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatal("insecure production cookie")
	}
	cfg := Config{Origin: "https://zash.example", Issuer: "http://127.0.0.1:1000", ClientID: "zash", ClientSecret: testSecret, AllowedSub: testAdmin}
	if _, err := New(t.Context(), cfg); err == nil {
		t.Fatal("insecure issuer")
	}
	cfg.Issuer = "https://id.example/"
	cfg.AllowedSub = ""
	if _, err := New(t.Context(), cfg); err == nil {
		t.Fatal("missing subject")
	}
}
