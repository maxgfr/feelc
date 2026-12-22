// Package genai is feelc's OPTIONAL authoring-time LLM layer: it turns a natural-language
// conversation into a `.rules` draft. It lives strictly at the HTTP/authoring boundary (used only
// by the serve UI's /v1/chat handler) — the engine (compiler, ir, vm, verify) never imports it and
// stays pure, deterministic and network-free. "AI writes, the engine executes."
//
// Bring-your-own-LLM: the provider/model/key come from the request (or env fallback). Two adapters,
// both stdlib net/http (no SDK): Anthropic (Messages API) and OpenAI-compatible (Chat Completions,
// covering OpenAI/OpenRouter/local LM Studio/Ollama). When nothing is configured, Resolve returns
// ErrNotConfigured and the engine remains fully usable (honest degradation, like the SMT backend).
package genai

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// SystemPrompt is the authoring guidance handed to the model. It is the single source of truth for
// what the LLM may emit; it must stay in sync with docs/feel-subset.md and skills/feelc-rules/references/*.
//
//go:embed prompt/system.md
var SystemPrompt string

// ExplainPrompt narrates a deterministic decision trace in plain English (LLM off the execution
// path — it describes an already-computed result).
//
//go:embed prompt/explain.md
var ExplainPrompt string

// TestsPrompt drafts test claims for a model (then run through the deterministic /v1/check).
//
//go:embed prompt/tests.md
var TestsPrompt string

// IngestPrompt turns an arbitrary business specification into a `.rules` draft with @source
// traceability and drives the bounded auto-repair loop (it consumes the verifier's findings).
//
//go:embed prompt/ingest.md
var IngestPrompt string

// ProjectEditPrompt instructs the model to edit ONE module inside a multi-module project; the service
// appends the lexically-retrieved project context (target source + cross-module signatures) after it.
//
//go:embed prompt/project_edit.md
var ProjectEditPrompt string

// Message is one conversation turn (role "user" or "assistant").
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Config is the bring-your-own-LLM configuration supplied per request (with env fallback).
type Config struct {
	Provider string `json:"provider"` // "anthropic" (default) | "openai"
	BaseURL  string `json:"baseURL"`  // override (proxy / local / test); empty = provider default
	Model    string `json:"model"`
	APIKey   string `json:"apiKey"`
}

// Provider is a chat-completion backend. system is the authoring prompt; msgs is the thread.
type Provider interface {
	Chat(ctx context.Context, system string, msgs []Message) (string, error)
}

// ErrNotConfigured signals that no usable LLM credentials were provided (request nor env). The
// service maps this to 501 so the AI feature degrades honestly while the engine keeps working.
var ErrNotConfigured = errors.New("LLM not configured: provide provider/model/apiKey in the request, or set ANTHROPIC_API_KEY / FEELC_LLM_API_KEY")

const (
	defaultAnthropicModel = "claude-sonnet-4-6"
	defaultOpenAIModel    = "gpt-4o"
)

// Resolve fills defaults from the environment and returns a ready Provider, or ErrNotConfigured.
// Env: FEELC_LLM_PROVIDER, FEELC_LLM_MODEL, FEELC_LLM_BASE_URL, FEELC_LLM_API_KEY, ANTHROPIC_API_KEY.
//
// The environment's key only ever goes where the environment says (see envKey): a request that names
// another base URL or another provider must bring its own key, otherwise anyone who can reach the
// server could have the operator's key sent to a host of their choosing.
func Resolve(cfg Config) (Provider, error) {
	envProvider := envOr("FEELC_LLM_PROVIDER", "anthropic")
	if cfg.Provider == "" {
		cfg.Provider = envProvider
	}
	// FEELC_LLM_* describe one provider: for another one, its own defaults apply.
	model := defaultModel(cfg.Provider)
	if cfg.Provider == envProvider {
		if cfg.BaseURL == "" {
			cfg.BaseURL = os.Getenv("FEELC_LLM_BASE_URL")
		}
		model = envOr("FEELC_LLM_MODEL", model)
	}
	if cfg.APIKey == "" {
		cfg.APIKey = envKey(cfg.Provider, envProvider, cfg.BaseURL)
	}
	if cfg.Model == "" {
		cfg.Model = model
	}
	if cfg.APIKey == "" {
		return nil, ErrNotConfigured
	}
	switch cfg.Provider {
	case "anthropic":
		return &anthropic{cfg: cfg, http: defaultHTTP()}, nil
	case "openai":
		return &openai{cfg: cfg, http: defaultHTTP()}, nil
	default:
		return nil, fmt.Errorf("unknown LLM provider %q (use \"anthropic\" or \"openai\")", cfg.Provider)
	}
}

// envKey is the environment's key for provider at baseURL ("" = the provider's default address), or "".
//   - FEELC_LLM_API_KEY belongs to FEELC_LLM_PROVIDER, at FEELC_LLM_BASE_URL (or its default address);
//   - ANTHROPIC_API_KEY belongs to Anthropic: at FEELC_LLM_BASE_URL when that is Anthropic's (a proxy),
//     else only at Anthropic's default address.
func envKey(provider, envProvider, baseURL string) string {
	if provider == envProvider {
		if baseURL != os.Getenv("FEELC_LLM_BASE_URL") {
			return ""
		}
		if k := os.Getenv("FEELC_LLM_API_KEY"); k != "" {
			return k
		}
	} else if baseURL != "" {
		return ""
	}
	if provider == "anthropic" {
		return os.Getenv("ANTHROPIC_API_KEY")
	}
	return ""
}

func defaultModel(provider string) string {
	if provider == "openai" {
		return defaultOpenAIModel
	}
	return defaultAnthropicModel
}

// postChat sends payload and returns the body of a 2xx answer; name labels errors. Models differ in the
// parameters they take: Claude 4.7 and later refuse `temperature`, OpenAI's reasoning models want
// `max_completion_tokens`. A 400 that names one of those is sent again without it, so that no list of
// models has to be kept here, and older models and local servers still get what they know.
func postChat(ctx context.Context, client *http.Client, name, url string, header map[string]string, payload map[string]any) ([]byte, error) {
	for {
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("content-type", "application/json")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			return raw, nil
		}
		if resp.StatusCode != http.StatusBadRequest || !dropRefused(payload, string(raw)) {
			return nil, fmt.Errorf("%s API %d: %s", name, resp.StatusCode, snippet(raw))
		}
	}
}

// dropRefused removes from payload one parameter that the error message names, and reports whether it did.
func dropRefused(payload map[string]any, message string) bool {
	if n, ok := payload["max_tokens"]; ok && strings.Contains(message, "max_completion_tokens") {
		delete(payload, "max_tokens")
		payload["max_completion_tokens"] = n
		return true
	}
	if _, ok := payload["temperature"]; ok && strings.Contains(message, "temperature") {
		delete(payload, "temperature")
		return true
	}
	return false
}

func defaultHTTP() *http.Client { return &http.Client{Timeout: 120 * time.Second} }

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
