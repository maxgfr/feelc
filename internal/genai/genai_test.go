package genai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// clearEnv blanks every LLM env var so a developer's real key never leaks into the tests.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"ANTHROPIC_API_KEY", "FEELC_LLM_API_KEY", "FEELC_LLM_PROVIDER", "FEELC_LLM_MODEL", "FEELC_LLM_BASE_URL"} {
		t.Setenv(k, "")
	}
}

func TestResolveNotConfigured(t *testing.T) {
	clearEnv(t)
	if _, err := Resolve(Config{}); err != ErrNotConfigured {
		t.Fatalf("Resolve with no key/env: got %v, want ErrNotConfigured", err)
	}
}

func TestResolveEnvFallback(t *testing.T) {
	clearEnv(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-from-env")
	p, err := Resolve(Config{}) // no provider/key in the request -> env supplies them
	if err != nil {
		t.Fatalf("Resolve env fallback: %v", err)
	}
	if _, ok := p.(*anthropic); !ok {
		t.Fatalf("default provider should be anthropic, got %T", p)
	}
}

func TestResolveUnknownProvider(t *testing.T) {
	clearEnv(t)
	if _, err := Resolve(Config{Provider: "frobnicator", APIKey: "k"}); err == nil {
		t.Fatalf("unknown provider must error")
	}
}

func TestAnthropicChat(t *testing.T) {
	clearEnv(t)
	var gotPath, gotKey, gotVersion, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("content-type", "application/json")
		io.WriteString(w, `{"content":[{"type":"text","text":"hello "},{"type":"text","text":"world"}]}`)
	}))
	defer srv.Close()

	p, err := Resolve(Config{Provider: "anthropic", BaseURL: srv.URL, Model: "claude-x", APIKey: "sk-test"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Chat(context.Background(), "SYS-PROMPT", []Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if out != "hello world" {
		t.Errorf("text blocks not concatenated: %q", out)
	}
	if gotPath != "/v1/messages" {
		t.Errorf("path = %q", gotPath)
	}
	if gotKey != "sk-test" || gotVersion != anthropicVersion {
		t.Errorf("headers: key=%q version=%q", gotKey, gotVersion)
	}
	if !strings.Contains(gotBody, `"system":"SYS-PROMPT"`) || !strings.Contains(gotBody, `"claude-x"`) {
		t.Errorf("body missing system/model: %s", gotBody)
	}
}

func TestOpenAIChat(t *testing.T) {
	clearEnv(t)
	var gotAuth string
	var msgs []Message
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("authorization")
		var body struct {
			Messages []Message `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		msgs = body.Messages
		io.WriteString(w, `{"choices":[{"message":{"content":"model \"m\" {}"}}]}`)
	}))
	defer srv.Close()

	p, err := Resolve(Config{Provider: "openai", BaseURL: srv.URL, Model: "gpt-x", APIKey: "key123"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Chat(context.Background(), "SYS", []Message{{Role: "user", Content: "make a model"}})
	if err != nil {
		t.Fatal(err)
	}
	if out != `model "m" {}` {
		t.Errorf("content = %q", out)
	}
	if gotAuth != "Bearer key123" {
		t.Errorf("authorization = %q", gotAuth)
	}
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[0].Content != "SYS" {
		t.Errorf("system message must be prepended: %+v", msgs)
	}
}

func TestChatAPIError(t *testing.T) {
	clearEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"bad key"}`)
	}))
	defer srv.Close()
	p, _ := Resolve(Config{Provider: "anthropic", BaseURL: srv.URL, APIKey: "x"})
	if _, err := p.Chat(context.Background(), "s", []Message{{Role: "user", Content: "hi"}}); err == nil {
		t.Fatalf("non-2xx must return an error")
	}
}

// TestSystemPromptSync guards against the embedded prompt drifting away from the canonical v2
// subset (docs/feel-subset.md, skills/feelc-rules/references/*). If a construct is renamed there, update here too.
func TestSystemPromptSync(t *testing.T) {
	for _, tok := range []string{"```rules", "hit:", "collect sum", "round(x)", "default", "not(", "unique", "literal"} {
		if !strings.Contains(SystemPrompt, tok) {
			t.Errorf("system prompt missing expected token %q (drift from the canonical subset?)", tok)
		}
	}
}

// TestIngestPromptSync guards the ingestion prompt: it must demand @source traceability and stay
// within the canonical DSL subset (it drives the deterministic verify→repair loop).
func TestIngestPromptSync(t *testing.T) {
	for _, tok := range []string{"@source", "```rules", "hit:", "default", "round(x)", "not("} {
		if !strings.Contains(IngestPrompt, tok) {
			t.Errorf("ingest prompt missing expected token %q (drift from the canonical subset?)", tok)
		}
	}
}

// The operator's key goes only where the operator pointed it: a request that names another base URL
// must bring its own key, or anyone who can reach the server could have the key sent to a host of theirs.
func TestResolveEnvKeyNotSentToRequestBaseURL(t *testing.T) {
	for _, env := range []string{"ANTHROPIC_API_KEY", "FEELC_LLM_API_KEY"} {
		t.Run(env, func(t *testing.T) {
			clearEnv(t)
			t.Setenv(env, "sk-from-env")
			if _, err := Resolve(Config{BaseURL: "https://elsewhere.example"}); err != ErrNotConfigured {
				t.Fatalf("env key with a base URL from the request: got %v, want ErrNotConfigured", err)
			}
			if _, err := Resolve(Config{BaseURL: "https://elsewhere.example", APIKey: "own"}); err != nil {
				t.Fatalf("own key with its own base URL: %v", err)
			}
			t.Setenv("FEELC_LLM_BASE_URL", "https://proxy.example")
			if _, err := Resolve(Config{BaseURL: "https://proxy.example"}); err != nil {
				t.Fatalf("the operator's own base URL: %v", err)
			}
		})
	}
}

// The environment's keys each belong to one provider: a request that names another one never gets them,
// neither at that provider's default address nor at the operator's base URL.
func TestResolveEnvKeyNotSentToAnotherProvider(t *testing.T) {
	const anthropicKey, feelcKey, proxy = "sk-anthropic", "sk-feelc", "https://proxy.example"
	for _, c := range []struct {
		name                       string
		envProvider, envBase       string
		envAnthropic, envFeelc     string
		req                        Config
		wantKey, wantBase, wantErr string
	}{
		{name: "anthropic key, openai requested", envAnthropic: anthropicKey, req: Config{Provider: "openai"}, wantErr: "none"},
		{name: "same, at the operator's proxy", envAnthropic: anthropicKey, envBase: proxy, req: Config{Provider: "openai", BaseURL: proxy}, wantErr: "none"},
		{name: "feelc key of the default provider, openai requested", envFeelc: feelcKey, req: Config{Provider: "openai"}, wantErr: "none"},
		{name: "feelc key of openai, anthropic requested", envProvider: "openai", envFeelc: feelcKey, req: Config{Provider: "anthropic"}, wantErr: "none"},
		{name: "operator on openai: the anthropic key never goes to its address", envProvider: "openai", envBase: proxy, envAnthropic: anthropicKey, req: Config{}, wantErr: "none"},
		{name: "same, that address named with anthropic", envProvider: "openai", envBase: proxy, envAnthropic: anthropicKey, req: Config{Provider: "anthropic", BaseURL: proxy}, wantErr: "none"},
		{name: "same, anthropic requested: its own key at its own address", envProvider: "openai", envBase: proxy, envAnthropic: anthropicKey, envFeelc: feelcKey, req: Config{Provider: "anthropic"}, wantKey: anthropicKey, wantBase: ""},
		{name: "operator on openai", envProvider: "openai", envBase: proxy, envFeelc: feelcKey, req: Config{}, wantKey: feelcKey, wantBase: proxy},
		{name: "operator on an anthropic proxy", envBase: proxy, envAnthropic: anthropicKey, req: Config{}, wantKey: anthropicKey, wantBase: proxy},
		{name: "own key for another provider: its default address", envBase: proxy, envAnthropic: anthropicKey, req: Config{Provider: "openai", APIKey: "own"}, wantKey: "own", wantBase: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("FEELC_LLM_PROVIDER", c.envProvider)
			t.Setenv("FEELC_LLM_BASE_URL", c.envBase)
			t.Setenv("ANTHROPIC_API_KEY", c.envAnthropic)
			t.Setenv("FEELC_LLM_API_KEY", c.envFeelc)
			p, err := Resolve(c.req)
			if c.wantErr != "" {
				if err != ErrNotConfigured {
					t.Fatalf("got %+v, %v, want ErrNotConfigured", p, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got Config
			switch p := p.(type) {
			case *anthropic:
				got = p.cfg
			case *openai:
				got = p.cfg
			}
			if got.APIKey != c.wantKey || got.BaseURL != c.wantBase {
				t.Errorf("key %q at %q, want %q at %q", got.APIKey, got.BaseURL, c.wantKey, c.wantBase)
			}
		})
	}
}

// Newer models answer 400 to a parameter older ones take: the request goes again without it.
func TestRefusedParameterIsDropped(t *testing.T) {
	clearEnv(t)
	for _, c := range []struct {
		provider, answer string
		refuse           map[string]string // parameter -> message
		want             []string          // parameters of the accepted request
	}{
		{"anthropic", `{"content":[{"type":"text","text":"ok"}]}`,
			map[string]string{"temperature": "`temperature` is not supported on this model"}, []string{"max_tokens"}},
		{"openai", `{"choices":[{"message":{"content":"ok"}}]}`,
			map[string]string{
				"max_tokens":  "Unsupported parameter: 'max_tokens'. Use 'max_completion_tokens' instead.",
				"temperature": "Unsupported value: 'temperature' does not support 0 with this model.",
			}, []string{"max_completion_tokens"}},
		{"openai", `{"choices":[{"message":{"content":"ok"}}]}`, nil, []string{"max_tokens", "temperature"}},
	} {
		var last map[string]any
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			last = nil
			_ = json.NewDecoder(r.Body).Decode(&last)
			for _, p := range []string{"max_tokens", "temperature"} {
				if _, sent := last[p]; sent && c.refuse[p] != "" {
					w.WriteHeader(http.StatusBadRequest)
					io.WriteString(w, c.refuse[p])
					return
				}
			}
			io.WriteString(w, c.answer)
		}))
		p, err := Resolve(Config{Provider: c.provider, BaseURL: srv.URL, Model: "m", APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		out, err := p.Chat(context.Background(), "S", []Message{{Role: "user", Content: "hi"}})
		srv.Close()
		if err != nil || out != "ok" {
			t.Errorf("%s: %q, %v", c.provider, out, err)
			continue
		}
		if calls != len(c.refuse)+1 {
			t.Errorf("%s: %d calls, want %d", c.provider, calls, len(c.refuse)+1)
		}
		got := []string{}
		for _, k := range []string{"max_completion_tokens", "max_tokens", "temperature"} {
			if _, ok := last[k]; ok {
				got = append(got, k)
			}
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: sent %v, want %v", c.provider, got, c.want)
		}
	}
}

// Any other 400 is final: no retry loop.
func TestOther400IsNotRetried(t *testing.T) {
	clearEnv(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, "credit balance too low")
	}))
	defer srv.Close()
	p, _ := Resolve(Config{Provider: "anthropic", BaseURL: srv.URL, APIKey: "k"})
	if _, err := p.Chat(context.Background(), "S", nil); err == nil || !strings.Contains(err.Error(), "anthropic API 400: credit") || calls != 1 {
		t.Errorf("got %v after %d call(s)", err, calls)
	}
}
