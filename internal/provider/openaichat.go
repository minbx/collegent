package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
)

// openaiChatSession speaks the Chat Completions protocol, which covers
// OpenAI and most compatible gateways (DeepSeek, OpenCode Go, Ollama, vLLM…).
// Tool-call deltas are accumulated by hand so non-standard fields such as
// DeepSeek's reasoning_content can be surfaced.
type openaiChatSession struct {
	client openai.Client
	cfg    SessionConfig
	tools  []openai.ChatCompletionToolUnionParam
	msgs   []openai.ChatCompletionMessageParamUnion
	// noStreamOptions is set after the server rejected stream_options
	// (not every compatible server knows it).
	noStreamOptions bool
}

func newOpenAIChat(ep config.Endpoint, baseURL string, cfg SessionConfig) *openaiChatSession {
	opts := []option.RequestOption{option.WithAPIKey(ep.APIKey), option.WithHeader("User-Agent", UserAgent), option.WithHTTPClient(httpClient)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	for k, v := range ep.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	if ep.SessionHeader != "" && cfg.SessionID != "" {
		opts = append(opts, option.WithHeader(ep.SessionHeader, cfg.SessionID))
	}
	s := &openaiChatSession{client: openai.NewClient(opts...), cfg: cfg}
	for _, t := range cfg.Tools {
		schema := map[string]any{"additionalProperties": false}
		for k, v := range t.Schema {
			schema[k] = v
		}
		s.tools = append(s.tools, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name:        t.Name,
			Description: openai.String(t.Description),
			Parameters:  openai.FunctionParameters(schema),
		}))
	}
	if cfg.System != "" {
		s.msgs = append(s.msgs, openai.SystemMessage(cfg.System))
	}
	return s
}

func (s *openaiChatSession) AddUserText(text string) {
	s.msgs = append(s.msgs, openai.UserMessage(text))
}

func (s *openaiChatSession) AddUserContent(text string, images []Image) {
	parts := make([]openai.ChatCompletionContentPartUnionParam, 0, len(images)+1)
	for _, im := range images {
		parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
			URL: "data:" + im.MediaType + ";base64," + base64.StdEncoding.EncodeToString(im.Data),
		}))
	}
	if text != "" || len(parts) == 0 {
		parts = append(parts, openai.TextContentPart(text))
	}
	s.msgs = append(s.msgs, openai.UserMessage(parts))
}

func (s *openaiChatSession) AddToolResults(results []ToolResult) {
	var images []Image
	for _, r := range results {
		content := r.Content
		if r.IsError {
			content = "ERROR: " + content
		}
		s.msgs = append(s.msgs, openai.ToolMessage(content, r.CallID))
		images = append(images, r.Images...)
	}
	// Tool messages carry text only: pictures a tool returned follow as a
	// user message.
	if len(images) > 0 {
		s.AddUserContent(imagesNote(len(images)), images)
	}
}

func (s *openaiChatSession) History() json.RawMessage {
	b, _ := json.Marshal(s.msgs)
	return b
}

func (s *openaiChatSession) Restore(history json.RawMessage) error {
	var msgs []openai.ChatCompletionMessageParamUnion
	if err := json.Unmarshal(history, &msgs); err != nil {
		return err
	}
	// Non-standard fields (the reasoning passed back to thinking models,
	// Mistral's thinking chunks in content) are not part of the SDK types;
	// re-attach them from the raw JSON.
	var raw []map[string]json.RawMessage
	if err := json.Unmarshal(history, &raw); err == nil && len(raw) == len(msgs) {
		for i, m := range raw {
			if msgs[i].OfAssistant == nil {
				continue
			}
			extra := map[string]any{}
			var v string
			if f := s.cfg.Model.ReasoningField; f != "" && json.Unmarshal(m[f], &v) == nil && v != "" {
				extra[f] = v
			}
			if c := m["content"]; hasThinkingChunk(c) {
				extra["content"] = c
			}
			if len(extra) > 0 {
				msgs[i].OfAssistant.SetExtraFields(extra)
			}
		}
	}
	// Keep the current system prompt rather than the stored one.
	if len(msgs) > 0 && msgs[0].OfSystem != nil {
		msgs = msgs[1:]
	}
	if s.cfg.System != "" {
		msgs = append([]openai.ChatCompletionMessageParamUnion{openai.SystemMessage(s.cfg.System)}, msgs...)
	}
	s.msgs = msgs
	return nil
}

func (s *openaiChatSession) AddAssistant(text string, calls []core.ToolCall) {
	asst := openai.ChatCompletionAssistantMessageParam{}
	if text != "" {
		asst.Content.OfString = openai.String(text)
	}
	for _, c := range calls {
		asst.ToolCalls = append(asst.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
			OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
				ID: c.ID, Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: c.Name, Arguments: string(c.Input)},
			},
		})
	}
	s.msgs = append(s.msgs, openai.ChatCompletionMessageParamUnion{OfAssistant: &asst})
}

type partialCall struct {
	id, name string
	args     strings.Builder
}

// pruneImages replaces the oldest pictures of the history by a note once
// there are too many (see maxHistoryImages).
func (s *openaiChatSession) pruneImages() {
	n := 0
	for _, m := range s.msgs {
		if m.OfUser != nil {
			for _, p := range m.OfUser.Content.OfArrayOfContentParts {
				if p.OfImageURL != nil {
					n++
				}
			}
		}
	}
	drop := imagesToDrop(n)
	for _, m := range s.msgs {
		if drop == 0 {
			return
		}
		if m.OfUser == nil {
			continue
		}
		parts := m.OfUser.Content.OfArrayOfContentParts
		for j := range parts {
			if drop > 0 && parts[j].OfImageURL != nil {
				parts[j] = openai.TextContentPart(droppedImageNote)
				drop--
			}
		}
	}
}

func (s *openaiChatSession) Next(ctx context.Context, onDelta func(Delta)) (*Turn, error) {
	s.pruneImages()
	turn, sent, err := s.next(ctx, onDelta)
	if err != nil && !sent && !s.noStreamOptions && strings.Contains(errorBody(err), "stream_options") {
		s.noStreamOptions = true
		turn, _, err = s.next(ctx, onDelta)
	}
	if err != nil {
		if body := errorBody(err); body != "" {
			// The SDK's message is only the HTTP status; the provider's
			// explanation is in the body.
			err = fmt.Errorf("%w: %s", err, body)
		}
	}
	return turn, err
}

// errorBody returns the response body of a 4xx/5xx API error, shortened.
// Servers that do not wrap errors in {"error": …} (Mistral among them)
// leave the SDK's parsed fields empty.
func errorBody(err error) string {
	var apiErr *openai.Error
	if !errors.As(err, &apiErr) || apiErr.Response == nil || apiErr.Response.Body == nil {
		return ""
	}
	if apiErr.StatusCode < 400 || apiErr.StatusCode == http.StatusUnauthorized {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(apiErr.Response.Body, 4096))
	apiErr.Response.Body = io.NopCloser(bytes.NewReader(b))
	out := strings.Join(strings.Fields(strings.ToValidUTF8(string(b), "")), " ")
	if r := []rune(out); len(r) > 600 {
		out = string(r[:600]) + "…"
	}
	return out
}

// contentChunk is one element of a list-valued content, as Mistral sends
// for reasoning models: {"type":"thinking","thinking":[{"type":"text",...}]}
// and {"type":"text","text":...}.
type contentChunk struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Thinking json.RawMessage `json:"thinking"`
}

func chunkText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []contentChunk
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

// splitContent separates a delta's content into answer text and thinking.
func splitContent(raw string) (text, thinking string, chunked bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "[") {
		return "", "", false
	}
	var parts []contentChunk
	if json.Unmarshal([]byte(raw), &parts) != nil {
		return "", "", false
	}
	var t, th strings.Builder
	for _, p := range parts {
		switch p.Type {
		case "thinking":
			th.WriteString(chunkText(p.Thinking))
		case "text", "":
			t.WriteString(p.Text)
		}
	}
	return t.String(), th.String(), true
}

func hasThinkingChunk(raw json.RawMessage) bool {
	var parts []contentChunk
	if json.Unmarshal(raw, &parts) != nil {
		return false
	}
	for _, p := range parts {
		if p.Type == "thinking" {
			return true
		}
	}
	return false
}

// next runs one request; sent reports whether any output was streamed.
func (s *openaiChatSession) next(ctx context.Context, onDelta func(Delta)) (_ *Turn, sent bool, _ error) {
	params := openai.ChatCompletionNewParams{
		Model:    shared.ChatModel(s.cfg.Model.ID),
		Messages: s.msgs,
		Tools:    s.tools,
	}
	if !s.noStreamOptions {
		params.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)}
	}
	if s.cfg.Model.MaxTokens > 0 {
		// max_tokens is understood by more compatible servers than
		// max_completion_tokens.
		params.MaxTokens = openai.Int(s.cfg.Model.MaxTokens)
	}
	if e := s.cfg.Model.Effort; e != "" {
		params.ReasoningEffort = shared.ReasoningEffort(e)
	}

	stream := s.client.Chat.Completions.NewStreaming(ctx, params)
	defer stream.Close()

	var text, thinking strings.Builder
	calls := map[int64]*partialCall{}
	finish := ""
	chunkedThinking := false
	turn := &Turn{}
	for stream.Next() {
		sent = true
		ch := stream.Current()
		if ch.Usage.TotalTokens > 0 || ch.Usage.PromptTokens > 0 {
			cached := ch.Usage.PromptTokensDetails.CachedTokens
			turn.Usage = core.Usage{
				InputTokens:     ch.Usage.PromptTokens - cached,
				OutputTokens:    ch.Usage.CompletionTokens,
				CacheReadTokens: cached,
			}
		}
		for _, c := range ch.Choices {
			if c.Index != 0 {
				continue
			}
			d := c.Delta
			if r := reasoningDelta(d, s.cfg.Model.ReasoningField); r != "" {
				thinking.WriteString(r)
				onDelta(Delta{Kind: core.DeltaThinking, Text: r})
			}
			if t, th, ok := splitContent(d.JSON.Content.Raw()); ok {
				if th != "" {
					chunkedThinking = true
					thinking.WriteString(th)
					onDelta(Delta{Kind: core.DeltaThinking, Text: th})
				}
				if t != "" {
					text.WriteString(t)
					onDelta(Delta{Kind: core.DeltaText, Text: t})
				}
			} else if d.Content != "" {
				text.WriteString(d.Content)
				onDelta(Delta{Kind: core.DeltaText, Text: d.Content})
			}
			for _, tc := range d.ToolCalls {
				p := calls[tc.Index]
				if p == nil {
					p = &partialCall{}
					calls[tc.Index] = p
				}
				if tc.ID != "" {
					p.id = tc.ID
				}
				if tc.Function.Name != "" {
					p.name += tc.Function.Name
				}
				p.args.WriteString(tc.Function.Arguments)
			}
			if c.FinishReason != "" {
				finish = c.FinishReason
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, sent, err
	}

	idx := make([]int64, 0, len(calls))
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Slice(idx, func(a, b int) bool { return idx[a] < idx[b] })

	asst := openai.ChatCompletionAssistantMessageParam{}
	if text.Len() > 0 {
		asst.Content.OfString = openai.String(text.String())
	}
	for n, i := range idx {
		p := calls[i]
		if p.id == "" {
			p.id = fmt.Sprintf("call_%d", n)
		}
		args := p.args.String()
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		asst.ToolCalls = append(asst.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
			OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
				ID:       p.id,
				Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: p.name, Arguments: args},
			},
		})
		input := json.RawMessage(args)
		if !json.Valid(input) {
			// Keep the raw text so the tool layer can report a clear error.
			input, _ = json.Marshal(map[string]string{"_invalid_json": args})
		}
		turn.ToolCalls = append(turn.ToolCalls, core.ToolCall{ID: p.id, Name: p.name, Input: input})
	}
	extra := map[string]any{}
	if f := s.cfg.Model.ReasoningField; f != "" && thinking.Len() > 0 {
		// Thinking models expect their reasoning back on tool-call turns.
		extra[f] = thinking.String()
	}
	if chunkedThinking {
		// Mistral wants the thinking chunks replayed as they came.
		parts := []map[string]any{{"type": "thinking", "thinking": []map[string]string{{"type": "text", "text": thinking.String()}}}}
		if text.Len() > 0 {
			parts = append(parts, map[string]any{"type": "text", "text": text.String()})
		}
		extra["content"] = parts
	}
	if len(extra) > 0 {
		asst.SetExtraFields(extra)
	}
	s.msgs = append(s.msgs, openai.ChatCompletionMessageParamUnion{OfAssistant: &asst})

	turn.Text, turn.Thinking = text.String(), thinking.String()
	switch {
	case len(turn.ToolCalls) > 0:
		turn.Stop = core.StopToolUse
	case finish == "stop":
		turn.Stop = core.StopEndTurn
	case finish == "length":
		turn.Stop = core.StopMaxTokens
	case finish == "content_filter":
		turn.Stop = core.StopRefusal
		turn.StopDetail = "content_filter"
	default:
		turn.Stop = core.StopEndTurn
		turn.StopDetail = finish
	}
	return turn, sent, nil
}

// reasoningDelta extracts non-standard reasoning text (DeepSeek uses
// reasoning_content, some gateways use reasoning).
func reasoningDelta(d openai.ChatCompletionChunkChoiceDelta, field string) string {
	keys := []string{"reasoning_content", "reasoning"}
	if field != "" {
		keys = []string{field}
	}
	for _, key := range keys {
		f, ok := d.JSON.ExtraFields[key]
		if !ok {
			continue
		}
		var v string
		if json.Unmarshal([]byte(f.Raw()), &v) == nil && v != "" {
			return v
		}
	}
	return ""
}
