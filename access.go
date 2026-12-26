package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"zashhub/internal/auth"
)

func accessMode() (string, error) {
	switch strings.ToLower(env("AUTH_MODE", "oauth2")) {
	case "oauth2", "oidc":
		return "oidc", nil // Preserve the OIDC mode in /api/me.
	case "basic":
		return "basic", nil
	case "none":
		return "none", nil
	default:
		return "", errors.New("AUTH_MODE 仅支持 oauth2、basic 或 none")
	}
}

func parseOrigin(origin, mode string) (*url.URL, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme+"://"+u.Host != origin || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("PUBLIC_URL 须为 HTTP(S) 根地址，不带路径、查询或凭据")
	}
	if u.Scheme == "http" && mode == "oidc" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
		return nil, errors.New("OAuth2 模式的 PUBLIC_URL 须使用 HTTPS，回环地址除外")
	}
	return u, nil
}

func newAccess(ctx context.Context, mode, origin string) (authenticator, error) {
	switch mode {
	case "oidc":
		alg := env("OIDC_SIGNING_ALG", "asymmetric")
		if alg != "asymmetric" && alg != "HS256" {
			return nil, errors.New("OIDC_SIGNING_ALG 仅支持 asymmetric 或 HS256")
		}
		sec, err := readSecret("OIDC_CLIENT_SECRET", "/run/secrets/oidc_client_secret")
		if err != nil {
			return nil, err
		}
		m, err := auth.New(ctx, auth.Config{Origin: origin, Issuer: env("OIDC_ISSUER", ""), ClientID: env("OIDC_CLIENT_ID", ""), ClientSecret: sec, AllowedSub: env("OIDC_ALLOWED_SUB", ""), HS256: alg == "HS256"})
		if err != nil {
			return nil, fmt.Errorf("Authentik 初始化失败：%w", err)
		}
		return m, nil
	case "basic", "none":
		a := &directAccess{origin: origin, session: auth.Session{Context: ctx, CSRF: rand.Text(), Name: "匿名管理员"}}
		if mode == "none" {
			log.Print("警告：AUTH_MODE=none，所有能访问本服务的客户端均有完整管理权限")
			return a, nil
		}
		user := env("BASIC_AUTH_USER", "")
		if user == "" || strings.ContainsAny(user, ":\r\n") {
			return nil, errors.New("请设置 BASIC_AUTH_USER，不能包含冒号或换行")
		}
		password, err := readSecret("BASIC_AUTH_PASSWORD", "/run/secrets/basic_auth_password")
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(origin, "http://") {
			log.Print("HTTP Basic 明文传输仅适用于隔离的可信网络，请在外部入口使用 HTTPS")
		}
		a.session.Name = user
		a.basic = true
		a.digest = sha256.Sum256([]byte(user + ":" + password))
		return a, nil
	default:
		return nil, errors.New("未知认证模式")
	}
}

// Check the landing page as well as API and panel requests. A gateway probe
// must never succeed with invalid credentials. Pass only the identity onward.
type directAccess struct {
	origin  string
	session auth.Session
	basic   bool
	digest  [32]byte
}

type identityKey struct{}

func (a *directAccess) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.basic {
			user, password, ok := r.BasicAuth()
			sum := sha256.Sum256([]byte(user + ":" + password))
			if !ok || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare(sum[:], a.digest[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="ZashHub", charset="UTF-8"`)
				fail(w, http.StatusUnauthorized, "需要有效的 HTTP Basic 凭据")
				return
			}
		}
		r.Header.Del("Authorization")
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, a.session)))
	})
}
func (*directAccess) Register(*http.ServeMux) {}
func (*directAccess) Session(r *http.Request) (auth.Session, bool) {
	s, ok := r.Context().Value(identityKey{}).(auth.Session)
	return s, ok
}
func (a *directAccess) CheckCSRF(r *http.Request, s auth.Session) bool {
	return r.Header.Get("Origin") == a.origin && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.CSRF)) == 1
}
