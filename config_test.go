package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadSecret(t *testing.T) {
	dir := t.TempDir()
	file := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fallback := file("default", "from-default\n")
	custom := file("custom", "from-file\r\n")
	empty := file("empty", " \r\n\t")
	missing := filepath.Join(dir, "missing")
	for _, name := range []string{"OIDC_CLIENT_SECRET", "ENCRYPTION_KEY"} {
		for _, tc := range []struct {
			test, value, path, defaultPath, want string
		}{
			{"direct", "from-env", "", fallback, "from-env"},
			{"blank-file-ignored", "  from-env\n", " ", missing, "from-env"},
			{"explicit-file", "", custom, fallback, "from-file"},
			{"blank-value-ignored", " \t", custom, missing, "from-file"},
			{"legacy-default", "", "", fallback, "from-default"},
			{"conflict", "from-env", custom, fallback, ""},
			{"conflict-with-missing-file", "from-env", missing, fallback, ""},
			{"missing-explicit-file", "", missing, fallback, ""},
			{"empty-explicit-file", "", empty, fallback, ""},
			{"missing-default", "", "", missing, ""},
			{"empty-default", "  ", "  ", empty, ""},
		} {
			t.Run(name+"/"+tc.test, func(t *testing.T) {
				t.Setenv(name, tc.value)
				t.Setenv(name+"_FILE", tc.path)
				got, err := readSecret(name, tc.defaultPath)
				if got != tc.want || (err != nil) != (tc.want == "") {
					t.Fatal("incorrect secret source or error status")
				}
				if err == nil {
					return
				}
				msg := err.Error()
				if !strings.Contains(msg, name) || !strings.Contains(msg, name+"_FILE") {
					t.Fatal("missing configuration names")
				}
				for _, private := range []string{"from-env", "from-file", "from-default", dir} {
					if strings.Contains(msg, private) {
						t.Fatal("secret or path leaked in configuration error")
					}
				}
			})
		}
	}
}

func TestInvalidEncryptionKeyRedacted(t *testing.T) {
	t.Setenv("PUBLIC_URL", "https://zash.example.com")
	t.Setenv("OIDC_SIGNING_ALG", "asymmetric")
	t.Setenv("OIDC_CLIENT_SECRET", "oidc-placeholder")
	t.Setenv("OIDC_CLIENT_SECRET_FILE", "")
	t.Setenv("ENCRYPTION_KEY", "invalid-placeholder")
	t.Setenv("ENCRYPTION_KEY_FILE", "")
	err := start()
	if err == nil || !strings.Contains(err.Error(), "64") || strings.Contains(err.Error(), "placeholder") {
		t.Fatal("invalid key should be rejected without disclosing either secret")
	}
}
