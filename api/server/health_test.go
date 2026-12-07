package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/caitun/inferkit/services/imagefilter"
	"github.com/caitun/inferkit/services/ocr"
)

func TestHealthAndImageAuthentication(t *testing.T) {
	s := &Server{ImageFilter: new(imagefilter.Service), OCR: new(ocr.Service)}
	router := s.newRouter()
	const (
		localPeer = "127.0.0.1:1234"
		both      = healthPath + "?model=filter&model=ocr"
	)
	tests := []struct {
		method, path, peer string
		status             int
	}{
		{http.MethodGet, both, localPeer, http.StatusNoContent},
		{http.MethodGet, both, "[::1]:1234", http.StatusNoContent},
		{http.MethodGet, both, "192.0.2.1:1234", http.StatusNotFound},
		{http.MethodGet, healthPath + "?model=other", localPeer, http.StatusBadRequest},
		{http.MethodPost, "/api/image/filter", localPeer, http.StatusForbidden},
		{http.MethodPost, "/api/image/ocr", localPeer, http.StatusForbidden},
	}
	for _, test := range tests {
		req := httptest.NewRequestWithContext(t.Context(), test.method, test.path, nil)
		req.RemoteAddr = test.peer
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != test.status {
			t.Errorf("%s %s from %s = %d, want %d", test.method, test.path, test.peer, response.Code, test.status)
		}
	}
}

func TestHealthFailsWhenRequestedModelIsDisabled(t *testing.T) {
	s := &Server{ImageFilter: new(imagefilter.Service)}
	router := s.newRouter()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, healthPath+"?model=filter&model=ocr", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusServiceUnavailable || response.Body.Len() != 0 {
		t.Fatalf("disabled model returned %d %q", response.Code, response.Body)
	}
}
