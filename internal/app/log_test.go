package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// Source addresses are secrets, including when someone mistypes one.
func TestRequestLogHidesTokens(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	r := chi.NewRouter()
	r.Use(requestLog(zap.New(core)))
	r.Post("/in/{token}", func(http.ResponseWriter, *http.Request) {})
	for _, req := range []struct{ method, path string }{
		{"POST", "/in/s3cret"}, {"GET", "/in/s3cret"}, {"POST", "/in/s3cret/"}, {"POST", "/in/s3cret/extra"}, {"POST", "//in/s3cret"},
	} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(req.method, "http://x"+req.path, nil))
		e := logs.TakeAll()
		if len(e) != 1 {
			t.Fatalf("%s %s: got %d log lines, want 1", req.method, req.path, len(e))
		}
		if s := fmt.Sprint(e[0].ContextMap()); strings.Contains(s, "s3cret") {
			t.Errorf("%s %s: the token is in the log: %s", req.method, req.path, s)
		}
	}
}
