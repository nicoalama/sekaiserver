package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuthKeyPrefersServerToken(t *testing.T) {
	c := &Config{APIKey: "sk_client", ServerToken: "srv_agent"}
	if got := c.AuthKey(); got != "srv_agent" {
		t.Fatalf("AuthKey() = %q, want server token", got)
	}
	c.ServerToken = ""
	if got := c.AuthKey(); got != "sk_client" {
		t.Fatalf("AuthKey() legacy = %q, want api key", got)
	}
}

func TestWebBaseDerivation(t *testing.T) {
	cases := []struct {
		urlProvider string
		want        string
	}{
		{urlProvider: "https://sekailink.dev/t_abc", want: "https://sekailink.dev"},
		{urlProvider: "https://sekailink.dev", want: "https://sekailink.dev"},
		{urlProvider: "http://127.0.0.1:18181/t_testcode", want: "http://127.0.0.1:18181"},
		{urlProvider: "sekailink.dev/t_abc", want: "https://sekailink.dev"},
		{urlProvider: "", want: "https://sekailink.dev"},
	}
	for _, tc := range cases {
		c := &Config{URLProvider: tc.urlProvider}
		if got := c.WebBase(); got != tc.want {
			t.Fatalf("WebBase(%q) = %q, want %q", tc.urlProvider, got, tc.want)
		}
	}
}

func TestSaveTightensPermissions(t *testing.T) {
	dir := t.TempDir()
	// Archivo preexistente con permisos laxos (bug del instalador
	// viejo, issue #16): Save debe bajarlo a 0600.
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Relay: "wss://core.sekailink.dev", ServerToken: "srv_secret"}
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("config perms = %o, want 600", perm)
	}
	loaded, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if loaded.ServerToken != "srv_secret" {
		t.Fatalf("server token not persisted: %+v", loaded)
	}
}

func TestRelayHostPreservesPort(t *testing.T) {
	cases := []struct {
		relay string
		want  string
	}{
		{relay: "ws://127.0.0.1:18080/ws", want: "127.0.0.1:18080"},
		{relay: "wss://core.sekailink.dev", want: "core.sekailink.dev"},
		{relay: "https://example.com:8443/path", want: "example.com:8443"},
		{relay: "core.sekailink.dev:443", want: "core.sekailink.dev:443"},
	}
	for _, tc := range cases {
		c := &Config{Relay: tc.relay}
		if got := c.RelayHost(); got != tc.want {
			t.Fatalf("RelayHost(%q) = %q, want %q", tc.relay, got, tc.want)
		}
	}
}
