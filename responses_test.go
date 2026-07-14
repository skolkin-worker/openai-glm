package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func testProxy() *Proxy {
	return &Proxy{cfg: &Config{
		DefaultModel: "glm-5.2",
		ForceModel:   "glm-5.2",
		ClampParams:  true,
	}}
}

// --- Responses request -> chat completions request ---

func TestResponsesStringInputToChat(t *testing.T) {
	body := []byte(`{"model":"gpt-5","input":"hello","instructions":"be nice","temperature":1.5,"max_output_tokens":100}`)
	out, stream, model, _, err := testProxy().responsesRequestToChat(body)
	if err != nil {
		t.Fatal(err)
	}
	if stream {
		t.Error("expected stream=false")
	}
	if model != "glm-5.2" {
		t.Errorf("model=%q want glm-5.2", model)
	}
	var c map[string]any
	_ = json.Unmarshal(out, &c)

	msgs, _ := c["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages (system+user), got %d", len(msgs))
	}
	first := msgs[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "be nice" {
		t.Errorf("instructions not mapped to system: %v", first)
	}
	second := msgs[1].(map[string]any)
	if second["role"] != "user" || second["content"] != "hello" {
		t.Errorf("input not mapped to user: %v", second)
	}
	if c["temperature"] != 1.0 {
		t.Errorf("temperature=%v want 1 (clamped)", c["temperature"])
	}
	if c["max_tokens"] != float64(100) {
		t.Errorf("max_tokens=%v want 100", c["max_tokens"])
	}
}

func TestResponsesArrayInputAndTools(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"developer","content":"sys"},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},
			{"type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"M\"}"},
			{"type":"function_call_output","call_id":"call_1","output":"sunny"}
		],
		"tools":[{"type":"function","name":"get_weather","description":"d","parameters":{"type":"object"}}],
		"reasoning":{"effort":"medium"},
		"stream":true
	}`)
	out, stream, _, _, err := testProxy().responsesRequestToChat(body)
	if err != nil {
		t.Fatal(err)
	}
	if !stream {
		t.Error("expected stream=true")
	}
	var c map[string]any
	_ = json.Unmarshal(out, &c)

	msgs, _ := c["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(msgs))
	}
	// developer -> system
	if msgs[0].(map[string]any)["role"] != "system" {
		t.Errorf("developer not mapped to system: %v", msgs[0])
	}
	// assistant tool_call
	asst := msgs[2].(map[string]any)
	if asst["role"] != "assistant" {
		t.Errorf("function_call role: %v", asst["role"])
	}
	tcs, _ := asst["tool_calls"].([]any)
	if len(tcs) != 1 {
		t.Fatalf("tool_calls len=%d", len(tcs))
	}
	fn := tcs[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "get_weather" || !strings.Contains(fn["arguments"].(string), "city") {
		t.Errorf("bad tool_call function: %v", fn)
	}
	// tool output
	tool := msgs[3].(map[string]any)
	if tool["role"] != "tool" || tool["tool_call_id"] != "call_1" || tool["content"] != "sunny" {
		t.Errorf("bad function_call_output mapping: %v", tool)
	}
	// reasoning -> thinking + reasoning_effort
	if c["reasoning_effort"] != "medium" {
		t.Errorf("reasoning_effort=%v", c["reasoning_effort"])
	}
	th, _ := c["thinking"].(map[string]any)
	if th["type"] != "enabled" {
		t.Errorf("thinking not enabled: %v", c["thinking"])
	}
	// tools nested
	tools, _ := c["tools"].([]any)
	t0 := tools[0].(map[string]any)
	if t0["type"] != "function" {
		t.Errorf("tool not converted: %v", t0)
	}
	if t0["function"].(map[string]any)["name"] != "get_weather" {
		t.Errorf("tool function name wrong: %v", t0)
	}
}

// --- chat completions response -> Responses response ---

func TestChatResponseToResponsesText(t *testing.T) {
	chat := []byte(`{"model":"glm-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"hi there"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	out := chatResponseToResponses(chat, "glm-5.2", false)
	var r map[string]any
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatal(err)
	}
	if r["object"] != "response" || r["status"] != "completed" {
		t.Errorf("bad envelope: %v", r)
	}
	output, _ := r["output"].([]any)
	if len(output) != 1 {
		t.Fatalf("output len=%d", len(output))
	}
	item := output[0].(map[string]any)
	if item["type"] != "message" {
		t.Errorf("item type=%v", item["type"])
	}
	content, _ := item["content"].([]any)
	txt := content[0].(map[string]any)
	if txt["type"] != "output_text" || txt["text"] != "hi there" {
		t.Errorf("bad output_text: %v", txt)
	}
	usage := r["usage"].(map[string]any)
	if usage["input_tokens"] != float64(3) || usage["output_tokens"] != float64(2) {
		t.Errorf("bad usage: %v", usage)
	}
}

func TestChatResponseToResponsesReasoningAndToolCalls(t *testing.T) {
	chat := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"","reasoning_content":"thinking...","tool_calls":[{"id":"call_9","type":"function","function":{"name":"do","arguments":"{\"x\":1}"}}]},"finish_reason":"tool_calls"}]}`)

	// reasoning NOT requested → reasoning item dropped, only function_call.
	t.Run("no_reasoning", func(t *testing.T) {
		out := chatResponseToResponses(chat, "glm-5.2", false)
		var r map[string]any
		_ = json.Unmarshal(out, &r)
		output, _ := r["output"].([]any)
		if len(output) != 1 {
			t.Fatalf("expected only function_call (no reasoning), got %d items", len(output))
		}
		fc := output[0].(map[string]any)
		if fc["type"] != "function_call" || fc["call_id"] != "call_9" || fc["name"] != "do" {
			t.Errorf("bad function_call item: %v", fc)
		}
		if fc["arguments"] != `{"x":1}` {
			t.Errorf("arguments not stringified: %v", fc["arguments"])
		}
	})

	// reasoning requested → reasoning item + function_call.
	t.Run("with_reasoning", func(t *testing.T) {
		out := chatResponseToResponses(chat, "glm-5.2", true)
		var r map[string]any
		_ = json.Unmarshal(out, &r)
		output, _ := r["output"].([]any)
		if len(output) != 2 {
			t.Fatalf("expected reasoning + function_call items, got %d", len(output))
		}
		if output[0].(map[string]any)["type"] != "reasoning" {
			t.Errorf("first item should be reasoning: %v", output[0])
		}
		fc := output[1].(map[string]any)
		if fc["type"] != "function_call" || fc["call_id"] != "call_9" || fc["name"] != "do" {
			t.Errorf("bad function_call item: %v", fc)
		}
	})
}

// When the model returns BOTH text content AND tool_calls, only function_call
// items should be emitted (no message item). Clients like DBeaver AI inspect
// only the first non-reasoning output item — a message item first would hide
// the function_call from them.
func TestChatResponseTextAndToolCallsDropsMessage(t *testing.T) {
	chat := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"Let me check that.","tool_calls":[{"id":"call_1","type":"function","function":{"name":"do","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	out := chatResponseToResponses(chat, "glm-5.2", false)
	var r map[string]any
	_ = json.Unmarshal(out, &r)
	output, _ := r["output"].([]any)
	if len(output) != 1 {
		t.Fatalf("expected only function_call (text dropped when tool_calls present), got %d items: %v", len(output), output)
	}
	if output[0].(map[string]any)["type"] != "function_call" {
		t.Errorf("expected function_call, got: %v", output[0])
	}
}
