// Package config loads process settings from the environment and model
// endpoints from a YAML file.
//
// M0 keeps endpoints in a file (with ${ENV_VAR} expansion for secrets); the
// Web settings page planned in the design will store the same structure in
// the database.
package config

import (
	"fmt"
	"os"
	"slices"
	"strconv"

	"gopkg.in/yaml.v3"
)

type Server struct {
	Addr          string // listen address, e.g. ":8080"
	DatabaseURL   string
	SearxngURL    string
	SandboxURL    string
	FetcherURL    string
	EndpointsFile string // presets imported into the database on first start
	MaxTurns      int
	// ModelStallSec: a model call that receives nothing for this long is
	// cut and retried.
	ModelStallSec int
	AppSecret     string // optional; otherwise generated into SecretFile
	SecretFile    string
	RunTimeoutMin int
}

func FromEnv() Server {
	return Server{
		Addr:          env("SERVER_ADDR", ":8080"),
		DatabaseURL:   env("DATABASE_URL", "postgres://app:app@localhost:5432/multiagent?sslmode=disable"),
		SearxngURL:    env("SEARXNG_URL", "http://localhost:8888"),
		FetcherURL:    env("FETCHER_URL", "http://localhost:3001"),
		SandboxURL:    env("SANDBOX_URL", "http://localhost:3002"),
		EndpointsFile: env("ENDPOINTS_FILE", "config/endpoints.yaml"),
		MaxTurns:      envInt("AGENT_MAX_TURNS", 20),
		ModelStallSec: envInt("MODEL_STALL_SECONDS", 240),
		AppSecret:     os.Getenv("APP_SECRET"),
		SecretFile:    env("APP_SECRET_FILE", "/data/app_secret"),
		RunTimeoutMin: envInt("RUN_TIMEOUT_MINUTES", 30),
	}
}

// Protocol is the wire protocol an endpoint speaks.
type Protocol string

const (
	ProtoAnthropic  Protocol = "anthropic-messages"
	ProtoOpenAIChat Protocol = "openai-chat"
	ProtoMock       Protocol = "mock"
)

type Price struct {
	Input     float64 `yaml:"input" json:"input"` // USD per million tokens
	Output    float64 `yaml:"output" json:"output"`
	CacheRead float64 `yaml:"cache_read" json:"cache_read"`
}

type Model struct {
	ID string `yaml:"id" json:"id"`
	// Protocol / BaseURL override the endpoint's values for this model
	// (some gateways serve different models over different protocols).
	Protocol  Protocol `yaml:"protocol" json:"protocol,omitempty"`
	BaseURL   string   `yaml:"base_url" json:"base_url,omitempty"`
	MaxTokens int64    `yaml:"max_tokens" json:"max_tokens,omitempty"`
	// ContextTokens: the model's context window, when known. Agents are told
	// how much of it their conversation uses; 0 shows the size alone.
	ContextTokens int64  `yaml:"context_tokens" json:"context_tokens,omitempty"`
	Effort        string `yaml:"effort" json:"effort,omitempty"` // anthropic: low|medium|high|xhigh|max
	// ReasoningField names the non-standard response field carrying the
	// model's reasoning (e.g. "reasoning_content"). When set, the reasoning
	// is sent back on later assistant turns, as thinking models with tool
	// calls expect (openai-chat only).
	ReasoningField string `yaml:"reasoning_field" json:"reasoning_field,omitempty"`
	// Vision: the model accepts images. Images sent to other models are
	// replaced by a note.
	Vision bool  `yaml:"vision" json:"vision,omitempty"`
	Price  Price `yaml:"price" json:"price"`
}

type Endpoint struct {
	ID             string            `yaml:"id"`
	Name           string            `yaml:"name"`
	Protocol       Protocol          `yaml:"protocol"`
	BaseURL        string            `yaml:"base_url"`
	APIKey         string            `yaml:"api_key"`
	Headers        map[string]string `yaml:"headers"`
	MaxConcurrency int               `yaml:"max_concurrency"`
	// FirstParty marks the official Claude API (enables adaptive thinking
	// summaries and prompt caching). Implied when base_url is empty or points
	// at api.anthropic.com.
	FirstParty bool `yaml:"first_party"`
	// RefusalFallback enables Anthropic's server-side refusal fallback. Only
	// used on first-party endpoints.
	RefusalFallback bool `yaml:"refusal_fallback"`
	// SessionHeader, when set, is a request header carrying a stable ID per
	// agent conversation (OpenCode Go requires x-opencode-session).
	SessionHeader string  `yaml:"session_header"`
	Models        []Model `yaml:"models"`
	// Billing: "usage" (pay per token, the default) or "subscription"
	// (MonthlyFee in USD; token prices then show the equivalent usage cost).
	Billing    string  `yaml:"billing"`
	MonthlyFee float64 `yaml:"monthly_fee"`
}

const (
	BillingUsage        = "usage"
	BillingSubscription = "subscription"
)

// BillingMode is Billing with the default filled in.
func (e Endpoint) BillingMode() string {
	if e.Billing == BillingSubscription {
		return BillingSubscription
	}
	return BillingUsage
}

// ValidProtocol reports whether p is implemented.
func ValidProtocol(p Protocol) bool {
	return p == ProtoAnthropic || p == ProtoOpenAIChat || p == ProtoMock
}

// EffortLevels are the effort values a protocol takes: Anthropic's effort,
// or the reasoning_effort values OpenAI-compatible servers accept (not every
// model takes every value). nil: the protocol has no such setting.
func EffortLevels(p Protocol) []string {
	switch p {
	case ProtoAnthropic:
		return []string{"low", "medium", "high", "xhigh", "max"}
	case ProtoOpenAIChat:
		return []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
	}
	return nil
}

// ValidEffort reports whether effort is ” (the model's own setting) or a
// level the protocol takes.
func ValidEffort(p Protocol, effort string) bool {
	return effort == "" || slices.Contains(EffortLevels(p), effort)
}

// ProtocolOf is the protocol a model is called over: its own, else the
// endpoint's.
func (e Endpoint) ProtocolOf(model string) Protocol {
	if p := e.Model(model).Protocol; p != "" {
		return p
	}
	return e.Protocol
}

// Available reports whether the endpoint has what it needs to be called.
func (e Endpoint) Available() bool {
	return e.Protocol == ProtoMock || e.APIKey != ""
}

// Model returns the configured model, or a bare entry for free-form model
// names that are not listed in the file.
func (e Endpoint) Model(id string) Model {
	for _, m := range e.Models {
		if m.ID == id {
			return m
		}
	}
	return Model{ID: id}
}

type EndpointsFile struct {
	Endpoints []Endpoint `yaml:"endpoints"`
}

func LoadEndpoints(path string) ([]Endpoint, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f EndpointsFile
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(raw))), &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	seen := map[string]bool{}
	for i, e := range f.Endpoints {
		if e.ID == "" || e.Protocol == "" {
			return nil, fmt.Errorf("endpoint #%d: id and protocol are required", i)
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("duplicate endpoint id %q", e.ID)
		}
		seen[e.ID] = true
		if e.MaxConcurrency <= 0 {
			f.Endpoints[i].MaxConcurrency = 4
		}
		if e.Name == "" {
			f.Endpoints[i].Name = e.ID
		}
	}
	return f.Endpoints, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return def
}
