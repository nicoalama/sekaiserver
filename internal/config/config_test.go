package config

import "testing"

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
