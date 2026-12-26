package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccessConfig(t *testing.T) {
	for input, want := range map[string]string{"": "oidc", "oauth2": "oidc", "OIDC": "oidc", "Basic": "basic", "none": "none", "noen": ""} {
		t.Setenv("AUTH_MODE", input)
		if got, err := accessMode(); got != want || (err != nil) != (want == "") {
			t.Fatalf("mode %q => %q, %v", input, got, err)
		}
	}
	const origin = "http://hub:8080"
	if _, err := parseOrigin(origin, "oidc"); err == nil {
		t.Fatal("insecure OAuth2 origin")
	}
	if _, err := parseOrigin(origin, "basic"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http://user@hub:8080", origin + "/sub", origin + "?query", "ftp://hub"} {
		if _, err := parseOrigin(bad, "none"); err == nil {
			t.Fatal("accepted invalid origin")
		}
	}
	t.Setenv("OIDC_SIGNING_ALG", "unused")
	t.Setenv("BASIC_AUTH_PASSWORD", "")
	file := filepath.Join(t.TempDir(), "password")
	t.Setenv("BASIC_AUTH_PASSWORD_FILE", file)
	t.Setenv("BASIC_AUTH_USER", "gateway")
	if _, err := newAccess(t.Context(), "basic", origin); err == nil {
		t.Fatal("missing password accepted")
	}
	if err := os.WriteFile(file, []byte("fixture-password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := newAccess(t.Context(), "basic", origin); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASIC_AUTH_PASSWORD", "fixture-password")
	if _, err := newAccess(t.Context(), "basic", origin); err == nil || strings.Contains(err.Error(), "fixture-password") {
		t.Fatal("ambiguous secret source or leaked password")
	}
	t.Setenv("BASIC_AUTH_PASSWORD_FILE", "")
	for _, user := range []string{"", "a:b"} {
		t.Setenv("BASIC_AUTH_USER", user)
		if _, err := newAccess(t.Context(), "basic", origin); err == nil {
			t.Fatal("invalid user accepted")
		}
	}
}

func TestDirectAccess(t *testing.T) {
	const origin = "http://hub:8080"
	const secret = "fixture:password"
	for _, mode := range []string{"basic", "none"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("BASIC_AUTH_USER", "gateway")
			t.Setenv("BASIC_AUTH_PASSWORD", secret)
			t.Setenv("BASIC_AUTH_PASSWORD_FILE", "")
			t.Setenv("OIDC_SIGNING_ALG", "unused")
			manager, err := newAccess(t.Context(), mode, origin)
			if err != nil {
				t.Fatal(err)
			}
			h := (&app{host: "hub:8080", mode: mode, origin: origin, auth: manager}).handler()
			call := func(method, path, pw, source, csrf string, want int) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest(method, origin+path, strings.NewReader("!"))
				if pw != "" {
					r.SetBasicAuth("gateway", pw)
				}
				r.Header.Set("X-Forwarded-For", "127.0.0.1")
				r.Header.Set("Origin", source)
				r.Header.Set("X-CSRF-Token", csrf)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want || strings.Contains(w.Body.String(), secret) {
					t.Fatalf("%s %s got %d want %d or leaked credential", method, path, w.Code, want)
				}
				if want == 401 && !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
					t.Fatal("missing challenge")
				}
				if want == 200 && path != "/healthz" && r.Header.Get("Authorization") != "" {
					t.Fatal("credential retained")
				}
				return w
			}
			call("GET", "/healthz", "", "", "", 200)
			pw := ""
			if mode == "basic" {
				pw = secret
				for _, path := range []string{"/", "/app.js", "/api/me", "/api/devices", "/r/a/b/api/test", "/panel/a/b/"} {
					call("GET", path, "", "", "", 401)
					call("GET", path, "wrong", "", "", 401)
				}
			}
			call("GET", "/", pw, "", "", 200)
			call("GET", "/auth/login", pw, "", "", 404)
			call("GET", "/api/me", pw, "https://other.test", "", 403)
			var me struct{ Mode, CSRFToken string }
			if err := json.Unmarshal(call("GET", "/api/me", pw, "", "", 200).Body.Bytes(), &me); err != nil || me.Mode != mode || me.CSRFToken == "" {
				t.Fatal("bad identity")
			}
			call("POST", "/api/devices", pw, origin, "", 403)
			call("POST", "/api/devices", pw, "", me.CSRFToken, 403)
			call("POST", "/api/devices", pw, origin, me.CSRFToken, 400) // reached JSON validation
		})
	}
}
