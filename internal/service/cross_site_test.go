package service_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/registry"
	"github.com/maxgfr/feelc/internal/service"
)

// A text/plain POST needs no CORS preflight, so any web page can send one to a local server. It must
// not reach the endpoints that spend the operator's LLM key or change what is served.
func TestCrossSiteRequestsRefused(t *testing.T) {
	clearLLMEnv(t)
	var keys []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("x-api-key"))
		io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
	}))
	defer upstream.Close()
	t.Setenv("ANTHROPIC_API_KEY", "sk-made-up")
	t.Setenv("FEELC_LLM_BASE_URL", upstream.URL)

	const chat = `{"messages":[{"role":"user","content":"hi"}]}`
	send := func(h http.Handler, path string, headers map[string]string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader(chat))
		req.Host = "localhost:8080"
		req.Header.Set("Content-Type", "text/plain")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	for _, path := range []string{"/v1/chat", "/v1/ingest", "/v1/assist", "/v1/project/chat", "/v1/modules", "/v1/admin/reload", "/v1/admin/rollback"} {
		for name, headers := range map[string]map[string]string{
			"origin":         {"Origin": "https://evil.example"},
			"sec-fetch-site": {"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"},
			"opaque origin":  {"Origin": "null"},
		} {
			if code := send(emptyHandler(), path, headers); code != http.StatusForbidden {
				t.Errorf("%s from another site (%s): code %d, want 403", path, name, code)
			}
		}
	}
	if len(keys) != 0 {
		t.Fatalf("the operator's key was used %d times by another site", len(keys))
	}

	// The embedded UI, a loopback dev frontend and non-browser clients still work.
	for name, headers := range map[string]map[string]string{
		"same origin":      {"Origin": "http://localhost:8080", "Sec-Fetch-Site": "same-origin"},
		"behind a proxy":   {"Origin": "https://rules.example", "Sec-Fetch-Site": "same-origin"},
		"loopback dev app": {"Origin": "http://localhost:3000", "Sec-Fetch-Site": "same-site"},
		"no browser":       {},
	} {
		if code := send(emptyHandler(), "/v1/chat", headers); code != http.StatusOK {
			t.Errorf("%s: code %d, want 200", name, code)
		}
	}

	// With a bearer token, a page of another site cannot authenticate: the token is the gate.
	s := service.New(registry.New(), nil, nil)
	s.SetAuthToken("tok")
	if code := send(s.Handler(), "/v1/chat", map[string]string{"Origin": "https://evil.example", "Authorization": "Bearer tok"}); code != http.StatusOK {
		t.Errorf("authenticated cross-origin client: code %d, want 200", code)
	}
}
