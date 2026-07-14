package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeUpstream returns a test server that mimics z.ai for a given handler.
func fakeUpstream(h http.HandlerFunc) *httptest.Server {
	return httptest.NewServer(h)
}

func TestResponsesStreamingEndToEnd(t *testing.T) {
	ts := fakeUpstream(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		write := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s); fl.Flush() }
		write(`{"choices":[{"delta":{"content":"Hello"}}]}`)
		write(`{"choices":[{"delta":{"content":" world"}}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`)
		write(`[DONE]`)
	})
	defer ts.Close()

	p := &Proxy{cfg: &Config{ZAIAPIKey: "test", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true}, client: ts.Client(), active: ts.URL}

	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"input":"hi","stream":true}`))
	rr := httptest.NewRecorder()
	p.handleResponses(rr, req)

	body := rr.Body.String()
	for _, want := range []string{
		"event: response.created",
		"event: response.in_progress",
		"event: response.output_item.added",
		"event: response.content_part.added",
		"event: response.output_text.delta",
		`"delta":"Hello"`,
		`"delta":" world"`,
		"event: response.output_text.done",
		"event: response.content_part.done",
		"event: response.output_item.done",
		"event: response.completed",
		`"text":"Hello world"`,
		`"input_tokens":2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q\n--- stream output ---\n%s", want, body)
		}
	}
	if !strings.HasPrefix(body, "event: response.created") {
		t.Error("stream should start with response.created")
	}
}

func TestResponsesNonStreamEndToEnd(t *testing.T) {
	ts := fakeUpstream(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	defer ts.Close()

	p := &Proxy{cfg: &Config{ZAIAPIKey: "test", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true}, client: ts.Client(), active: ts.URL}

	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"input":"hi"}`))
	rr := httptest.NewRecorder()
	p.handleResponses(rr, req)

	if rr.Code != 200 {
		t.Fatalf("status=%d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{
		`"object":"response"`,
		`"status":"completed"`,
		`"type":"output_text"`,
		`"text":"hi"`,
		`"input_tokens":1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q\n--- body ---\n%s", want, body)
		}
	}
}

func TestResponsesUpstreamErrorPassesThrough(t *testing.T) {
	ts := fakeUpstream(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"message":"rate limited","type":"rate_limit_exceeded"}}`)
	})
	defer ts.Close()

	p := &Proxy{cfg: &Config{ZAIAPIKey: "test", ZAIBaseURL: ts.URL, ForceModel: "glm-5.2", ClampParams: true}, client: ts.Client(), active: ts.URL}

	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"input":"hi"}`))
	rr := httptest.NewRecorder()
	p.handleResponses(rr, req)

	if rr.Code != 429 {
		t.Fatalf("status=%d want 429", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `"error"`) {
		t.Errorf("expected OpenAI-shaped error, got %s", rr.Body.String())
	}
}
