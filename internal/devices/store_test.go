package devices

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func testStore(t *testing.T) (*Store, string, []byte) {
	t.Helper()
	key := make([]byte, 32)
	rand.Read(key)
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir, key
}

func sampleInput() Input {
	secret := "fixture+only/%&="
	return Input{Name: "  上海路由  ", URL: "http://Node.Netbird.Cloud:9090/ui/", Kind: "nikki", Group: "  家里  ", Secret: &secret}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEncryptedLifecycle(t *testing.T) {
	s, dir, key := testStore(t)
	if js, err := json.Marshal(s.List()); err != nil || string(js) != "[]" {
		t.Fatal("empty list must be an array")
	}
	in := sampleInput()
	d, err := s.Save("", in)
	if err != nil || d.ID == "" || d.Name != "上海路由" || d.Group != "家里" ||
		d.URL != "http://node.netbird.cloud:9090" || !d.HasSecret {
		t.Fatal("create", err)
	}
	stored := read(t, s.path)
	if bytes.Contains(stored, []byte(d.Secret)) || bytes.Contains(stored, []byte(d.Name)) ||
		bytes.Contains(stored, []byte(d.URL)) {
		t.Fatal("plaintext in store")
	}
	if runtime.GOOS != "windows" {
		for path, mode := range map[string]os.FileMode{dir: 0700, s.path: 0600} {
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != mode {
				t.Fatal("permissions", path, err)
			}
		}
	}
	list := s.List()
	js, err := json.Marshal(list)
	if err != nil || bytes.Contains(js, []byte(*in.Secret)) || bytes.Contains(js, []byte(`"secret"`)) ||
		!bytes.Contains(js, []byte(`"hasSecret":true`)) {
		t.Fatal("invalid public JSON")
	}
	list[0].Name = "not saved"
	if got, ok := s.Get(d.ID); !ok || got != d {
		t.Fatal("caller mutated store")
	}
	s, err = Open(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Get(d.ID); !ok || got != d {
		t.Fatal("reopened data mismatch")
	}
	in.Secret = nil
	if _, err = s.Save(d.ID, in); err != nil || bytes.Equal(stored, read(t, s.path)) {
		t.Fatal("save must use fresh nonce", err)
	}
	in.Name, in.Kind = "另一个名称", "openclash"
	changed, err := s.Save(d.ID, in)
	if err != nil || changed.Secret != d.Secret || changed.Name != in.Name || changed.Kind != in.Kind {
		t.Fatal("credential lost on rename", err)
	}
	in.URL = "https://other.netbird.cloud"
	if _, err = s.Save(d.ID, in); err == nil {
		t.Fatal("carried secret over to new origin")
	}
	if got, ok := s.Get(d.ID); !ok || got != changed {
		t.Fatal("failed update changed the store")
	}
	in.Secret = new(string)
	cleared, err := s.Save(d.ID, in)
	if err != nil || cleared.Secret != "" || cleared.HasSecret || cleared.URL != in.URL {
		t.Fatal("clear", err)
	}
	if err = s.Delete(d.ID); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, key)
	if err != nil || len(s.List()) != 0 {
		t.Fatal("deletion was not persistent", err)
	}
	if _, ok := s.Get(d.ID); ok || !errors.Is(s.Delete(d.ID), ErrNotFound) {
		t.Fatal("missing device")
	}
	if _, err = s.Save(d.ID, in); !errors.Is(err, ErrNotFound) {
		t.Fatal("stale edit recreated deleted device")
	}
}

func TestCorruptionIsNotOverwritten(t *testing.T) {
	s, dir, key := testStore(t)
	in := sampleInput()
	first, err := s.Save("", in)
	if err != nil {
		t.Fatal(err)
	}
	data := read(t, s.path)
	for _, bad := range [][]byte{nil, key[:16], bytes.Repeat([]byte{18}, 32)} {
		if _, err := Open(dir, bad); err == nil || !bytes.Equal(read(t, s.path), data) {
			t.Fatal("wrong key accepted or data overwritten")
		}
	}
	tampered := bytes.Clone(data)
	tampered[len(tampered)-1] ^= 1
	for _, bad := range [][]byte{nil, []byte("invalid"), data[:len(header)], data[:len(data)-1], tampered} {
		if err := os.WriteFile(s.path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir, key); !errors.Is(err, errCorrupt) {
			t.Fatal("corrupt file accepted", err)
		}
		if _, err := s.Save("", in); !errors.Is(err, errChanged) {
			t.Fatal("corruption ignored during update", err)
		}
		if err := s.Delete(first.ID); !errors.Is(err, errChanged) {
			t.Fatal("corruption ignored during deletion", err)
		}
		if !bytes.Equal(read(t, s.path), bad) || len(s.List()) != 1 {
			t.Fatal("corruption changed in-memory records or overwritten file")
		}
	}
}

func TestConcurrentWrites(t *testing.T) {
	s, dir, key := testStore(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			in := sampleInput()
			d, err := s.Save("", in)
			if err != nil {
				t.Error(err)
			}
			if got, ok := s.Get(d.ID); !ok || got != d {
				t.Error("concurrent save was lost")
			}
			_ = s.List()
		})
	}
	wg.Wait()
	reopened, err := Open(dir, key)
	if err != nil || len(reopened.List()) != 8 {
		t.Fatal("concurrent saves were lost", err)
	}
}

func TestOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"http://192.168.1.1:9090/ui/":        "http://192.168.1.1:9090",
		"HTTPS://EXAMPLE.internal:0443/ui":   "https://example.internal",
		"http://edge:80/":                    "http://edge",
		"http://router-1.netbird.cloud:9090": "http://router-1.netbird.cloud:9090",
		"http://100.64.3.5:9090":             "http://100.64.3.5:9090",
		"https://[fd01:0:0::1]:8443/":        "https://[fd01::1]:8443",
	} {
		got, err := origin(raw)
		if err != nil || got != want {
			t.Errorf("origin(%q) = %q, %v, want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		"", "node", "ftp://node", "http:node", "http://", "http://:9090", "http://node:",
		"https://user:private@node", "http://@node", "http://node:65536", "http://node:0", "http://node:no",
		"http://node?", "http://node#", "http://node/ui/?secret=private", "http://node/#/proxies",
		"http://node/ui/../", "http://node/settings", "http://node/%75i/", "http://node//",
		"http://[node]", "http://[10.1.2.3]", "http://[fd01::1%25eth0]", "http://fd01::1:90",
		"http://-node", "http://node..lan", "http://node_.lan", "http://localhost.", "http://test.localhost",
		"http://metadata.google.internal", "http://00.1.2.3", "http://127.1", "http://0x7f000001", "http://2130706433",
		"http://[::ffff:127.0.0.1]", "http://127.0.0.1", "http://100.100.100.200", "http://8.8.8.8",
	} {
		if _, err := origin(raw); err == nil || strings.Contains(err.Error(), "private") {
			t.Error("accepted invalid origin or reflected credentials", raw)
		}
	}
}

func TestAllowedAddr(t *testing.T) {
	for _, ip := range []string{"192.168.50.2", "10.1.2.3", "172.16.11.2", "100.64.0.1", "100.127.2.3", "fc11::1", "fd00::1", "::ffff:100.72.1.2"} {
		if !AllowedAddr(netip.MustParseAddr(ip)) {
			t.Error("rejected internal IP", ip)
		}
	}
	for _, ip := range []string{
		"::1", "127.0.0.1", "::ffff:127.0.0.1", "0.0.0.0", "::", "169.254.169.254", "fe80::1",
		"100.100.100.200", "fd00:ec2::254", "255.255.255.255", "224.0.0.1", "ff02::1", "2001:db8::1",
		"100.63.255.255", "100.128.0.1", "1.1.1.1", "fd00::1%zone",
	} {
		if AllowedAddr(netip.MustParseAddr(ip)) {
			t.Error("accepted forbidden IP", ip)
		}
	}
}

func TestInvalidFields(t *testing.T) {
	for _, change := range []func(*Input){
		func(in *Input) { in.Name = "  " },
		func(in *Input) { in.Name = strings.Repeat("家", 81) },
		func(in *Input) { in.Group = "a\nb" },
		func(in *Input) { in.Group = strings.Repeat("a", 65) },
		func(in *Input) { in.Kind = "unknown" },
		func(in *Input) { *in.Secret = "private\r\nX: value" },
		func(in *Input) { *in.Secret = " private" },
		func(in *Input) { *in.Secret = strings.Repeat("a", 4097) },
	} {
		in := sampleInput()
		change(&in)
		if _, err := prepare(Device{}, in); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid input accepted or secret reflected")
		}
	}
}
