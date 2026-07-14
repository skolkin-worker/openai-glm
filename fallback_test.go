package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestPostChatFallback verifies that a 401 on the primary endpoint triggers an
// automatic retry on the alternate endpoint, and that the working endpoint is
// remembered (so subsequent requests don't hit the failing one again).
func TestPostChatFallback(t *testing.T) {
	var standardHits, codingHits int32

	standard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&standardHits, 1)
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"Authentication Failed","type":"invalid_request_error"}}`)
	}))
	defer standard.Close()

	coding := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&codingHits, 1)
		fmt.Fprint(w, `{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer coding.Close()

	p := &Proxy{
		cfg:    &Config{ZAIAPIKey: "k", ZAIBaseURL: standard.URL, AltBaseURL: coding.URL, ForceModel: "glm-5.2", ClampParams: true},
		client: standard.Client(),
		active: standard.URL,
	}

	// First call: primary 401s -> falls back to alternate (200).
	resp, err := p.postChat(context.Background(), "k", []byte(`{"model":"glm-5.2","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("first call status=%d want 200", resp.StatusCode)
	}
	if atomic.LoadInt32(&standardHits) != 1 || atomic.LoadInt32(&codingHits) != 1 {
		t.Errorf("hits: standard=%d coding=%d, want 1/1", standardHits, codingHits)
	}

	// Second call: should go straight to the confirmed (coding) endpoint.
	resp2, err := p.postChat(context.Background(), "k", []byte(`{"model":"glm-5.2","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if atomic.LoadInt32(&standardHits) != 1 || atomic.LoadInt32(&codingHits) != 2 {
		t.Errorf("after confirm: standard=%d coding=%d, want standard=1 (no longer hit)", standardHits, codingHits)
	}
}

// TestPostChatFallbackOn429 mirrors the real-world scenario: a Coding Plan key
// gets HTTP 429 ("insufficient balance") on the standard endpoint and 200 on the
// coding endpoint. The proxy must fall back on 429, not just 401.
func TestPostChatFallbackOn429(t *testing.T) {
	var stdHits, codingHits int32

	standard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&stdHits, 1)
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"code":"1113","message":"Insufficient balance or no resource package. Please recharge."}}`)
	}))
	defer standard.Close()

	coding := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&codingHits, 1)
		fmt.Fprint(w, `{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer coding.Close()

	p := &Proxy{
		cfg:    &Config{ZAIAPIKey: "k", ZAIBaseURL: standard.URL, AltBaseURL: coding.URL, ForceModel: "glm-5.2", ClampParams: true},
		client: standard.Client(),
		active: standard.URL,
	}

	resp, err := p.postChat(context.Background(), "k", []byte(`{"model":"glm-5.2","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d want 200 (coding endpoint after 429 fallback)", resp.StatusCode)
	}
	if atomic.LoadInt32(&stdHits) != 1 || atomic.LoadInt32(&codingHits) != 1 {
		t.Errorf("hits: standard=%d coding=%d, want 1/1", stdHits, codingHits)
	}
	if p.activeBase() != coding.URL {
		t.Errorf("active base should be pinned to coding endpoint")
	}
}

// TestPostChatBothFail: a genuinely invalid key 401s on both endpoints. The
// proxy returns 401 and resets the one-shot fallback latch so that a subsequent
// request (possibly with a different, valid key) can still retry.
func TestPostChatBothFail(t *testing.T) {
	var a, b int32
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&a, 1)
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"Authentication Failed"}}`)
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&b, 1)
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"Authentication Failed"}}`)
	}))
	defer srvB.Close()

	p := &Proxy{cfg: &Config{ZAIAPIKey: "k", ZAIBaseURL: srvA.URL, AltBaseURL: srvB.URL}, client: srvA.Client(), active: srvA.URL}

	resp, err := p.postChat(context.Background(), "k", []byte(`{"model":"glm-5.2","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 401 {
		t.Fatalf("status=%d want 401", resp.StatusCode)
	}
	resp.Body.Close()
	if atomic.LoadInt32(&a) != 1 || atomic.LoadInt32(&b) != 1 {
		t.Errorf("first round: a=%d b=%d want 1/1", a, b)
	}

	// Second request: latch was reset after the double-failure, so the fallback
	// is retried (both endpoints hit again).
	resp2, _ := p.postChat(context.Background(), "k", []byte(`{"model":"glm-5.2","messages":[]}`))
	resp2.Body.Close()
	if atomic.LoadInt32(&a) != 2 || atomic.LoadInt32(&b) != 2 {
		t.Errorf("second round: a=%d b=%d want 2/2 (latch reset after double-failure)", a, b)
	}
}
