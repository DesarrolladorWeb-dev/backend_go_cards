package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRootSupportsGetAndHead(t *testing.T) {
	handler := New(nil)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, "/", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s / = %d, quiero 200", method, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / = %d, quiero 405", rec.Code)
	}
}
