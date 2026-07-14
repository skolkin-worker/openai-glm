package main

import (
	"encoding/json"
	"testing"
)

func TestResolveModel(t *testing.T) {
	cfg := &Config{
		DefaultModel: "glm-5.2",
		ForceModel:   "",
		ModelMap:     map[string]string{"gpt-4o": "glm-4.5-flash"},
	}
	cases := map[string]string{
		"":           "glm-5.2",
		"auto":       "glm-5.2",
		"gpt-4o":     "glm-4.5-flash",
		"glm-4.6":    "glm-4.6",
		"weird-name": "weird-name",
	}
	for in, want := range cases {
		if got := cfg.resolveModel(in); got != want {
			t.Errorf("resolveModel(%q)=%q want %q", in, got, want)
		}
	}
	cfg.ForceModel = "glm-5.2"
	for _, in := range []string{"", "gpt-4o", "glm-4.6"} {
		if got := cfg.resolveModel(in); got != "glm-5.2" {
			t.Errorf("force: resolveModel(%q)=%q want glm-5.2", in, got)
		}
	}
}

func TestTransformRequestModelAndClamp(t *testing.T) {
	in := []byte(`{"model":"gpt-4o","temperature":2.0,"top_p":0,"messages":[]}`)
	out := transformRequest(in, "glm-5.2", true)

	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if m["model"] != "glm-5.2" {
		t.Errorf("model=%v want glm-5.2", m["model"])
	}
	if m["temperature"] != 1.0 {
		t.Errorf("temperature=%v want 1", m["temperature"])
	}
	if m["top_p"] != 0.01 {
		t.Errorf("top_p=%v want 0.01", m["top_p"])
	}
}

func TestTransformRequestClampDisabled(t *testing.T) {
	in := []byte(`{"model":"x","temperature":1.5}`)
	out := transformRequest(in, "glm-5.2", false)
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	if m["temperature"] != 1.5 {
		t.Errorf("clamp disabled: temperature=%v want 1.5", m["temperature"])
	}
}

func TestTransformRequestNoOpWhenUnchanged(t *testing.T) {
	in := []byte(`{"model":"glm-5.2","temperature":0.5}`)
	if got := transformRequest(in, "glm-5.2", true); string(got) != string(in) {
		t.Errorf("expected body unchanged when no transform needed")
	}
}

func TestConvertUpstreamErrorZaiShape(t *testing.T) {
	body := []byte(`{"code":"1301","message":"temperature range is 0-1"}`)
	out := convertUpstreamError(400, body)
	var r openAIErrorResp
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("not OpenAI-shaped: %v", err)
	}
	if r.Error.Message == "" || r.Error.Type == "" {
		t.Errorf("missing fields: %+v", r)
	}
}

func TestConvertUpstreamErrorAlreadyOpenAI(t *testing.T) {
	body := []byte(`{"error":{"message":"nope","type":"x","code":"y"}}`)
	if got := convertUpstreamError(400, body); string(got) != string(body) {
		t.Errorf("should pass through already-OpenAI errors unchanged")
	}
}

func TestConvertUpstreamErrorUnparseable(t *testing.T) {
	body := []byte(`not json at all`)
	if got := convertUpstreamError(500, body); string(got) != string(body) {
		t.Errorf("should pass through unparseable body unchanged")
	}
}

func TestBearerToken(t *testing.T) {
	r := newReq("Bearer abc123")
	if got := bearerToken(r); got != "abc123" {
		t.Errorf("got %q", got)
	}
	r2 := newReq("bearer XYZ")
	if got := bearerToken(r2); got != "XYZ" {
		t.Errorf("case-insensitive got %q", got)
	}
}
