package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// knownGLMModels mirrors the documented text-model enum from the z.ai API.
var knownGLMModels = []string{
	"glm-5.2", "glm-5.1", "glm-5-turbo", "glm-5",
	"glm-4.7", "glm-4.7-flash", "glm-4.7-flashx",
	"glm-4.6", "glm-4.5", "glm-4.5-air", "glm-4.5-x",
	"glm-4.5-airx", "glm-4.5-flash", "glm-4-32b-0414-128k",
}

// Proxy forwards OpenAI-compatible requests to the z.ai GLM API.
type Proxy struct {
	cfg    *Config
	client *http.Client

	mu           sync.Mutex
	active       string // current upstream base URL
	confirmed    bool   // a base has authenticated successfully
	fallbackDone bool   // an automatic plan fallback has already been attempted
}

func NewProxy(cfg *Config) *Proxy {
	return &Proxy{
		cfg:    cfg,
		client: &http.Client{Timeout: cfg.HTTPTimeout},
		active: cfg.ZAIBaseURL,
	}
}

// upstreamKeyFor resolves the z.ai API key to use for this request and writes an
// OpenAI-shaped error (returning ok=false) when no key is available.
//
// Resolution order:
//  1. PROXY_API_KEY set  -> client's Bearer token MUST equal it; upstream uses
//     ZAI_API_KEY (gated mode, real key hidden from clients).
//  2. ZAI_API_KEY set    -> always used (fixed mode; clients may omit a key).
//  3. otherwise          -> the client's Bearer token is forwarded to z.ai
//     (forward mode; client must send its own z.ai key).
func (p *Proxy) upstreamKeyFor(w http.ResponseWriter, r *http.Request) (string, bool) {
	token := bearerToken(r)

	if p.cfg.ProxyAPIKey != "" {
		if token != p.cfg.ProxyAPIKey {
			writeOpenAIError(w, http.StatusUnauthorized, "invalid_api_key",
				"Incorrect proxy API key. Send 'Authorization: Bearer <PROXY_API_KEY>'.")
			return "", false
		}
		if p.cfg.ZAIAPIKey == "" {
			writeOpenAIError(w, http.StatusInternalServerError, "config_error",
				"PROXY_API_KEY is set but ZAI_API_KEY is missing.")
			return "", false
		}
		return p.cfg.ZAIAPIKey, true
	}

	if p.cfg.ZAIAPIKey != "" {
		return p.cfg.ZAIAPIKey, true // fixed mode
	}
	if token != "" {
		return token, true // forward mode
	}
	writeOpenAIError(w, http.StatusUnauthorized, "missing_api_key",
		"No API key. Send 'Authorization: Bearer <z.ai key>' or set ZAI_API_KEY.")
	return "", false
}

// authMiddleware is intentionally removed: auth is resolved per-request inside
// upstreamKeyFor (forward / fixed / gated modes).

// handleChatCompletions proxies POST /v1/chat/completions.
func (p *Proxy) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST.")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "bad_request", "Failed to read request body.")
		return
	}

	var peek struct {
		Stream bool   `json:"stream"`
		Model  string `json:"model"`
	}
	_ = json.Unmarshal(body, &peek)

	resolved := p.cfg.resolveModel(peek.Model)
	body = transformRequest(body, resolved, p.cfg.ClampParams)
	wantStream := peek.Stream

	p.debugf("-> model=%q resolved=%q stream=%v bytes=%d", peek.Model, resolved, wantStream, len(body))

	apiKey, ok := p.upstreamKeyFor(w, r)
	if !ok {
		return
	}

	resp, err := p.postChat(r.Context(), apiKey, body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream_error",
			"Failed to reach z.ai: "+err.Error())
		return
	}
	defer resp.Body.Close()

	// Non-2xx: convert z.ai's flat {code,message} error into OpenAI's {error:{...}} shape.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeUpstreamError(w, resp)
		log.Printf("chat  model=%q stream=%v -> %d (error) %s", peek.Model, wantStream, resp.StatusCode, time.Since(start))
		return
	}

	if wantStream {
		p.streamResponse(w, resp)
		log.Printf("chat  model=%q stream=true -> %d %s", peek.Model, resp.StatusCode, time.Since(start))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, resp.Body)
	log.Printf("chat  model=%q stream=false -> %d %s", peek.Model, resp.StatusCode, time.Since(start))
}

// streamResponse copies the upstream SSE stream to the client, flushing per chunk.
func (p *Proxy) streamResponse(w http.ResponseWriter, resp *http.Response) {
	flusher, _ := w.(http.Flusher)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// handleModels serves GET /v1/models in the OpenAI list format.
func (p *Proxy) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET.")
		return
	}
	data := make([]map[string]any, 0, len(knownGLMModels))
	for _, id := range knownGLMModels {
		data = append(data, map[string]any{
			"id": id, "object": "model", "created": 1717200000, "owned_by": "z.ai",
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

func (p *Proxy) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":   "ok",
		"model":    p.cfg.DefaultModel,
		"upstream": p.cfg.ZAIBaseURL,
	})
}

func (p *Proxy) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeOpenAIError(w, http.StatusNotFound, "not_found",
			"Unknown path: "+r.URL.Path+". Use /v1/chat/completions or /v1/models.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"service":     "openai-glm",
		"model":       p.cfg.DefaultModel,
		"endpoints":   []string{"/v1/chat/completions", "/v1/responses", "/v1/models", "/health"},
		"openai_base": "http://localhost:" + p.cfg.Port + "/v1",
	})
}

// --- request transformation ---

// transformRequest rewrites the model and clamps sampling params for z.ai compatibility.
func transformRequest(body []byte, model string, clamp bool) []byte {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	changed := false

	if model != "" {
		if cur, _ := m["model"].(string); cur != model {
			m["model"] = model
			changed = true
		}
	}
	if clamp {
		if v, ok := m["temperature"].(float64); ok {
			if c := clampFloat(v, 0, 1); c != v {
				m["temperature"] = c
				changed = true
			}
		}
		if v, ok := m["top_p"].(float64); ok {
			if c := clampFloat(v, 0.01, 1); c != v {
				m["top_p"] = c
				changed = true
			}
		}
	}

	if !changed {
		return body
	}
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// convertUpstreamError turns z.ai's {code,message} error into OpenAI's {error:{...}} shape.
// If the body is already OpenAI-shaped or unparseable, it is returned unchanged.
func convertUpstreamError(status int, body []byte) []byte {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return body
	}
	if _, ok := raw["error"]; ok {
		return body // already OpenAI-shaped
	}
	msg, _ := raw["message"].(string)
	if strings.TrimSpace(msg) == "" {
		return body
	}

	code, typ := "invalid_request_error", "invalid_request_error"
	switch {
	case status == http.StatusUnauthorized:
		code = "invalid_api_key"
	case status == http.StatusTooManyRequests:
		code, typ = "rate_limit_exceeded", "rate_limit_exceeded"
	case status >= 500:
		code, typ = "upstream_error", "api_error"
	}

	out, err := json.Marshal(openAIErrorResp{Error: openAIError{
		Type: typ, Message: fmt.Sprintf("[z.ai %v] %s", raw["code"], msg), Code: code,
	}})
	if err != nil {
		return body
	}
	return out
}

// doUpstreamAt POSTs a chat-completions body to z.ai at the given base URL with
// the given API key and returns the raw response. The caller closes resp.Body.
func (p *Proxy) doUpstreamAt(ctx context.Context, base, apiKey string, chatBody []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(chatBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return p.client.Do(req)
}

// postChat calls the active upstream endpoint. If the current plan endpoint is
// unavailable for this key (401/403 auth, or 429 "no balance" — which is what a
// Coding Plan key gets on the standard endpoint, and vice-versa), it transparently
// retries the alternate endpoint once. The working endpoint is remembered.
func (p *Proxy) postChat(ctx context.Context, apiKey string, chatBody []byte) (*http.Response, error) {
	b := p.activeBase()
	resp, err := p.doUpstreamAt(ctx, b, apiKey, chatBody)
	if err != nil {
		return nil, err
	}
	if !endpointUnavailable(resp.StatusCode) {
		p.confirmBase(b)
		return resp, nil
	}

	// Wrong plan endpoint for this key. Try the alternate once.
	p.mu.Lock()
	doFallback := !p.confirmed && !p.fallbackDone && p.cfg.AltBaseURL != "" && p.cfg.AltBaseURL != b
	if doFallback {
		p.fallbackDone = true
	}
	p.mu.Unlock()

	if !doFallback {
		return resp, nil
	}

	alt := p.cfg.AltBaseURL
	resp.Body.Close()
	p.debugf("endpoint %s returned %d; retrying on alternate %s", b, resp.StatusCode, alt)
	resp2, err := p.doUpstreamAt(ctx, alt, apiKey, chatBody)
	if err != nil {
		return nil, err
	}
	if !endpointUnavailable(resp2.StatusCode) {
		p.confirmBase(alt)
	} else {
		// Both endpoints failed for this key. Reset the one-shot latch so the
		// next request (possibly with a different, valid key) can still retry.
		p.mu.Lock()
		p.fallbackDone = false
		p.mu.Unlock()
	}
	return resp2, nil
}

// endpointUnavailable reports whether a status code means "this endpoint won't
// work for this key", signalling a plan-endpoint switch is worth trying.
func endpointUnavailable(status int) bool {
	return status == http.StatusUnauthorized || // 401
		status == http.StatusForbidden || // 403
		status == http.StatusTooManyRequests // 429 (incl. "insufficient balance")
}

func (p *Proxy) activeBase() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active
}

func (p *Proxy) confirmBase(b string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active = b
	p.confirmed = true
}

// writeUpstreamError converts z.ai's flat {code,message} error into OpenAI's
// {error:{...}} shape and writes it with the upstream status code.
func writeUpstreamError(w http.ResponseWriter, resp *http.Response) {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	out := convertUpstreamError(resp.StatusCode, body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(out)
}

// --- helpers ---

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return strings.TrimSpace(h)
}

type openAIErrorResp struct {
	Error openAIError `json:"error"`
}

type openAIError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

func writeOpenAIError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(openAIErrorResp{
		Error: openAIError{Type: "invalid_request_error", Message: message, Code: code},
	})
}

func (p *Proxy) debugf(format string, args ...any) {
	if p.cfg.Debug {
		log.Printf("[debug] "+format, args...)
	}
}
