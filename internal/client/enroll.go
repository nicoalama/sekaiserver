package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// EnrollResult es lo que devuelve POST /api/enroll de la web (issue
// #15): el server recién creado y su server token durable. La API
// key de cliente de la credencial nunca viene en esta respuesta.
type EnrollResult struct {
	ServerID    string `json:"server_id"`
	ServerToken string `json:"server_token"`
	Code        string `json:"code"`
	URLProvider string `json:"url_provider"`
}

type enrollErrorBody struct {
	Error string `json:"error"`
}

// Enroll canjea el enrollment token de un solo uso (15 min) por el
// server token durable del agente. webBase es el control plane
// (scheme://host de la web); el endpoint público es POST /api/enroll.
//
// Errores con mensaje de la web (invalid / already used / expired)
// se devuelven tal cual para que el usuario entienda qué pasó en el
// primer arranque, sin reintentos silenciosos.
func Enroll(ctx context.Context, webBase, token string) (*EnrollResult, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("enrollment token is empty")
	}
	base := strings.TrimRight(strings.TrimSpace(webBase), "/")
	if base == "" {
		base = "https://sekailink.dev"
	}

	body, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return nil, fmt.Errorf("marshal enroll request: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/api/enroll", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create enroll request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s/api/enroll: %w", base, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var eb enrollErrorBody
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &eb) == nil && eb.Error != "" {
			msg = eb.Error
		}
		return nil, fmt.Errorf("enrollment failed (HTTP %d): %s", resp.StatusCode, msg)
	}

	var out EnrollResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode enroll response: %w", err)
	}
	if out.ServerToken == "" || out.ServerID == "" {
		return nil, fmt.Errorf("enroll response missing server_id/server_token")
	}
	return &out, nil
}
