package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---------------- handlers: models / health / root ----------------

func TestHandleModelsGet(t *testing.T) {
	p := &Proxy{cfg: &Config{}}
	rr := httptest.NewRecorder()
	p.handleModels(rr, httptest.NewRequest("GET", "/v1/models", nil))

	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	var res struct {
		Object string `json:"object"`
		Data   []struct {
			ID     string `json:"id"`
			Object string `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Object != "list" || len(res.Data) != len(knownGLMModels) {
		t.Fatalf("bad models response: %+v", res)
	}
	if res.Data[0].Object != "model" {
		t.Errorf("model object type=%q want model", res.Data[0].Object)
	}
}

func TestHandleModelsMethodNotAllowed(t *testing.T) {
	p := &Proxy{cfg: &Config{}}
	rr := httptest.NewRecorder()
	p.handleModels(rr, httptest.NewRequest("POST", "/v1/models", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status=%d want 405", rr.Code)
	}
}

func TestHandleHealth(t *testing.T) {
	p := &Proxy{cfg: &Config{DefaultModel: "glm-5.2", ZAIBaseURL: "http://up"}}
	rr := httptest.NewRecorder()
	p.handleHealth(rr, httptest.NewRequest("GET", "/health", nil))
	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	var m map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &m)
	if m["status"] != "ok" || m["model"] != "glm-5.2" || m["upstream"] != "http://up" {
		t.Errorf("bad health body: %s", rr.Body.String())
	}
}

func TestHandleRoot(t *testing.T) {
	p := &Proxy{cfg: &Config{DefaultModel: "glm-5.2", Port: "8787"}}
	rr := httptest.NewRecorder()
	p.handleRoot(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `"service":"openai-glm"`) {
		t.Errorf("root should advertise openai-glm: %s", rr.Body.String())
	}
}

func TestHandleRootUnknownPath(t *testing.T) {
	p := &Proxy{cfg: &Config{}}
	rr := httptest.NewRecorder()
	p.handleRoot(rr, httptest.NewRequest("GET", "/nope", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404", rr.Code)
	}
}

// ---------------- NewProxy ----------------

func TestNewProxy(t *testing.T) {
	cfg := &Config{ZAIBaseURL: "http://x", HTTPTimeout: 3 * time.Second}
	p := NewProxy(cfg)
	if p.cfg != cfg || p.active != "http://x" || p.client == nil {
		t.Errorf("NewProxy not initialised: %+v", p)
	}
}

// ---------------- gated auth ----------------

func TestGatedModeWrongKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("upstream must not be hit in gated-fail case")
	}))
	defer ts.Close()

	p := &Proxy{
		cfg:    &Config{ProxyAPIKey: "secret", ZAIAPIKey: "k", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2"},
		client: ts.Client(), active: ts.URL,
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.2"}`))
	req.Header.Set("Authorization", "Bearer wrong")
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `"code":"invalid_api_key"`) {
		t.Errorf("expected invalid_api_key error: %s", rr.Body.String())
	}
}

func TestGatedModeMissingUpstreamKey(t *testing.T) {
	// PROXY_API_KEY set but ZAI_API_KEY missing -> 500 config_error.
	p := &Proxy{cfg: &Config{ProxyAPIKey: "secret", ZAIBaseURL: "http://x"}}
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d want 500", rr.Code)
	}
}

func TestGatedModeUsesUpstreamKey(t *testing.T) {
	var got string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()

	p := &Proxy{
		cfg:    &Config{ProxyAPIKey: "gate", ZAIAPIKey: "real-zai-key", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true},
		client: ts.Client(), active: ts.URL,
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.2"}`))
	req.Header.Set("Authorization", "Bearer gate")
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)
	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	if got != "Bearer real-zai-key" {
		t.Errorf("gated upstream key=%q want real-zai-key", got)
	}
}

// ---------------- chat completions end-to-end ----------------

func TestChatCompletionsNonStreamEndToEnd(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "glm-5.2" {
			t.Errorf("upstream model=%v want glm-5.2", body["model"])
		}
		_, _ = w.Write([]byte(`{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()

	p := &Proxy{
		cfg:    &Config{ZAIAPIKey: "k", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true},
		client: ts.Client(), active: ts.URL,
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","temperature":2,"messages":[]}`))
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)
	if rr.Code != 200 {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"content":"hi"`) {
		t.Errorf("bad body: %s", rr.Body.String())
	}
}

func TestChatCompletionsStreamEndToEnd(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		write := func(s string) { _, _ = io.WriteString(w, "data: "+s+"\n\n"); fl.Flush() }
		write(`{"choices":[{"delta":{"content":"A"}}]}`)
		write(`{"choices":[{"delta":{"content":"B"}}]}`)
		write(`[DONE]`)
	}))
	defer ts.Close()

	p := &Proxy{
		cfg:    &Config{ZAIAPIKey: "k", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true},
		client: ts.Client(), active: ts.URL,
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":true,"messages":[]}`))
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)
	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("content-type=%q", ct)
	}
	if !strings.Contains(rr.Body.String(), `"content":"A"`) {
		t.Errorf("stream body missing chunk A: %s", rr.Body.String())
	}
}

func TestChatCompletionsMethodNotAllowed(t *testing.T) {
	p := &Proxy{cfg: &Config{}}
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, httptest.NewRequest("GET", "/v1/chat/completions", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status=%d want 405", rr.Code)
	}
}

func TestChatCompletionsUpstreamErrorConverted(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"1301","message":"Authentication Failed"}`))
	}))
	defer ts.Close()

	p := &Proxy{cfg: &Config{ZAIAPIKey: "k", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2"}, client: ts.Client(), active: ts.URL}
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.2"}`))
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `"error"`) {
		t.Errorf("expected OpenAI-shaped error: %s", rr.Body.String())
	}
}

// ---------------- config / env helpers ----------------

func TestParseModelMap(t *testing.T) {
	if got := parseModelMap(""); len(got) != 0 {
		t.Errorf("empty -> empty map, got %v", got)
	}
	jsonMap := parseModelMap(`{"gpt-4o":"glm-5.2","gpt-4o-mini":"glm-4.5-flash"}`)
	if jsonMap["gpt-4o"] != "glm-5.2" {
		t.Errorf("json parse wrong: %v", jsonMap)
	}
	kv := parseModelMap("gpt-4o=glm-5.2, gpt-4 = glm-4.6")
	if kv["gpt-4o"] != "glm-5.2" || kv["gpt-4"] != "glm-4.6" {
		t.Errorf("kv parse wrong: %v", kv)
	}
	if got := parseModelMap("not a map at all"); len(got) != 0 {
		t.Errorf("unparseable -> empty map, got %v", got)
	}
}

func TestEnvHelpers(t *testing.T) {
	t.Setenv("TST_STR", "v")
	if got := envOr("TST_STR", "def"); got != "v" {
		t.Errorf("envOr set=%q", got)
	}
	if got := envOr("TST_MISSING", "def"); got != "def" {
		t.Errorf("envOr missing=%q", got)
	}

	cases := map[string]bool{
		"1": true, "true": true, "True": true, "yes": true, "on": true,
		"0": false, "false": false, "no": false, "whatever": false,
	}
	for in, want := range cases {
		t.Setenv("TST_BOOL", in)
		if got := envBoolOr("TST_BOOL", true); got != want {
			t.Errorf("envBoolOr(%q)=%v want %v", in, got, want)
		}
	}
	t.Setenv("TST_BOOL_MISSING", "")
	if got := envBoolOr("TST_BOOL_MISSING", true); !got {
		t.Errorf("envBoolOr default not returned")
	}

	t.Setenv("TST_DUR", "5s")
	if got := envDurationOr("TST_DUR", 0); got != 5*time.Second {
		t.Errorf("envDurationOr=%v", got)
	}
	t.Setenv("TST_DUR_BAD", "nope")
	if got := envDurationOr("TST_DUR_BAD", 9*time.Second); got != 9*time.Second {
		t.Errorf("envDurationOr invalid -> default expected, got %v", got)
	}
}

func TestLoadConfig(t *testing.T) {
	t.Setenv("ZAI_API_KEY", "key123")
	t.Setenv("PORT", "9999")
	t.Setenv("DEFAULT_MODEL", "glm-4.6")
	t.Setenv("FORCE_MODEL", "glm-5.2")
	t.Setenv("MODEL_MAP", `{"gpt-4o":"glm-5.2"}`)
	t.Setenv("CLAMP_PARAMS", "false")
	t.Setenv("DEBUG", "true")
	t.Setenv("HTTP_TIMEOUT", "10s")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ZAIAPIKey != "key123" || cfg.Port != "9999" || cfg.DefaultModel != "glm-4.6" {
		t.Errorf("basic fields wrong: %+v", cfg)
	}
	if cfg.ForceModel != "glm-5.2" || cfg.ModelMap["gpt-4o"] != "glm-5.2" {
		t.Errorf("model config wrong: %+v", cfg)
	}
	if cfg.ClampParams || !cfg.Debug {
		t.Errorf("bool flags wrong: clamp=%v debug=%v", cfg.ClampParams, cfg.Debug)
	}
	if cfg.HTTPTimeout != 10*time.Second {
		t.Errorf("timeout=%v", cfg.HTTPTimeout)
	}
	// default base + auto-paired fallback
	if cfg.ZAIBaseURL != planStandard || cfg.AltBaseURL != planCoding {
		t.Errorf("auto-fallback pairing wrong: base=%q alt=%q", cfg.ZAIBaseURL, cfg.AltBaseURL)
	}
}

func TestLoadConfigCustomBaseDisablesFallback(t *testing.T) {
	t.Setenv("ZAI_BASE_URL", "https://example.com/v4")
	t.Setenv("ZAI_API_KEY", "k")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AltBaseURL != "" {
		t.Errorf("custom base must disable auto-fallback, got alt=%q", cfg.AltBaseURL)
	}
}

func TestLoadConfigCodingPlanPairing(t *testing.T) {
	t.Setenv("ZAI_BASE_URL", planCoding)
	t.Setenv("ZAI_API_KEY", "k")
	cfg, _ := loadConfig()
	if cfg.AltBaseURL != planStandard {
		t.Errorf("coding base should pair with standard, got alt=%q", cfg.AltBaseURL)
	}
}

// ---------------- responses content mapping edge cases ----------------

func TestResponsesContentImageURL(t *testing.T) {
	out := responsesContentToChatContent([]any{
		map[string]any{"type": "input_image", "image_url": map[string]any{"url": "http://img"}},
	})
	parts, ok := out.([]map[string]any)
	if !ok || len(parts) != 1 {
		t.Fatalf("expected 1 part, got %v", out)
	}
	if parts[0]["type"] != "image_url" {
		t.Errorf("image part type=%v", parts[0]["type"])
	}
}

func TestArgsToStringNil(t *testing.T) {
	if got := argsToString(nil); got != "" {
		t.Errorf("nil args should be empty, got %q", got)
	}
	if got := argsToString(map[string]any{"x": 1}); got != `{"x":1}` {
		t.Errorf("object args not stringified: %q", got)
	}
}
