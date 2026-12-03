package veeam

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// streamForever writes a 200 JSON prefix then an endless string value.
func streamForever(prefix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(prefix))
		chunk := []byte(strings.Repeat("a", 64<<10))
		for {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			default:
			}
		}
	}
}

func TestAuthenticateRejectsOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(streamForever(`{"access_token":"`))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, Username: "u", Password: "p"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Authenticate(ctx); !errors.Is(err, errRespTooLarge) {
		t.Fatalf("got %v, want errRespTooLarge", err)
	}
}

func TestDoRejectsOversizedResponse(t *testing.T) {
	mux := baseMux()
	mux.HandleFunc("/api/v1/big", streamForever(`{"data":"`))
	c, _ := newTestClient(t, mux)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out map[string]any
	if err := c.do(ctx, http.MethodGet, "/api/v1/big", nil, &out); !errors.Is(err, errRespTooLarge) {
		t.Fatalf("got %v, want errRespTooLarge", err)
	}
}
