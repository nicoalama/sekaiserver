package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sekailink/server/internal/config"

	"github.com/gorilla/websocket"
)

func TestWSURLIsWebSocketToCore(t *testing.T) {
	// Único transporte del agente: WebSocket contra el core (#14).
	// Sin polling a la web ni HTTP al relay.
	cases := []struct {
		relay string
		want  string
	}{
		{relay: "ws://127.0.0.1:18080", want: "ws://127.0.0.1:18080/ws"},
		{relay: "wss://core.sekailink.dev", want: "wss://core.sekailink.dev/ws"},
		{relay: "https://core.sekailink.dev:8443", want: "wss://core.sekailink.dev:8443/ws"},
	}
	for _, tc := range cases {
		c := New(&config.Config{Relay: tc.relay, LocalHost: "127.0.0.1", LocalPort: 11434, MaxBodySizeMB: 10})
		if got := c.wsURL(); got != tc.want {
			t.Fatalf("wsURL(%q) = %q, want %q", tc.relay, got, tc.want)
		}
	}
}

func TestCancelRequestAbortsRegisteredContext(t *testing.T) {
	c := New(&config.Config{LocalHost: "127.0.0.1", LocalPort: 11434, MaxBodySizeMB: 10})

	ctx, _ := c.registerCancel("req-1")
	if ctx.Err() != nil {
		t.Fatal("fresh context already cancelled")
	}

	c.cancelRequest("req-1")

	select {
	case <-ctx.Done():
	default:
		t.Fatal("context not cancelled after cancelRequest")
	}

	c.cancelMu.Lock()
	_, present := c.cancels["req-1"]
	c.cancelMu.Unlock()
	if present {
		t.Fatal("cancel registration still present after cancelRequest")
	}

	// IDs inexistentes no deben panicar.
	c.cancelRequest("missing")
	c.unregisterCancel("missing")
}

func TestPingLoopSendsPingsAndStops(t *testing.T) {
	orig := pingInterval
	pingInterval = 50 * time.Millisecond
	defer func() { pingInterval = orig }()

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	serverConnCh := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		serverConnCh <- conn
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	clientConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer clientConn.Close()

	var serverConn *websocket.Conn
	select {
	case serverConn = <-serverConnCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server conn")
	}
	defer serverConn.Close()

	pongCh := make(chan struct{}, 16)
	// Los pong del cliente sólo se procesan cuando este lee: el
	// lector de abajo cumple el rol del loop de connectAndServe.
	clientConn.SetPongHandler(func(string) error {
		select {
		case pongCh <- struct{}{}:
		default:
		}
		return nil
	})
	go func() {
		for {
			if _, _, err := clientConn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	serverConn.SetPongHandler(func(string) error { return nil })
	go func() {
		for {
			if _, _, err := serverConn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	c := New(&config.Config{LocalHost: "127.0.0.1", LocalPort: 11434, MaxBodySizeMB: 10})
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		c.pingLoop(clientConn, stop)
		close(done)
	}()

	select {
	case <-pongCh:
	case <-time.After(5 * time.Second):
		t.Fatal("no pong received from pingLoop pings")
	}

	close(stop)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("pingLoop did not stop")
	}
}
