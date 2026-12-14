package client

import (
	"testing"

	"sekailink/server/internal/config"
)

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
