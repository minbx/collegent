// Package tools implements the tools agents can call.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/invopop/jsonschema"

	"github.com/minbx/collegent/internal/provider"
)

// Env identifies the caller of a tool.
type Env struct {
	RunID          string
	ConversationID string
	AgentID        string
}

type Tool interface {
	Spec() provider.ToolSpec
	// Call runs the tool. A returned error is reported to the model as an
	// is_error tool result; it never aborts the agent loop.
	Call(ctx context.Context, env Env, input json.RawMessage) (string, error)
}

type Registry struct {
	tools map[string]Tool
}

func NewRegistry(ts ...Tool) *Registry {
	r := &Registry{tools: map[string]Tool{}}
	for _, t := range ts {
		r.tools[t.Spec().Name] = t
	}
	return r
}

func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.tools))
	for n := range r.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (r *Registry) Specs() []provider.ToolSpec {
	var specs []provider.ToolSpec
	for _, n := range r.Names() {
		specs = append(specs, r.tools[n].Spec())
	}
	return specs
}

// schemaOf derives a JSON Schema object for T from its json/jsonschema tags.
func schemaOf[T any]() map[string]any {
	ref := jsonschema.Reflector{DoNotReference: true, ExpandedStruct: true, RequiredFromJSONSchemaTags: true}
	var zero T
	raw, err := json.Marshal(ref.Reflect(zero))
	if err != nil {
		panic(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err)
	}
	delete(m, "$schema")
	delete(m, "$id")
	delete(m, "additionalProperties") // adapters add it per protocol
	if req, ok := m["required"].([]any); ok {
		out := make([]string, 0, len(req))
		for _, v := range req {
			out = append(out, fmt.Sprint(v))
		}
		m["required"] = out
	}
	return m
}

// decode unmarshals tool input strictly so the model gets precise feedback.
func decode(input json.RawMessage, v any) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(input, &probe); err != nil {
		return fmt.Errorf("input must be a JSON object: %w", err)
	}
	if bad, ok := probe["_invalid_json"]; ok {
		return fmt.Errorf("arguments were not valid JSON: %s", bad)
	}
	if err := json.Unmarshal(input, v); err != nil {
		return fmt.Errorf("invalid input: %w", err)
	}
	return nil
}

func toJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// ToJSON renders a tool result as indented JSON.
func ToJSON(v any) string { return toJSON(v) }

type funcTool[T any] struct {
	spec provider.ToolSpec
	fn   func(context.Context, Env, T) (string, error)
}

// NewFunc builds a tool from a typed handler; the input schema is derived
// from T's json/jsonschema tags and input is decoded strictly.
func NewFunc[T any](name, description string, fn func(ctx context.Context, env Env, in T) (string, error)) Tool {
	return &funcTool[T]{spec: provider.ToolSpec{Name: name, Description: description, Schema: schemaOf[T]()}, fn: fn}
}

func (f *funcTool[T]) Spec() provider.ToolSpec { return f.spec }

func (f *funcTool[T]) Call(ctx context.Context, env Env, input json.RawMessage) (string, error) {
	var in T
	if err := decode(input, &in); err != nil {
		return "", err
	}
	return f.fn(ctx, env, in)
}
