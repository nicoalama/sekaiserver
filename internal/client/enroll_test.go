package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnrollExchangesToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/enroll" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Token != "enr_test" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"server_id":    "srv-1",
			"server_token": "srv_secret",
			"code":         "t_testcode",
			"url_provider": "https://sekailink.dev/t_testcode",
		})
	}))
	defer srv.Close()

	out, err := Enroll(context.Background(), srv.URL, "enr_test")
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if out.ServerID != "srv-1" || out.ServerToken != "srv_secret" || out.Code != "t_testcode" {
		t.Fatalf("unexpected result: %+v", out)
	}
}

func TestEnrollSurfacesClearErrors(t *testing.T) {
	cases := []struct {
		status int
		msg    string
	}{
		{status: http.StatusConflict, msg: "enrollment token already used"},
		{status: http.StatusGone, msg: "enrollment token expired"},
		{status: http.StatusUnauthorized, msg: "invalid enrollment token"},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": tc.msg})
		}))
		_, err := Enroll(context.Background(), srv.URL, "enr_used")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("status %d: err = %v, want containing %q", tc.status, err, tc.msg)
		}
	}
}
