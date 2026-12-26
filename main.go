package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"zashhub/internal/devices"
)

//go:embed web/* panel/zashboard.zip panel/LICENSE.txt
var files embed.FS

func env(name, fallback string) string {
	if s := strings.TrimSpace(os.Getenv(name)); s != "" {
		return s
	}
	return fallback
}

// A direct value overrides the legacy default path, but never an explicit file.
func readSecret(name, defaultPath string) (string, error) {
	value := env(name, "")
	path := env(name+"_FILE", "")
	if value != "" {
		if path != "" {
			return "", fmt.Errorf("%s 与 %s_FILE 只能设置一项", name, name)
		}
		return value, nil
	}
	if path == "" {
		path = defaultPath
	}
	data, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return "", fmt.Errorf("请设置 %s 或通过 %s_FILE 指定可读取的非空文件", name, name)
	}
	return strings.TrimSpace(string(data)), nil
}

func initPanel() (fs.FS, error) {
	b, err := files.ReadFile("panel/zashboard.zip")
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != "ec794e7c4daf4c839ecbc0a1292fdaf7bc7a6e3e4a4ce284db2b32379145c278" {
		return nil, errors.New("内置 Zashboard 发行包校验失败")
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	return fs.Sub(z, "dist")
}

func start() error {
	mode, err := accessMode()
	if err != nil {
		return err
	}
	origin := strings.TrimRight(env("PUBLIC_URL", ""), "/")
	u, err := parseOrigin(origin, mode)
	if err != nil {
		return err
	}
	raw, err := readSecret("ENCRYPTION_KEY", "/run/secrets/encryption_key")
	if err != nil {
		return err
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != 32 {
		return errors.New("加密密钥须为 64 位十六进制字符串")
	}
	store, err := devices.Open(env("DATA_DIR", "data"), key)
	if err != nil {
		return err
	}
	panel, err := initPanel()
	if err != nil {
		return err
	}

	root, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	manager, err := newAccess(root, mode, origin)
	if err != nil {
		return err
	}
	routeKey, err := hkdf.Key(sha256.New, key, nil, "zashhub/route/v1", 32)
	if err != nil {
		return err
	}
	app := &app{mode: mode, host: u.Host, origin: origin, auth: manager, store: store, panel: panel, transport: deviceTransport(), key: routeKey}
	srv := &http.Server{Addr: env("LISTEN", ":8080"), Handler: app.handler(), ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 45 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32768}
	go func() {
		<-root.Done()
		ctx, stop := context.WithTimeout(context.Background(), 6*time.Second)
		defer stop()
		_ = srv.Shutdown(ctx)
	}()
	log.Printf("ZashHub · %s · auth=%s", origin, mode)
	if err = srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func main() {
	gen := flag.Bool("generate-key", false, "生成设备存储的随机加密密钥")
	health := flag.Bool("healthcheck", false, "检查容器内的本机服务")
	flag.Parse()
	if *gen {
		var b [32]byte
		rand.Read(b[:])
		fmt.Printf("%x\n", b[:])
		return
	}
	if *health {
		host, port, err := net.SplitHostPort(env("LISTEN", ":8080"))
		if err != nil {
			os.Exit(1)
		}
		if host == "" || host == "0.0.0.0" {
			host = "127.0.0.1"
		}
		if host == "::" {
			host = "::1"
		}
		c := &http.Client{Timeout: 3 * time.Second}
		r, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
		if err != nil || r.StatusCode != 200 {
			os.Exit(1)
		}
		r.Body.Close()
		return
	}
	if err := start(); err != nil {
		log.Fatal(err)
	}
}
