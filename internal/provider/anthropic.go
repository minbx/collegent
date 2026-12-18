package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
)

// anthropicSession speaks the Anthropic Messages protocol. It uses the beta
// namespace so the first-party endpoint can opt into server-side refusal
// fallbacks; nothing beta-only is sent to third-party compatible endpoints.
type anthropicSession struct {
	client     anthropic.Client
	cfg        SessionConfig
	firstParty bool
	fallback   bool
	tools      []anthropic.BetaToolUnionParam
	msgs       []anthropic.BetaMessageParam
}

func newAnthropic(ep config.Endpoint, baseURL string, cfg SessionConfig) *anthropicSession {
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
	s := &anthropicSession{
		client:     anthropic.NewClient(opts...),
		cfg:        cfg,
		firstParty: ep.FirstParty || baseURL == "" || strings.Contains(baseURL, "api.anthropic.com"),
	}
	s.fallback = s.firstParty && ep.RefusalFallback
	for _, t := range cfg.Tools {
		props := t.Schema["properties"]
		req, _ := t.Schema["required"].([]string)
		tool := anthropic.BetaToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.BetaToolInputSchemaParam{
				Properties:  props,
				Required:    req,
				ExtraFields: map[string]any{"additionalProperties": false},
			},
		}
		s.tools = append(s.tools, anthropic.BetaToolUnionParam{OfTool: &tool})
	}
	return s
}

func (s *anthropicSession) AddUserText(text string) {
	s.msgs = append(s.msgs, anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(text)))
}

func (s *anthropicSession) AddUserContent(text string, images []Image) {
	blocks := make([]anthropic.BetaContentBlockParamUnion, 0, len(images)+1)
	for _, im := range images {
		blocks = append(blocks, anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
			Data: base64.StdEncoding.EncodeToString(im.Data), MediaType: anthropic.BetaBase64ImageSourceMediaType(im.MediaType),
		}))
	}
	if text != "" || len(blocks) == 0 {
		blocks = append(blocks, anthropic.NewBetaTextBlock(text))
	}
	s.msgs = append(s.msgs, anthropic.NewBetaUserMessage(blocks...))
}

func (s *anthropicSession) AddToolResults(results []ToolResult) {
	blocks := make([]anthropic.BetaContentBlockParamUnion, 0, len(results))
	var images []Image
	for _, r := range results {
		blocks = append(blocks, anthropic.NewBetaToolResultBlock(r.CallID, r.Content, r.IsError))
		images = append(images, r.Images...)
	}
	// Pictures a tool returned follow the results in the same message.
	if len(images) > 0 {
		blocks = append(blocks, anthropic.NewBetaTextBlock(imagesNote(len(images))))
		for _, im := range images {
			blocks = append(blocks, anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
				Data: base64.StdEncoding.EncodeToString(im.Data), MediaType: anthropic.BetaBase64ImageSourceMediaType(im.MediaType),
			}))
		}
	}
	s.msgs = append(s.msgs, anthropic.NewBetaUserMessage(blocks...))
}

func (s *anthropicSession) History() json.RawMessage {
	b, _ := json.Marshal(s.msgs)
	return b
}

func (s *anthropicSession) Restore(history json.RawMessage) error {
	var msgs []anthropic.BetaMessageParam
	if err := json.Unmarshal(history, &msgs); err != nil {
		return err
	}
	s.msgs = msgs
	return nil
}

func (s *anthropicSession) AddAssistant(text string, calls []core.ToolCall) {
	var blocks []anthropic.BetaContentBlockParamUnion
	if text != "" {
		blocks = append(blocks, anthropic.NewBetaTextBlock(text))
	}
	for _, c := range calls {
		blocks = append(blocks, anthropic.NewBetaToolUseBlock(c.ID, json.RawMessage(c.Input), c.Name))
	}
	if len(blocks) == 0 {
		blocks = append(blocks, anthropic.NewBetaTextBlock("…"))
	}
	s.msgs = append(s.msgs, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: blocks}})
}

// pruneImages replaces the oldest pictures of the history by a note once
// there are too many (see maxHistoryImages).
func (s *anthropicSession) pruneImages() {
	n := 0
	for _, m := range s.msgs {
		if m.OfUser != nil {
			for _, b := range m.OfUser.Content {
				if b.OfImage != nil {
					n++
				}
			}
		}
	}
	drop := imagesToDrop(n)
	for _, m := range s.msgs {
		if m.OfUser == nil {
			continue
		}
		blocks := m.OfUser.Content
		for j := range blocks {
			if drop > 0 && blocks[j].OfImage != nil {
				blocks[j] = anthropic.NewBetaTextBlock(droppedImageNote)
				drop--
			}
		}
	}
}

func (s *anthropicSession) Next(ctx context.Context, onDelta func(Delta)) (*Turn, error) {
	s.pruneImages()
	m := s.cfg.Model
	maxTokens := m.MaxTokens
	if maxTokens == 0 {
		if s.firstParty {
			maxTokens = 64000 // streaming, so large budgets do not hit HTTP timeouts
		} else {
			maxTokens = 16000
		}
	}
	params := anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(m.ID),
		MaxTokens: maxTokens,
		Messages:  s.msgs,
		Tools:     s.tools,
	}
	if s.cfg.System != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: s.cfg.System}}
	}
	if s.firstParty {
		// Adaptive thinking with readable summaries for the trace view, and
		// automatic prompt caching of the growing conversation prefix.
		params.Thinking = anthropic.BetaThinkingConfigParamUnion{OfAdaptive: &anthropic.BetaThinkingConfigAdaptiveParam{
			Display: anthropic.BetaThinkingConfigAdaptiveDisplaySummarized,
		}}
		params.CacheControl = anthropic.NewBetaCacheControlEphemeralParam()
	}
	if m.Effort != "" {
		params.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffort(m.Effort)}
	}
	if s.fallback {
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	}

	stream := s.client.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	msg := anthropic.BetaMessage{}
	for stream.Next() {
		ev := stream.Current()
		if err := msg.Accumulate(ev); err != nil {
			return nil, fmt.Errorf("accumulate stream: %w", err)
		}
		if ev.Type == "content_block_delta" {
			d := ev.AsContentBlockDelta().Delta
			switch d.Type {
			case "text_delta":
				onDelta(Delta{Kind: core.DeltaText, Text: d.Text})
			case "thinking_delta":
				onDelta(Delta{Kind: core.DeltaThinking, Text: d.Thinking})
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	// Append the assistant turn verbatim (thinking blocks included).
	s.msgs = append(s.msgs, msg.ToParam())

	turn := &Turn{Usage: core.Usage{
		InputTokens:      msg.Usage.InputTokens,
		OutputTokens:     msg.Usage.OutputTokens,
		CacheReadTokens:  msg.Usage.CacheReadInputTokens,
		CacheWriteTokens: msg.Usage.CacheCreationInputTokens,
	}}
	var text, thinking strings.Builder
	for _, b := range msg.Content {
		switch b.Type {
		case "text":
			text.WriteString(b.AsText().Text)
		case "thinking":
			thinking.WriteString(b.AsThinking().Thinking)
		case "tool_use":
			tu := b.AsToolUse()
			input := json.RawMessage(tu.JSON.Input.Raw())
			if len(input) == 0 {
				input = json.RawMessage("{}")
			}
			turn.ToolCalls = append(turn.ToolCalls, core.ToolCall{ID: tu.ID, Name: tu.Name, Input: input})
		}
	}
	turn.Text, turn.Thinking = text.String(), thinking.String()
	switch msg.StopReason {
	case anthropic.BetaStopReasonEndTurn, anthropic.BetaStopReasonStopSequence:
		turn.Stop = core.StopEndTurn
	case anthropic.BetaStopReasonToolUse:
		turn.Stop = core.StopToolUse
	case anthropic.BetaStopReasonMaxTokens:
		turn.Stop = core.StopMaxTokens
	case anthropic.BetaStopReasonRefusal:
		turn.Stop = core.StopRefusal
		turn.StopDetail = strings.TrimSpace(string(msg.StopDetails.Category) + " " + msg.StopDetails.Explanation)
	default:
		turn.Stop = core.StopOther
		turn.StopDetail = string(msg.StopReason)
	}
	return turn, nil
}
