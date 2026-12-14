package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func collectStream(t *testing.T, ch <-chan StreamChunk) string {
	t.Helper()
	var out strings.Builder
	timeout := time.After(10 * time.Second)
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				return out.String()
			}
			if chunk.Err != nil {
				t.Fatalf("stream error: %v", chunk.Err)
			}
			out.WriteString(chunk.Data)
		case <-timeout:
			t.Fatal("stream did not close")
		}
	}
}

func TestForwardStreamPreservesSSEBytes(t *testing.T) {
	const want = "data: {\"choices\":[{\"delta\":{\"content\":\"ho\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"la\"}}]}\n\n" +
		"data: [DONE]\n\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"stream":true`) {
			t.Errorf("backend did not receive stream:true body: %s", string(body))
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer is not a Flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// Escribir un evento partido a propósito: el lector por líneas
		// debe reconstruirlo sin perder ni duplicar bytes.
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ho\"}}]}\n")
		flusher.Flush()
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, "\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"la\"}}]}\n\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	p := New(srv.URL, 10)
	ch, err := p.ForwardStream(context.Background(), "POST", "/v1/chat/completions",
		map[string]string{"content-type": "application/json"},
		`{"model":"fake","stream":true,"messages":[]}`)
	if err != nil {
		t.Fatalf("ForwardStream: %v", err)
	}
	if got := collectStream(t, ch); got != want {
		t.Fatalf("stream bytes mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestForwardStreamContextCancelStopsRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		flusher.Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	p := New(srv.URL, 10)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := p.ForwardStream(ctx, "POST", "/v1/chat/completions",
		map[string]string{"content-type": "application/json"}, `{"stream":true}`)
	if err != nil {
		t.Fatalf("ForwardStream: %v", err)
	}

	select {
	case chunk := <-ch:
		if chunk.Data != "data: first\n" {
			t.Fatalf("first chunk = %q", chunk.Data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first chunk")
	}

	cancel()

	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("stream did not stop after context cancel")
		}
	}
}
