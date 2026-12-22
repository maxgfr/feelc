package service_test

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/registry"
	"github.com/maxgfr/feelc/internal/service"
)

// TestUIWithAuthToken: the page must load without the token, to be able to ask for it. Nothing else does.
func TestUIWithAuthToken(t *testing.T) {
	const token = "made-up-token"
	logs, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	stderr := os.Stderr
	os.Stderr = logs // the access log goes there
	srv := service.New(registry.New(), nil, nil)
	os.Stderr = stderr
	srv.SetAuthToken(token)
	srv.EnableUI = true
	h := srv.Handler()
	code := func(method, path, auth string) int {
		rec := httptest.NewRecorder()
		req := localRequest(method, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, path := range []string{"/", "/app.js", "/auth.mjs", "/project.js", "/vendor/llm-sealed-store.js"} {
		if got := code("GET", path, ""); got != 200 {
			t.Errorf("GET %s without a token: %d, want 200", path, got)
		}
	}
	for _, c := range [][2]string{
		{"GET", "/v1/project"}, {"GET", "/v1/stats"}, {"GET", "/metrics"}, {"POST", "/v1/verify"}, {"POST", "/app.js"},
		{"GET", "/v1/../app.js"}, {"GET", "/vendor/"}, {"GET", "/nope"}, {"GET", "//v1/stats"},
	} {
		if got := code(c[0], c[1], ""); got != 401 {
			t.Errorf("%s %s without a token: %d, want 401", c[0], c[1], got)
		}
	}
	if got := code("GET", "/v1/stats", "Bearer "+token); got != 200 {
		t.Errorf("with the token: %d, want 200", got)
	}
	if got, err := os.ReadFile(logs.Name()); err != nil || !strings.Contains(string(got), "/v1/stats") || strings.Contains(string(got), token) {
		t.Errorf("access log: want the requests and not the token, got %q (%v)", got, err)
	}
	srv.EnableUI = false
	if got := code("GET", "/app.js", ""); got != 401 {
		t.Errorf("without --ui: %d, want 401", got)
	}
}
