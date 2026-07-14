package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestForwardModeForwardsClientKey: with no ZAI_API_KEY, the client's Bearer
// token is forwarded verbatim to the upstream.
func TestForwardModeForwardsClientKey(t *testing.T) {
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()

	p := &Proxy{cfg: &Config{ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true}, client: ts.Client(), active: ts.URL}

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.2","messages":[]}`))
	req.Header.Set("Authorization", "Bearer my-zai-key-123")
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)

	if rr.Code != 200 {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if gotAuth != "Bearer my-zai-key-123" {
		t.Errorf("upstream Authorization=%q want 'Bearer my-zai-key-123'", gotAuth)
	}
}

// TestForwardModeMissingKey: no env key and no client token -> 401.
func TestForwardModeMissingKey(t *testing.T) {
	p := &Proxy{cfg: &Config{ZAIBaseURL: "http://example.invalid", ForceModel: "glm-5.2"}, client: &http.Client{}, active: "http://example.invalid"}

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.2","messages":[]}`))
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `"code":"missing_api_key"`) {
		t.Errorf("body=%s", rr.Body.String())
	}
}

// TestFixedModeIgnoresClientKey: with ZAI_API_KEY set, the env key is used and
// the client's (different) token is NOT forwarded.
func TestFixedModeIgnoresClientKey(t *testing.T) {
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()

	p := &Proxy{cfg: &Config{ZAIAPIKey: "fixed-secret", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true}, client: ts.Client(), active: ts.URL}

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.2","messages":[]}`))
	req.Header.Set("Authorization", "Bearer whatever-client-sends")
	rr := httptest.NewRecorder()
	p.handleChatCompletions(rr, req)

	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	if gotAuth != "Bearer fixed-secret" {
		t.Errorf("upstream Authorization=%q want fixed-secret", gotAuth)
	}
}
