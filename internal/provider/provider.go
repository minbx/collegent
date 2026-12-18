// Package provider adapts LLM wire protocols to one provider-neutral
// conversation interface.
//
// Each Session keeps its history in the provider's *native* message format
// (so provider-specific blocks such as Claude thinking signatures are passed
// back unchanged); the orchestrator only sees the neutral types below.
package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
)

// ToolSpec describes a tool offered to the model.
type ToolSpec struct {
	Name        string
	Description string
	Schema      map[string]any // JSON Schema of the input object
}

type ToolResult struct {
	CallID  string
	Content string
	IsError bool
	// Images the tool shows the model (models with Vision only).
	Images []Image
}

// Delta is a streamed fragment of model output.
type Delta struct {
	Kind core.DeltaKind
	Text string
}

// Turn is the outcome of one model call.
type Turn struct {
	Text       string
	Thinking   string
	ToolCalls  []core.ToolCall
	Stop       core.StopReason
	StopDetail string
	Usage      core.Usage
}

type Session interface {
	AddUserText(text string)
	// AddToolResults appends results for every tool call of the last turn,
	// in one message (required for parallel tool use).
	AddToolResults(results []ToolResult)
	// Next calls the model with the current history, streaming deltas to
	// onDelta, and appends the assistant turn to the history.
	Next(ctx context.Context, onDelta func(Delta)) (*Turn, error)
	// History returns the native history for persistence / debugging.
	History() json.RawMessage
	// Restore replaces the history with one previously returned by History
	// on the same endpoint and model (provider-specific blocks such as
	// thinking signatures survive).
	Restore(history json.RawMessage) error
	// AddUserContent appends a user message with images (models that
	// accept images only; the caller checks config.Model.Vision).
	AddUserContent(text string, images []Image)
	// AddAssistant appends an assistant turn in neutral form; used to rebuild
	// a transcript for a different model (provider-specific blocks are lost).
	AddAssistant(text string, calls []core.ToolCall)
}

// Image is a picture attached to a user message.
type Image struct {
	MediaType string // image/png, image/jpeg, image/gif or image/webp
	Data      []byte
}

type SessionConfig struct {
	Model  config.Model
	System string
	Tools  []ToolSpec
	// SessionID identifies this conversation to the provider when the
	// endpoint has a SessionHeader configured.
	SessionID string
}

// UserAgent identifies the platform to providers (some ask clients not to
// use a generic SDK user agent).
const UserAgent = "collegent/0.3"

// New builds a session for model on endpoint, honouring per-model protocol
// and base URL overrides.
func New(ep config.Endpoint, cfg SessionConfig) (Session, error) {
	proto, base := ep.Protocol, ep.BaseURL
	if cfg.Model.Protocol != "" {
		proto = cfg.Model.Protocol
	}
	if cfg.Model.BaseURL != "" {
		base = cfg.Model.BaseURL
	}
	switch proto {
	case config.ProtoAnthropic:
		return newAnthropic(ep, base, cfg), nil
	case config.ProtoOpenAIChat:
		return newOpenAIChat(ep, base, cfg), nil
	case config.ProtoMock:
		return newMock(cfg), nil
	default:
		return nil, fmt.Errorf("unsupported protocol %q", proto)
	}
}

// Cost computes the USD cost of usage at price. Cache writes are billed at
// 1.25x the input price (Anthropic's 5-minute cache tier).
func Cost(p config.Price, u core.Usage) float64 {
	return (float64(u.InputTokens)*p.Input +
		float64(u.CacheWriteTokens)*p.Input*1.25 +
		float64(u.OutputTokens)*p.Output +
		float64(u.CacheReadTokens)*p.CacheRead) / 1e6
}

// Models refuse a whole request once it carries too many pictures (Mistral:
// 20), and every later turn of the agent repeats the refusal. Once the
// history holds more than maxHistoryImages, the oldest are replaced by
// droppedImageNote down to keepHistoryImages, so the history (and the
// provider's prompt cache) changes only now and then, not on every picture.
const (
	maxHistoryImages  = 16
	keepHistoryImages = 8
)

const droppedImageNote = "[A picture shown here earlier was taken out of the conversation: the model accepts only so many pictures per request. If you need it again, look at it again (view_image).]"

// imagesToDrop returns how many of the oldest of n pictures to replace.
func imagesToDrop(n int) int {
	if n <= maxHistoryImages {
		return 0
	}
	return n - keepHistoryImages
}

// imagesNote introduces the pictures tools returned in the last round.
func imagesNote(n int) string {
	if n == 1 {
		return "[The picture returned by the tool call above.]"
	}
	return fmt.Sprintf("[The %d pictures returned by the tool calls above, in order.]", n)
}
