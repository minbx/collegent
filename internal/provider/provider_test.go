package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
)

// sseServer replays one canned SSE body per request and records request
// bodies and headers.
type sseServer struct {
	mu      sync.Mutex
	bodies  []map[string]any
	headers []http.Header
	replies []string
}

func (s *sseServer) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body is not JSON: %s", raw)
		}
		s.mu.Lock()
		n := len(s.bodies)
		s.bodies = append(s.bodies, body)
		s.headers = append(s.headers, r.Header.Clone())
		s.mu.Unlock()
		if n >= len(s.replies) {
			t.Errorf("unexpected request #%d", n+1)
			http.Error(w, "no more replies", 500)
			return
		}
		if rest, ok := strings.CutPrefix(s.replies[n], "HTTP422 "); ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, rest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, s.replies[n])
	}
}

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		var probe struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(e), &probe)
		if probe.Type != "" {
			fmt.Fprintf(&b, "event: %s\n", probe.Type)
		}
		fmt.Fprintf(&b, "data: %s\n\n", e)
	}
	return b.String()
}

var testTools = []ToolSpec{{
	Name: "web_search", Description: "search",
	Schema: map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}, "required": []string{"query"}},
}}

func collect(t *testing.T, s Session) (*Turn, string, string) {
	t.Helper()
	var text, thinking strings.Builder
	turn, err := s.Next(context.Background(), func(d Delta) {
		if d.Kind == core.DeltaText {
			text.WriteString(d.Text)
		} else {
			thinking.WriteString(d.Text)
		}
	})
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	return turn, text.String(), thinking.String()
}

func TestAnthropicToolLoop(t *testing.T) {
	srv := &sseServer{replies: []string{
		sse(
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":4,"cache_creation_input_tokens":2}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig123"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Searching"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"web_search","input":{}}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"query\":"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"x\"}"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":20}}`,
			`{"type":"message_stop"}`,
		),
		sse(
			`{"type":"message_start","message":{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":30,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Done."}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`,
		),
	}}
	hs := httptest.NewServer(srv.handler(t))
	defer hs.Close()

	ep := config.Endpoint{ID: "claude", Protocol: config.ProtoAnthropic, BaseURL: hs.URL, APIKey: "k", FirstParty: true, RefusalFallback: true}
	s, err := New(ep, SessionConfig{Model: config.Model{ID: "claude-opus-5-5", Effort: "high"}, System: "sys", Tools: testTools})
	if err != nil {
		t.Fatal(err)
	}
	s.AddUserText("hello")
	turn, text, thinking := collect(t, s)

	if text != "Searching" || thinking != "plan" || turn.Text != "Searching" || turn.Thinking != "plan" {
		t.Fatalf("text/thinking mismatch: %q %q %+v", text, thinking, turn)
	}
	if turn.Stop != core.StopToolUse || len(turn.ToolCalls) != 1 {
		t.Fatalf("expected one tool call, got %+v", turn)
	}
	if tc := turn.ToolCalls[0]; tc.ID != "toolu_1" || tc.Name != "web_search" || string(tc.Input) != `{"query":"x"}` {
		t.Fatalf("tool call mismatch: %+v (%s)", tc, tc.Input)
	}
	if turn.Usage.InputTokens != 10 || turn.Usage.OutputTokens != 20 || turn.Usage.CacheReadTokens != 4 || turn.Usage.CacheWriteTokens != 2 {
		t.Fatalf("usage mismatch: %+v", turn.Usage)
	}

	req := srv.bodies[0]
	if th, _ := req["thinking"].(map[string]any); th["type"] != "adaptive" || th["display"] != "summarized" {
		t.Errorf("thinking param: %v", req["thinking"])
	}
	if oc, _ := req["output_config"].(map[string]any); oc["effort"] != "high" {
		t.Errorf("effort param: %v", req["output_config"])
	}
	if req["fallbacks"] != "default" || !strings.Contains(srv.headers[0].Get("anthropic-beta"), "server-side-fallback-2026-07-01") {
		t.Errorf("fallbacks not enabled: %v / %q", req["fallbacks"], srv.headers[0].Get("anthropic-beta"))
	}
	if _, ok := req["cache_control"]; !ok {
		t.Errorf("cache_control missing")
	}
	if _, ok := req["temperature"]; ok {
		t.Errorf("temperature must not be sent")
	}

	// History survives a save/restore round trip byte for byte (thinking
	// signature included), as used when a conversation resumes after restart.
	restored, _ := New(ep, SessionConfig{Model: config.Model{ID: "claude-opus-5-5"}})
	if err := restored.Restore(s.History()); err != nil {
		t.Fatal(err)
	}
	if a, b := string(s.History()), string(restored.History()); a != b {
		t.Fatalf("restore mismatch:\n%s\n%s", a, b)
	}
	if !strings.Contains(string(restored.History()), "sig123") {
		t.Fatal("thinking signature lost")
	}

	s.AddToolResults([]ToolResult{{CallID: "toolu_1", Content: `{"results":[]}`}})
	turn, _, _ = collect(t, s)
	if turn.Stop != core.StopEndTurn || turn.Text != "Done." {
		t.Fatalf("second turn: %+v", turn)
	}

	// The assistant turn must be replayed verbatim, thinking signature included,
	// followed by the tool result in a user message.
	msgs := srv.bodies[1]["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(msgs))
	}
	asst := msgs[1].(map[string]any)["content"].([]any)
	first := asst[0].(map[string]any)
	if first["type"] != "thinking" || first["signature"] != "sig123" || first["thinking"] != "plan" {
		t.Errorf("thinking block not preserved: %v", first)
	}
	tr := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if tr["type"] != "tool_result" || tr["tool_use_id"] != "toolu_1" {
		t.Errorf("tool_result mismatch: %v", tr)
	}
}

func TestAnthropicThirdPartyOmitsFirstPartyParams(t *testing.T) {
	srv := &sseServer{replies: []string{sse(
		`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	)}}
	hs := httptest.NewServer(srv.handler(t))
	defer hs.Close()
	ep := config.Endpoint{ID: "gw", Protocol: config.ProtoAnthropic, BaseURL: hs.URL, APIKey: "k", RefusalFallback: true, SessionHeader: "x-opencode-session"}
	s, _ := New(ep, SessionConfig{Model: config.Model{ID: "x"}, SessionID: "r/leader"})
	s.AddUserText("hi")
	collect(t, s)
	if h := srv.headers[0]; h.Get("x-opencode-session") != "r/leader" || h.Get("User-Agent") != UserAgent {
		t.Errorf("headers: session=%q ua=%q", h.Get("x-opencode-session"), h.Get("User-Agent"))
	}
	for _, k := range []string{"thinking", "cache_control", "fallbacks", "output_config"} {
		if _, ok := srv.bodies[0][k]; ok {
			t.Errorf("%s must not be sent to third-party endpoints", k)
		}
	}
}

func TestOpenAIChatToolLoop(t *testing.T) {
	chunk := func(s string) string {
		return `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m",` + s + `}`
	}
	srv := &sseServer{replies: []string{
		sse(
			chunk(`"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"think"},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"web_search","arguments":"{\"query\":"}}]},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]`),
			chunk(`"choices":[],"usage":{"prompt_tokens":50,"completion_tokens":10,"total_tokens":60,"prompt_tokens_details":{"cached_tokens":20}}`),
			`[DONE]`,
		),
		sse(
			chunk(`"choices":[{"index":0,"delta":{"content":"Final"},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]`),
			`[DONE]`,
		),
	}}
	hs := httptest.NewServer(srv.handler(t))
	defer hs.Close()

	ep := config.Endpoint{ID: "ds", Protocol: config.ProtoOpenAIChat, BaseURL: hs.URL, APIKey: "k", SessionHeader: "x-opencode-session"}
	s, err := New(ep, SessionConfig{
		Model: config.Model{ID: "deepseek-chat", ReasoningField: "reasoning_content"}, System: "sys", Tools: testTools, SessionID: "run-1/member-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	s.AddUserText("hello")
	turn, text, thinking := collect(t, s)
	if text != "Hi" || thinking != "think" {
		t.Fatalf("deltas: %q %q", text, thinking)
	}
	if turn.Stop != core.StopToolUse || len(turn.ToolCalls) != 1 || string(turn.ToolCalls[0].Input) != `{"query":"x"}` || turn.ToolCalls[0].ID != "call_a" {
		t.Fatalf("turn: %+v", turn)
	}
	if turn.Usage.InputTokens != 30 || turn.Usage.CacheReadTokens != 20 || turn.Usage.OutputTokens != 10 {
		t.Fatalf("usage: %+v", turn.Usage)
	}
	if h := srv.headers[0]; h.Get("x-opencode-session") != "run-1/member-1" || h.Get("User-Agent") != UserAgent {
		t.Errorf("headers: session=%q ua=%q", h.Get("x-opencode-session"), h.Get("User-Agent"))
	}
	if so, _ := srv.bodies[0]["stream_options"].(map[string]any); so["include_usage"] != true {
		t.Errorf("stream_options: %v", srv.bodies[0]["stream_options"])
	}

	restored, _ := New(ep, SessionConfig{Model: config.Model{ID: "deepseek-chat", ReasoningField: "reasoning_content"}, System: "sys"})
	if err := restored.Restore(s.History()); err != nil {
		t.Fatal(err)
	}
	if a, b := string(s.History()), string(restored.History()); a != b {
		t.Fatalf("restore mismatch:\n%s\n%s", a, b)
	}

	s.AddToolResults([]ToolResult{{CallID: "call_a", Content: "boom", IsError: true}})
	turn, _, _ = collect(t, s)
	if turn.Text != "Final" || turn.Stop != core.StopEndTurn {
		t.Fatalf("second turn: %+v", turn)
	}
	msgs := srv.bodies[1]["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("expected system,user,assistant,tool; got %d", len(msgs))
	}
	asst := msgs[2].(map[string]any)
	calls := asst["tool_calls"].([]any)
	fn := calls[0].(map[string]any)["function"].(map[string]any)
	if asst["reasoning_content"] != "think" {
		t.Errorf("reasoning must be passed back when reasoning_field is set: %v", asst)
	}
	if asst["role"] != "assistant" || calls[0].(map[string]any)["id"] != "call_a" || fn["arguments"] != `{"query":"x"}` {
		t.Errorf("assistant replay: %v", asst)
	}
	tool := msgs[3].(map[string]any)
	if tool["role"] != "tool" || tool["tool_call_id"] != "call_a" || !strings.HasPrefix(tool["content"].(string), "ERROR:") {
		t.Errorf("tool message: %v", tool)
	}
}

// Mistral: reasoning models stream content as lists of thinking/text
// chunks, which must be replayed; servers that reject stream_options get
// the request again without it.
func TestOpenAIChatMistralChunks(t *testing.T) {
	chunk := func(s string) string {
		return `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m",` + s + `}`
	}
	srv := &sseServer{replies: []string{
		`HTTP422 {"object":"error","message":{"detail":[{"type":"extra_forbidden","loc":["body","stream_options"],"msg":"Extra inputs are not permitted"}]},"type":"invalid_request_message_error"}`,
		sse(
			chunk(`"choices":[{"index":0,"delta":{"role":"assistant","content":[{"type":"thinking","thinking":[{"type":"text","text":"let me "}]}]},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{"content":[{"type":"thinking","thinking":[{"type":"text","text":"think"}]},{"type":"text","text":"Hi"}]},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{"content":" there"},"finish_reason":null}]`),
			chunk(`"choices":[{"index":0,"delta":{"tool_calls":[{"id":"D681PevKs","function":{"name":"web_search","arguments":"{\"query\":\"x\"}"},"index":0}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":40,"completion_tokens":9,"total_tokens":49}`),
			`[DONE]`,
		),
		sse(
			chunk(`"choices":[{"index":0,"delta":{"content":"Done"},"finish_reason":"stop"}]`),
			`[DONE]`,
		),
	}}
	hs := httptest.NewServer(srv.handler(t))
	defer hs.Close()

	ep := config.Endpoint{ID: "mistral", Protocol: config.ProtoOpenAIChat, BaseURL: hs.URL, APIKey: "k"}
	model := config.Model{ID: "mistral-large-4-0", Effort: "high"}
	s, err := New(ep, SessionConfig{Model: model, System: "sys", Tools: testTools})
	if err != nil {
		t.Fatal(err)
	}
	s.AddUserText("hello")
	turn, text, thinking := collect(t, s)
	if text != "Hi there" || thinking != "let me think" {
		t.Fatalf("deltas: %q %q", text, thinking)
	}
	if turn.Stop != core.StopToolUse || len(turn.ToolCalls) != 1 || turn.ToolCalls[0].ID != "D681PevKs" || turn.Usage.InputTokens != 40 {
		t.Fatalf("turn: %+v", turn)
	}
	if len(srv.bodies) != 2 {
		t.Fatalf("expected a retry, got %d requests", len(srv.bodies))
	}
	if _, ok := srv.bodies[0]["stream_options"]; !ok {
		t.Error("first request should carry stream_options")
	}
	if _, ok := srv.bodies[1]["stream_options"]; ok {
		t.Error("retry must drop stream_options")
	}
	if srv.bodies[1]["reasoning_effort"] != "high" {
		t.Errorf("reasoning_effort: %v", srv.bodies[1]["reasoning_effort"])
	}

	restored, _ := New(ep, SessionConfig{Model: model, System: "sys"})
	if err := restored.Restore(s.History()); err != nil {
		t.Fatal(err)
	}
	if a, b := string(s.History()), string(restored.History()); a != b {
		t.Fatalf("restore mismatch:\n%s\n%s", a, b)
	}

	s.AddToolResults([]ToolResult{{CallID: "D681PevKs", Content: "result"}})
	turn, _, _ = collect(t, s)
	if turn.Text != "Done" {
		t.Fatalf("second turn: %+v", turn)
	}
	if _, ok := srv.bodies[2]["stream_options"]; ok {
		t.Error("stream_options must stay off for the session")
	}
	asst := srv.bodies[2]["messages"].([]any)[2].(map[string]any)
	parts, _ := asst["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("assistant content should be thinking+text chunks: %v", asst)
	}
	th := parts[0].(map[string]any)
	inner := th["thinking"].([]any)[0].(map[string]any)
	if th["type"] != "thinking" || inner["text"] != "let me think" || parts[1].(map[string]any)["text"] != "Hi there" {
		t.Errorf("chunks: %v", parts)
	}
	if asst["tool_calls"] == nil {
		t.Errorf("tool calls lost: %v", asst)
	}
}

func TestCost(t *testing.T) {
	got := Cost(config.Price{Input: 4, Output: 20, CacheRead: 0.2}, core.Usage{InputTokens: 1e6, OutputTokens: 1e6, CacheReadTokens: 1e6, CacheWriteTokens: 1e6})
	if want := 4 + 20 + 0.2 + 5.0; got != want {
		t.Fatalf("cost = %v, want %v", got, want)
	}
}

func TestUserImages(t *testing.T) {
	img := []Image{{MediaType: "image/png", Data: []byte("png-bytes")}}
	oa, _ := New(config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "http://x", APIKey: "k"}, SessionConfig{Model: config.Model{ID: "m"}})
	oa.AddUserContent("看图", img)
	if h := string(oa.History()); !strings.Contains(h, `"image_url":{"url":"data:image/png;base64,cG5nLWJ5dGVz"}`) || !strings.Contains(h, "看图") {
		t.Errorf("openai-chat image part: %s", h)
	}
	an, _ := New(config.Endpoint{Protocol: config.ProtoAnthropic, APIKey: "k"}, SessionConfig{Model: config.Model{ID: "claude-opus-5-5"}})
	an.AddUserContent("看图", img)
	if h := string(an.History()); !strings.Contains(h, `"type":"image"`) || !strings.Contains(h, `"data":"cG5nLWJ5dGVz"`) || !strings.Contains(h, `"media_type":"image/png"`) {
		t.Errorf("anthropic image block: %s", h)
	}
}

func TestToolResultImages(t *testing.T) {
	img := Image{MediaType: "image/png", Data: []byte("png-bytes")}
	results := []ToolResult{{CallID: "call_a", Content: "Showing shot.png"}, {CallID: "call_b", Content: "ok"}}
	results[0].Images = []Image{img}

	oa, _ := New(config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "http://x", APIKey: "k"}, SessionConfig{Model: config.Model{ID: "m"}})
	oa.AddToolResults(results)
	var msgs []map[string]any
	_ = json.Unmarshal(oa.History(), &msgs)
	if len(msgs) != 3 || msgs[0]["role"] != "tool" || msgs[1]["role"] != "tool" || msgs[2]["role"] != "user" {
		t.Fatalf("openai-chat: tool messages, then the picture as a user message: %s", oa.History())
	}
	if h := string(oa.History()); !strings.Contains(h, "data:image/png;base64,cG5nLWJ5dGVz") {
		t.Errorf("openai-chat picture: %s", h)
	}

	an, _ := New(config.Endpoint{Protocol: config.ProtoAnthropic, APIKey: "k"}, SessionConfig{Model: config.Model{ID: "claude-opus-5-5"}})
	an.AddToolResults(results)
	var am []struct {
		Role    string           `json:"role"`
		Content []map[string]any `json:"content"`
	}
	_ = json.Unmarshal(an.History(), &am)
	if len(am) != 1 || len(am[0].Content) != 4 || am[0].Content[0]["type"] != "tool_result" || am[0].Content[1]["type"] != "tool_result" || am[0].Content[3]["type"] != "image" {
		t.Fatalf("anthropic: results first, then the picture, in one message: %s", an.History())
	}

	// No pictures: nothing extra.
	plain, _ := New(config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "http://x", APIKey: "k"}, SessionConfig{Model: config.Model{ID: "m"}})
	plain.AddToolResults([]ToolResult{{CallID: "c", Content: "x"}})
	_ = json.Unmarshal(plain.History(), &msgs)
	if len(msgs) != 1 {
		t.Errorf("no pictures, no extra message: %s", plain.History())
	}
}

// An image analyst that looked at 23 pictures had every later turn refused
// by Mistral ("Total number of images exceeds the maximum allowed of 20").
func TestOldPicturesLeaveTheHistory(t *testing.T) {
	look := func(s Session, i int) {
		s.AddToolResults([]ToolResult{{CallID: fmt.Sprint("c", i), Content: "Showing pic", Images: []Image{{MediaType: "image/png", Data: []byte(fmt.Sprint("pic-", i))}}}})
	}
	oa, _ := New(config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "http://x", APIKey: "k"}, SessionConfig{Model: config.Model{ID: "m"}})
	an, _ := New(config.Endpoint{Protocol: config.ProtoAnthropic, APIKey: "k"}, SessionConfig{Model: config.Model{ID: "claude-opus-5-5"}})
	for name, s := range map[string]Session{"openai-chat": oa, "anthropic": an} {
		prune := func() {
			switch x := s.(type) {
			case *openaiChatSession:
				x.pruneImages()
			case *anthropicSession:
				x.pruneImages()
			}
		}
		pics := func() (int, int) {
			h := string(s.History())
			return strings.Count(h, "image/png"), strings.Count(h, "taken out of the conversation")
		}
		for i := 0; i < maxHistoryImages; i++ {
			look(s, i)
		}
		prune()
		if n, gone := pics(); n != maxHistoryImages || gone != 0 {
			t.Fatalf("%s: up to the limit nothing changes: %d pictures, %d notes", name, n, gone)
		}
		look(s, maxHistoryImages)
		prune()
		if n, gone := pics(); n != keepHistoryImages || gone != maxHistoryImages+1-keepHistoryImages {
			t.Fatalf("%s: past the limit the oldest go: %d pictures, %d notes", name, n, gone)
		}
		h := string(s.History())
		if !strings.Contains(h, base64.StdEncoding.EncodeToString([]byte(fmt.Sprint("pic-", maxHistoryImages)))) ||
			strings.Contains(h, base64.StdEncoding.EncodeToString([]byte("pic-0"))) {
			t.Errorf("%s: the newest picture stays, the oldest goes", name)
		}
	}
}

func TestStalledStreamIsCut(t *testing.T) {
	old := StallTimeout
	StallTimeout = 300 * time.Millisecond
	defer func() { StallTimeout = old }()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"},"finish_reason":null}]}`+"\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done() // then nothing, connection left open
	}))
	defer hs.Close()
	s, _ := New(config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: hs.URL, APIKey: "k"}, SessionConfig{Model: config.Model{ID: "m"}})
	s.AddUserText("hi")
	start := time.Now()
	_, err := s.Next(context.Background(), func(Delta) {})
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("want ErrStalled, got %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("cut after %s", d)
	}
	// The failed call left the history as it was, so it can be retried.
	var msgs []map[string]any
	_ = json.Unmarshal(s.History(), &msgs)
	if len(msgs) != 1 {
		t.Fatalf("history after a stalled call: %s", s.History())
	}

	// A slow but steady stream is not cut.
	steady := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 5; i++ {
			_, _ = io.WriteString(w, `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"x"},"finish_reason":null}]}`+"\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(150 * time.Millisecond)
		}
		_, _ = io.WriteString(w, `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer steady.Close()
	s2, _ := New(config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: steady.URL, APIKey: "k"}, SessionConfig{Model: config.Model{ID: "m"}})
	s2.AddUserText("hi")
	turn, err := s2.Next(context.Background(), func(Delta) {})
	if err != nil || turn.Text != "xxxxx" {
		t.Fatalf("steady stream: %v %+v", err, turn)
	}
}
