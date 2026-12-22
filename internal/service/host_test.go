package service_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/maxgfr/feelc/internal/registry"
	"github.com/maxgfr/feelc/internal/service"
)

// localRequest is httptest.NewRequest addressed to localhost, as a browser on this machine does
// (httptest's own Host is example.com, a name the server does not know).
func localRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Host = "localhost:8080"
	return r
}

// A page of evil.example whose name now resolves to 127.0.0.1 is same-origin for the browser: only the
// Host header tells it apart.
func TestUnknownHostRefused(t *testing.T) {
	send := func(h http.Handler, path, host string, headers map[string]string) int {
		req := localRequest("GET", path, nil)
		req.Host = host
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	rebound := map[string]string{"Origin": "http://evil.example:8080", "Sec-Fetch-Site": "same-origin"}

	open := service.New(registry.New(), nil, nil)
	open.AllowHosts("Rules.example", "", "feelc:8080")
	h := open.Handler()
	for _, host := range []string{"evil.example:8080", "evil.example", "localhost.evil.example", "127.0.0.1.evil.example:8080", "notlocalhost"} {
		if code := send(h, "/v1/stats", host, rebound); code != http.StatusForbidden {
			t.Errorf("Host %q: code %d, want 403", host, code)
		}
		if code := send(h, "/healthz", host, nil); code != http.StatusOK {
			t.Errorf("health probe with Host %q: code %d, want 200", host, code)
		}
	}
	for _, host := range []string{"localhost:8080", "LOCALHOST", "app.localhost:8080", "127.0.0.1:8080", "[::1]:8080", "192.168.1.20:8080", "rules.example", "rules.example.:443", "feelc:8080", ""} {
		if code := send(h, "/v1/stats", host, nil); code != http.StatusOK {
			t.Errorf("Host %q: code %d, want 200", host, code)
		}
	}

	guarded := service.New(registry.New(), nil, nil)
	guarded.SetAuthToken("tok")
	if code := send(guarded.Handler(), "/v1/stats", "rules.example", map[string]string{"Authorization": "Bearer tok"}); code != http.StatusOK {
		t.Errorf("with a token: code %d, want 200", code)
	}
	if code := send(guarded.Handler(), "/v1/stats", "evil.example", rebound); code != http.StatusUnauthorized {
		t.Errorf("rebound page without the token: code %d, want 401", code)
	}
}
