package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// handleResponses implements the OpenAI Responses API (POST /v1/responses) by
// translating to/from z.ai's chat-completions API.
func (p *Proxy) handleResponses(w http.ResponseWriter, r *http.Request) {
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

	chatBody, wantStream, model, reasoningRequested, err := p.responsesRequestToChat(body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "bad_request", "Invalid Responses request: "+err.Error())
		return
	}

	if p.cfg.Debug {
		p.dumpBody("responses_req_in.json", body)
		p.dumpBody("responses_req_chat.json", chatBody)
	}
	p.debugf("-> responses stream=%v resolved=%q bytes=%d", wantStream, model, len(chatBody))

	apiKey, ok := p.upstreamKeyFor(w, r)
	if !ok {
		return
	}

	resp, err := p.postChat(r.Context(), apiKey, chatBody)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream_error", "Failed to reach z.ai: "+err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeUpstreamError(w, resp)
		log.Printf("resp  model=%q stream=%v -> %d (error) %s", model, wantStream, resp.StatusCode, time.Since(start))
		return
	}

	if wantStream {
		p.streamResponses(w, resp, model, reasoningRequested)
		log.Printf("resp  model=%q stream=true -> %d %s", model, resp.StatusCode, time.Since(start))
		return
	}

	chatResp, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if p.cfg.Debug {
		p.dumpBody("responses_resp_upstream.json", chatResp)
	}
	out := chatResponseToResponses(chatResp, model, reasoningRequested)
	if p.cfg.Debug {
		p.dumpBody("responses_resp_out.json", out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	log.Printf("resp  model=%q stream=false -> %d %s", model, resp.StatusCode, time.Since(start))
}

// ---------------- request translation: Responses -> chat completions ----------------

// responsesRequestToChat converts an OpenAI Responses request body into a
// z.ai chat-completions request body.
func (p *Proxy) responsesRequestToChat(body []byte) (chatBody []byte, wantStream bool, model string, reasoningRequested bool, err error) {
	var req struct {
		Model           string            `json:"model"`
		Input           json.RawMessage   `json:"input"`
		Instructions    string            `json:"instructions"`
		Temperature     *float64          `json:"temperature"`
		TopP            *float64          `json:"top_p"`
		MaxOutputTokens *int              `json:"max_output_tokens"`
		Stream          bool              `json:"stream"`
		Tools           []json.RawMessage `json:"tools"`
		ToolChoice      any               `json:"tool_choice"`
		Reasoning       *struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Text *struct {
			Format json.RawMessage `json:"format"`
		} `json:"text"`
	}
	if err = json.Unmarshal(body, &req); err != nil {
		return nil, false, "", false, err
	}

	msgs, err := inputToMessages(req.Input)
	if err != nil {
		return nil, false, "", false, err
	}

	if strings.TrimSpace(req.Instructions) != "" {
		msgs = append([]map[string]any{{"role": "system", "content": req.Instructions}}, msgs...)
	}

	chat := map[string]any{"messages": msgs, "stream": req.Stream}
	if req.Temperature != nil {
		chat["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		chat["top_p"] = *req.TopP
	}
	if req.MaxOutputTokens != nil {
		chat["max_tokens"] = *req.MaxOutputTokens
	}
	if len(req.Tools) > 0 {
		chat["tools"] = responsesToolsToChatTools(req.Tools)
	}
	if req.ToolChoice != nil {
		chat["tool_choice"] = req.ToolChoice
	}
	if req.Reasoning != nil && req.Reasoning.Effort != "" {
		reasoningRequested = true
		chat["thinking"] = map[string]any{"type": "enabled"}
		chat["reasoning_effort"] = req.Reasoning.Effort
	}
	if req.Text != nil && len(req.Text.Format) > 0 {
		var f map[string]any
		if json.Unmarshal(req.Text.Format, &f) == nil && f["type"] == "json_object" {
			chat["response_format"] = map[string]any{"type": "json_object"}
		}
	}

	buf, err := json.Marshal(chat)
	if err != nil {
		return nil, false, "", false, err
	}
	resolved := p.cfg.resolveModel(req.Model)
	buf = transformRequest(buf, resolved, p.cfg.ClampParams)
	return buf, req.Stream, resolved, reasoningRequested, nil
}

// inputToMessages turns the Responses `input` field (string or item array)
// into chat-completions messages.
func inputToMessages(input json.RawMessage) ([]map[string]any, error) {
	var s string
	if json.Unmarshal(input, &s) == nil {
		return []map[string]any{{"role": "user", "content": s}}, nil
	}

	var arr []map[string]any
	if json.Unmarshal(input, &arr) != nil {
		return nil, fmt.Errorf("`input` must be a string or an array of items")
	}

	msgs := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		typ, _ := item["type"].(string)
		switch typ {
		case "function_call":
			msgs = append(msgs, map[string]any{
				"role":    "assistant",
				"content": nil,
				"tool_calls": []map[string]any{{
					"id":   item["call_id"],
					"type": "function",
					"function": map[string]any{
						"name":      item["name"],
						"arguments": argsToString(item["arguments"]),
					},
				}},
			})
		case "function_call_output":
			msgs = append(msgs, map[string]any{
				"role":         "tool",
				"tool_call_id": item["call_id"],
				"content":      argsToString(item["output"]),
			})
		default: // "message" or unspecified
			role, _ := item["role"].(string)
			switch role {
			case "developer":
				role = "system"
			case "":
				role = "user"
			}
			msgs = append(msgs, map[string]any{
				"role":    role,
				"content": responsesContentToChatContent(item["content"]),
			})
		}
	}
	return msgs, nil
}

// responsesContentToChatContent maps Responses message content to chat-completions content.
func responsesContentToChatContent(c any) any {
	switch v := c.(type) {
	case string:
		return v
	case nil:
		return nil
	case []any:
		parts := []map[string]any{}
		for _, it := range v {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			switch m["type"] {
			case "input_text", "output_text":
				parts = append(parts, map[string]any{"type": "text", "text": m["text"]})
			case "input_image":
				url := ""
				switch iu := m["image_url"].(type) {
				case string:
					url = iu
				case map[string]any:
					url, _ = iu["url"].(string)
				}
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
			default:
				parts = append(parts, m)
			}
		}
		return parts
	default:
		return c
	}
}

// responsesToolsToChatTools converts Responses tool defs (function fields at top
// level) into chat-completions tool defs (function fields nested under `function`).
func responsesToolsToChatTools(tools []json.RawMessage) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, raw := range tools {
		var t map[string]any
		if json.Unmarshal(raw, &t) != nil {
			continue
		}
		if t["type"] == "function" {
			fn := map[string]any{"name": t["name"]}
			if d, ok := t["description"]; ok {
				fn["description"] = d
			}
			if pp, ok := t["parameters"]; ok {
				fn["parameters"] = pp
			}
			out = append(out, map[string]any{"type": "function", "function": fn})
			continue
		}
		out = append(out, t) // web_search / retrieval: pass through for z.ai
	}
	return out
}

// ---------------- response translation: chat completions -> Responses ----------------

// chatResponseToResponses converts a z.ai chat-completion response body into an
// OpenAI Responses API response body.
func chatResponseToResponses(chatBody []byte, model string, reasoningRequested bool) []byte {
	var cr struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role             string           `json:"role"`
				Content          string           `json:"content"`
				ReasoningContent string           `json:"reasoning_content"`
				ToolCalls        []map[string]any `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage map[string]any `json:"usage"`
	}
	if json.Unmarshal(chatBody, &cr) != nil {
		return chatBody
	}

	output := []map[string]any{}
	if len(cr.Choices) == 0 {
		// nothing usable; return a minimal completed response
	} else {
		msg := cr.Choices[0].Message
		if reasoningRequested && strings.TrimSpace(msg.ReasoningContent) != "" {
			output = append(output, map[string]any{
				"id":      "rs_" + randID(),
				"type":    "reasoning",
				"summary": []map[string]any{{"type": "summary_text", "text": msg.ReasoningContent}},
			})
		}
		// When tool calls are present, emit ONLY function_call items (no message
		// item). Some clients (e.g. DBeaver AI) inspect only the first non-reasoning
		// output item: if it's a message they treat the response as text-only and
		// never look at subsequent function_call items. Emitting the message first
		// therefore silently breaks tool execution for those clients.
		if len(msg.ToolCalls) == 0 {
			msgItem := map[string]any{
				"id":     "msg_" + randID(),
				"type":   "message",
				"status": "completed",
				"role":   "assistant",
				"content": []map[string]any{{
					"type":        "output_text",
					"text":        msg.Content,
					"annotations": []any{},
				}},
			}
			output = append(output, msgItem)
		}
		for _, tc := range msg.ToolCalls {
			fn, _ := tc["function"].(map[string]any)
			output = append(output, map[string]any{
				"id":        "fc_" + randID(),
				"type":      "function_call",
				"status":    "completed",
				"call_id":   tc["id"],
				"name":      fn["name"],
				"arguments": argsToString(fn["arguments"]),
			})
		}
	}

	respModel := cr.Model
	if respModel == "" {
		respModel = model
	}

	out := map[string]any{
		"id":                  "resp_" + randID(),
		"object":              "response",
		"created_at":          time.Now().Unix(),
		"status":              "completed",
		"model":               respModel,
		"output":              output,
		"parallel_tool_calls": false,
		"tool_choice":         "auto",
		"tools":               []any{},
		"reasoning":           nil,
		"metadata":            map[string]any{},
		"usage":               mapUsage(cr.Usage),
	}
	b, _ := json.Marshal(out)
	return b
}

func mapUsage(u map[string]any) map[string]any {
	if u == nil {
		return map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}
	}
	return map[string]any{
		"input_tokens":  u["prompt_tokens"],
		"output_tokens": u["completion_tokens"],
		"total_tokens":  u["total_tokens"],
	}
}

// ---------------- streaming: chat-completions SSE -> Responses SSE ----------------

// streamResponses consumes a z.ai chat-completion SSE stream and re-emits it as
// OpenAI Responses-API streaming events.
func (p *Proxy) streamResponses(w http.ResponseWriter, resp *http.Response, model string, reasoningRequested bool) {
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	emit := func(typ string, payload map[string]any) {
		payload["type"] = typ
		b, _ := json.Marshal(payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ, b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	respID := "resp_" + randID()
	msgID := "msg_" + randID()
	now := time.Now().Unix()

	base := func(status string, output any) map[string]any {
		return map[string]any{
			"id":                  respID,
			"object":              "response",
			"created_at":          now,
			"status":              status,
			"model":               model,
			"output":              output,
			"parallel_tool_calls": false,
			"tool_choice":         "auto",
			"tools":               []any{},
			"reasoning":           nil,
			"metadata":            map[string]any{},
		}
	}

	emit("response.created", map[string]any{"response": base("in_progress", []any{})})
	emit("response.in_progress", map[string]any{"response": base("in_progress", []any{})})

	var text strings.Builder
	msgStarted := false
	var usage map[string]any

	type tcAcc struct {
		id, name string
		args     strings.Builder
	}
	toolCalls := map[int]*tcAcc{}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			if payload == "[DONE]" {
				break
			}
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						Id       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage map[string]any `json:"usage"`
		}
		if json.Unmarshal([]byte(payload), &chunk) != nil {
			continue
		}
		if len(chunk.Choices) > 0 {
			d := chunk.Choices[0].Delta
			if d.Content != "" {
				if !msgStarted {
					msgStarted = true
					emit("response.output_item.added", map[string]any{
						"output_index": 0,
						"item": map[string]any{
							"id": msgID, "type": "message", "status": "in_progress",
							"role": "assistant", "content": []any{},
						},
					})
					emit("response.content_part.added", map[string]any{
						"item_id": msgID, "output_index": 0, "content_index": 0,
						"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
					})
				}
				text.WriteString(d.Content)
				emit("response.output_text.delta", map[string]any{
					"item_id": msgID, "output_index": 0, "content_index": 0, "delta": d.Content,
				})
			}
			for _, tc := range d.ToolCalls {
				acc, ok := toolCalls[tc.Index]
				if !ok {
					acc = &tcAcc{}
					toolCalls[tc.Index] = acc
				}
				if tc.Id != "" {
					acc.id = tc.Id
				}
				if tc.Function.Name != "" {
					acc.name = tc.Function.Name
				}
				acc.args.WriteString(tc.Function.Arguments)
			}
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}

	out := []any{}
	if msgStarted {
		full := text.String()
		emit("response.output_text.done", map[string]any{"item_id": msgID, "output_index": 0, "content_index": 0, "text": full})
		emit("response.content_part.done", map[string]any{
			"item_id": msgID, "output_index": 0, "content_index": 0,
			"part": map[string]any{"type": "output_text", "text": full, "annotations": []any{}},
		})
		msgItem := map[string]any{
			"id":      msgID,
			"type":    "message",
			"status":  "completed",
			"role":    "assistant",
			"content": []map[string]any{{"type": "output_text", "text": full, "annotations": []any{}}},
		}
		emit("response.output_item.done", map[string]any{"output_index": 0, "item": msgItem})
		out = append(out, msgItem)
	}

	idxs := make([]int, 0, len(toolCalls))
	for k := range toolCalls {
		idxs = append(idxs, k)
	}
	sort.Ints(idxs)
	outIndex := 0
	if msgStarted {
		outIndex = 1
	}
	for _, idx := range idxs {
		acc := toolCalls[idx]
		fcItem := map[string]any{
			"id": "fc_" + randID(), "type": "function_call", "status": "completed",
			"call_id": acc.id, "name": acc.name, "arguments": acc.args.String(),
		}
		emit("response.output_item.added", map[string]any{"output_index": outIndex, "item": fcItem})
		emit("response.output_item.done", map[string]any{"output_index": outIndex, "item": fcItem})
		out = append(out, fcItem)
		outIndex++
	}

	completed := base("completed", out)
	completed["usage"] = mapUsage(usage)
	emit("response.completed", map[string]any{"response": completed})
}

// ---------------- small helpers ----------------

// dumpBody writes a debug payload to os.TempDir()/glm-proxy-<name> for diagnosis.
func (p *Proxy) dumpBody(name string, b []byte) {
	path := filepath.Join(os.TempDir(), "glm-proxy-"+name)
	_ = os.WriteFile(path, b, 0o644)
	log.Printf("[debug] dumped %d bytes -> %s", len(b), path)
}

func argsToString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

func randID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
