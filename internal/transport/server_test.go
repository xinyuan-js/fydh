package transport

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fydh/internal/room"
)

func TestHealth(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := NewServer(logger, room.NewManager(), t.TempDir()).Handler()
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if recorder.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("security headers were not applied")
	}
}

func TestSameOrigin(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "http://game.example/ws", nil)
	request.Header.Set("Origin", "http://game.example")
	if !sameOrigin(request) {
		t.Fatal("same origin should be accepted")
	}
	request.Header.Set("Origin", "http://evil.example")
	if sameOrigin(request) {
		t.Fatal("cross origin should be rejected")
	}
	request.Header.Set("Origin", "http://"+strings.ToUpper(request.Host))
	if !sameOrigin(request) {
		t.Fatal("host comparison should be case-insensitive")
	}
}
