package api

import (
	"encoding/json"
	"testing"

	"github.com/minbx/collegent/internal/config"
)

// Trimmed from OpenCode Go's /models response.
const openCodeModels = `{"object":"list","data":[
 {"id":"deepseek-v4.1-flash","capabilities":{"tools":{"supported":true}},"modalities":{"input":["text","image/png"]},
  "cost":{"text":{"input":{"price":0.15,"cache":{"read":0.003}},"output":{"price":0.6}}},
  "api":{"chat-completions":{"base_url":"https://opencode.ai/inference/go/openai/v1","compatibility":{"reasoning_field":"reasoning_content"}}}},
 {"id":"qwen3.8-max","capabilities":{"tools":{"supported":true}},
  "cost":{"text":{"input":{"price":2,"cache":{"read":0.25}},"output":{"price":6}}},
  "api":{"messages":{"base_url":"https://opencode.ai/inference/go/anthropic/v1"}}},
 {"id":"grok-4.7","capabilities":{"tools":{"supported":true}},
  "api":{"responses":{"base_url":"https://opencode.ai/inference/go/openai/v1"}}},
 {"id":"no-tools","capabilities":{"tools":{"supported":false}},
  "api":{"chat-completions":{"base_url":"https://opencode.ai/inference/go/openai/v1"}}},
 {"id":"plain-model"}
]}`

func TestSuggestModel(t *testing.T) {
	var body struct {
		Data []providerModel `json:"data"`
	}
	if err := json.Unmarshal([]byte(openCodeModels), &body); err != nil {
		t.Fatal(err)
	}
	ep := config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "https://opencode.ai/inference/go/openai/v1/"}
	got := map[string]ModelSuggestion{}
	for _, m := range body.Data {
		got[m.ID] = suggestModel(ep, m)
	}

	ds := got["deepseek-v4.1-flash"]
	if !ds.Supported || ds.Model.Protocol != "" || ds.Model.BaseURL != "" || ds.Model.Reasoning != "reasoning_content" ||
		ds.Model.PriceIn != 0.15 || ds.Model.PriceOut != 0.6 || ds.Model.PriceRead != 0.003 || !ds.Model.Vision {
		t.Errorf("chat model: %+v", ds)
	}
	qw := got["qwen3.8-max"]
	if !qw.Supported || qw.Model.Protocol != "anthropic-messages" || qw.Model.BaseURL != "https://opencode.ai/inference/go/anthropic" {
		t.Errorf("anthropic model: %+v", qw)
	}
	if g := got["grok-4.7"]; g.Supported || g.Note == "" {
		t.Errorf("responses-only model should be unsupported: %+v", g)
	}
	if g := got["no-tools"]; g.Supported {
		t.Errorf("model without tools should be unsupported: %+v", g)
	}
	if p := got["plain-model"]; !p.Supported || p.Model.BaseURL != "" || p.Model.Protocol != "" {
		t.Errorf("plain listing: %+v", p)
	}

	// A chat model hosted elsewhere than the endpoint base URL gets an override.
	other := config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "https://opencode.ai/zen/go/v1"}
	if s := suggestModel(other, body.Data[0]); s.Model.BaseURL != "https://opencode.ai/inference/go/openai/v1" {
		t.Errorf("base override: %+v", s)
	}
}

// Shaped like Mistral's /v1/models cards.
const mistralModels = `{"object":"list","data":[
 {"id":"mistral-large-4-0","name":"mistral-large-4-0","aliases":["mistral-large-latest"],"max_context_length":262144,
  "capabilities":{"completion_chat":true,"function_calling":true,"vision":true},"deprecation":null},
 {"id":"mistral-large-latest","name":"mistral-large-4-0","aliases":["mistral-large-4-0"],
  "capabilities":{"completion_chat":true,"function_calling":true}},
 {"id":"mistral-embed","name":"mistral-embed","capabilities":{"completion_chat":false,"function_calling":false}},
 {"id":"old-model","name":"old-model","capabilities":{"completion_chat":true,"function_calling":true},"deprecation":"2026-01-31T12:00:00Z"},
 {"id":"retiring","name":"retiring","capabilities":{"completion_chat":true,"function_calling":true},"deprecation":"2999-01-31T12:00:00Z"},
 {"id":"no-fc","name":"no-fc","capabilities":{"completion_chat":true,"function_calling":false}}
]}`

func TestSuggestMistralModel(t *testing.T) {
	var body struct {
		Data []providerModel `json:"data"`
	}
	if err := json.Unmarshal([]byte(mistralModels), &body); err != nil {
		t.Fatal(err)
	}
	ep := config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "https://api.mistral.ai/v1"}
	got := map[string]ModelSuggestion{}
	for _, m := range body.Data {
		got[m.ID] = suggestModel(ep, m)
	}
	if s := got["mistral-large-4-0"]; !s.Supported || s.Model.Protocol != "" || s.Model.BaseURL != "" || !s.Model.Vision {
		t.Errorf("dated model: %+v", s)
	}
	for _, id := range []string{"mistral-large-latest", "mistral-embed", "old-model", "no-fc"} {
		if s := got[id]; s.Supported || s.Note == "" {
			t.Errorf("%s should be skipped with a note: %+v", id, s)
		}
	}
	if s := got["retiring"]; !s.Supported || s.Note == "" {
		t.Errorf("model with a future retirement date: %+v", s)
	}
}
