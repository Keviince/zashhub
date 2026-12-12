package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"zashhub/internal/auth"
	"zashhub/internal/devices"
)

func deviceTransport() *http.Transport {
	return &http.Transport{
		DialContext:        privateDial,
		DisableCompression: true, MaxIdleConns: 64, MaxIdleConnsPerHost: 8, MaxConnsPerHost: 24,
		ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 6 * time.Second, IdleConnTimeout: 60 * time.Second,
	}
}

// Resolve once per connection and dial the checked literal. No HTTP proxy or
// redirect may change the destination of a controller credential.
func privateDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(ctx, 6*time.Second)
	defer stop()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	last := errors.New("没有可用的内网地址")
	dial := net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	for _, ip := range ips {
		if !devices.AllowedAddr(ip) {
			continue
		}
		c, err := dial.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

func setAuth(h http.Header, d devices.Device) {
	h.Del("Authorization")
	if d.Secret != "" {
		h.Set("Authorization", "Bearer "+d.Secret)
	}
}

type result struct {
	State   string `json:"state"`
	Message string `json:"message"`
	Version string `json:"version,omitempty"`
	MS      int64  `json:"ms"`
}

func (a *app) check(w http.ResponseWriter, r *http.Request, _ auth.Session) {
	d, live, ok := a.target(w, r)
	if !ok {
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	stop := context.AfterFunc(live, cancel)
	defer stop()
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", d.URL+"/version", nil)
	if err != nil {
		fail(w, 400, "设备地址无效")
		return
	}
	setAuth(req.Header, d)
	res, err := a.transport.RoundTrip(req)
	status := result{State: "offline", Message: "服务器无法连接控制端口。请检查 NetBird 路由、端口及防火墙。"}
	if err == nil {
		defer res.Body.Close()
		switch res.StatusCode {
		case 200:
			var v struct {
				Version string `json:"version"`
			}
			if json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&v) == nil && v.Version != "" && len(v.Version) < 160 {
				status = result{State: "online", Message: "连接正常", Version: v.Version}
			} else {
				status = result{State: "invalid", Message: "返回内容不是 Mihomo 版本信息，请检查控制端口。"}
			}
		case 401, 403:
			status = result{State: "denied", Message: "设备拒绝访问，请核对控制密钥和访问权限。"}
		default:
			status = result{State: "invalid", Message: "控制接口响应异常，请核对地址和端口。"}
		}
	} else if strings.Contains(err.Error(), "certificate") {
		status.Message = "HTTPS 证书验证失败，请核对证书域名和签发机构。"
	}
	status.MS = time.Since(start).Milliseconds()
	reply(w, 200, status)
}

func apiPathAllowed(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if s == "." || s == ".." || strings.ContainsAny(s, "\\\x00\r\n") {
			return false
		}
	}
	top, _, _ := strings.Cut(p, "/")
	switch top {
	case "":
		return p == ""
	case "version", "configs", "traffic", "memory", "logs", "proxies", "connections", "providers", "rules", "group", "cache", "dns", "restart", "upgrade", "storage", "honk", "statistics", "meta":
		return true
	}
	return false
}

func (a *app) relay(w http.ResponseWriter, r *http.Request, _ auth.Session) {
	d, live, ok := a.target(w, r)
	if !ok {
		return
	}
	target, _ := url.Parse(d.URL)
	switch r.Method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE":
	default:
		fail(w, 405, "不支持的请求")
		return
	}
	p := r.PathValue("path")
	if !apiPathAllowed(p) {
		fail(w, 404, "未知控制接口")
		return
	}
	upgrade := r.Header.Get("Upgrade")
	if upgrade != "" && (!strings.EqualFold(upgrade, "websocket") || r.Method != "GET" || r.Header.Get("Origin") != a.origin) {
		fail(w, 403, "WebSocket 来源不符")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(live, cancel)
	defer func() { stop(); cancel() }()
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	rp := &httputil.ReverseProxy{
		Transport:     a.transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme = target.Scheme
			out.URL.Host = target.Host
			out.Host = target.Host
			out.URL.Path = "/" + p
			// Preserve escaped slashes in group and node names.
			parts := strings.SplitN(pr.In.URL.EscapedPath(), "/", 5)
			out.URL.RawPath = ""
			if len(parts) == 5 {
				out.URL.RawPath = "/" + parts[4]
			}
			q := out.URL.Query()
			q.Del("token")
			q.Del("secret")
			out.URL.RawQuery = q.Encode()
			for k := range out.Header {
				switch http.CanonicalHeaderKey(k) {
				case "Accept", "Content-Type", "Connection", "Upgrade", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Extensions", "Sec-Websocket-Protocol":
				default:
					out.Header.Del(k)
				}
			}
			setAuth(out.Header, d)
		},
		ModifyResponse: func(res *http.Response) error {
			if res.StatusCode >= 300 && res.StatusCode < 400 {
				return errors.New("拒绝控制端口跳转")
			}
			// An upstream speaks data only. Never relay HTML, cookies, CORS or
			// navigation headers into the management origin.
			if res.StatusCode != 101 {
				res.Header = make(http.Header)
				res.Header.Set("Content-Type", "application/json; charset=utf-8")
				res.Header.Set("Content-Security-Policy", "default-src 'none'; sandbox")
			} else {
				for k := range res.Header {
					if !strings.HasPrefix(strings.ToLower(k), "sec-websocket-") && !strings.EqualFold(k, "Connection") && !strings.EqualFold(k, "Upgrade") {
						res.Header.Del(k)
					}
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				fail(w, 502, "无法连接设备控制接口")
			}
		},
	}
	rp.ServeHTTP(w, r.WithContext(ctx))
}
