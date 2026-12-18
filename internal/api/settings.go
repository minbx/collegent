package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/settings"
	"github.com/minbx/collegent/internal/store"
)

// listEndpoints is the run-form view: which endpoints are usable and their
// known models. Keys are never included.
func (s *Server) listEndpoints(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	eps := s.Endpoints.List()
	out := make([]EndpointInfo, 0, len(eps))
	for _, ep := range eps {
		info := EndpointInfo{
			ID: ep.ID, Name: ep.Name, Protocol: string(ep.Protocol), Available: ep.Available(), Models: []ModelInfo{},
			CanListModels: ep.Protocol == config.ProtoOpenAIChat && ep.Available(),
			EffortLevels:  effortLevels(ep.Protocol),
		}
		for _, m := range ep.Models {
			info.Models = append(info.Models, ModelInfo{ID: m.ID, Protocol: string(m.Protocol), PriceInput: m.Price.Input, PriceOutput: m.Price.Output, Vision: m.Vision,
				Effort: m.Effort, EffortLevels: effortLevels(ep.ProtocolOf(m.ID))})
		}
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, out)
}

func toSettings(v settings.View) EndpointSettings {
	es := EndpointSettings{
		ID: v.ID, Name: v.Name, Protocol: string(v.Protocol), BaseURL: v.BaseURL, Headers: v.Headers,
		MaxConcurrency: v.MaxConcurrency, FirstParty: v.FirstParty, RefusalFallback: v.RefusalFallback,
		SessionHeader: v.SessionHeader, Billing: v.BillingMode(), MonthlyFee: v.MonthlyFee, Models: []ModelSettings{}, HasKey: v.HasKey, KeyHint: v.KeyHint,
	}
	if es.Headers == nil {
		es.Headers = map[string]string{}
	}
	for _, m := range v.Models {
		es.Models = append(es.Models, ModelSettings{
			ID: m.ID, Protocol: string(m.Protocol), BaseURL: m.BaseURL, MaxTokens: m.MaxTokens, ContextTokens: m.ContextTokens, Effort: m.Effort,
			Reasoning: m.ReasoningField, Vision: m.Vision, PriceIn: m.Price.Input, PriceOut: m.Price.Output, PriceRead: m.Price.CacheRead,
		})
	}
	return es
}

func fromSettings(es EndpointSettings) config.Endpoint {
	ep := config.Endpoint{
		ID: es.ID, Name: es.Name, Protocol: config.Protocol(es.Protocol), BaseURL: es.BaseURL, Headers: es.Headers,
		MaxConcurrency: es.MaxConcurrency, FirstParty: es.FirstParty, RefusalFallback: es.RefusalFallback,
		SessionHeader: es.SessionHeader, Billing: es.Billing, MonthlyFee: es.MonthlyFee,
	}
	for _, m := range es.Models {
		ep.Models = append(ep.Models, config.Model{
			ID: m.ID, Protocol: config.Protocol(m.Protocol), BaseURL: m.BaseURL, MaxTokens: m.MaxTokens, ContextTokens: m.ContextTokens, Effort: m.Effort,
			ReasoningField: m.Reasoning, Vision: m.Vision, Price: config.Price{Input: m.PriceIn, Output: m.PriceOut, CacheRead: m.PriceRead},
		})
	}
	return ep
}

func (s *Server) listEndpointSettings(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	views := s.Endpoints.Views()
	out := make([]EndpointSettings, 0, len(views))
	for _, v := range views {
		out = append(out, toSettings(v))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) saveEndpoint(w http.ResponseWriter, r *http.Request, create bool) {
	var req SaveEndpointRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if !create {
		req.Endpoint.ID = r.PathValue("id")
	}
	action := settings.KeyAction(req.KeyAction)
	switch action {
	case "":
		action = settings.KeyKeep
	case settings.KeyKeep, settings.KeySet, settings.KeyClear:
	default:
		writeErr(w, http.StatusBadRequest, "Invalid key_action")
		return
	}
	err := s.Endpoints.Save(r.Context(), settings.Input{Endpoint: fromSettings(req.Endpoint), KeyAction: action, APIKey: req.APIKey}, create)
	switch {
	case errors.Is(err, settings.ErrInvalid):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), settings.ErrInvalid.Error()+": "))
		return
	case errors.Is(err, settings.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Endpoint not found")
		return
	case err != nil:
		s.internal(w, err)
		return
	}
	for _, v := range s.Endpoints.Views() {
		if v.ID == req.Endpoint.ID || (create && v.ID == strings.TrimSpace(req.Endpoint.ID)) {
			writeJSON(w, http.StatusOK, toSettings(v))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) createEndpoint(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.saveEndpoint(w, r, true)
}

func (s *Server) updateEndpoint(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.saveEndpoint(w, r, false)
}

func (s *Server) deleteEndpoint(w http.ResponseWriter, r *http.Request, _ auth.User) {
	err := s.Endpoints.Delete(r.Context(), r.PathValue("id"))
	if errors.Is(err, settings.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Endpoint not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type echoInput struct {
	Text string `json:"text"`
}

// testEndpoint makes one small request that offers a tool and checks the
// model calls it, so tool-use support is verified, not just connectivity.
func (s *Server) testEndpoint(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req TestEndpointRequest
	if !decodeBody(w, r, &req) {
		return
	}
	ep, ok := s.Endpoints.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "Endpoint not found")
		return
	}
	if !ep.Available() {
		writeJSON(w, http.StatusOK, TestEndpointResult{Error: "还没有设置 API Key"})
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" && len(ep.Models) > 0 {
		model = ep.Models[0].ID
	}
	if model == "" {
		writeErr(w, http.StatusBadRequest, "Choose the model to test")
		return
	}
	spec := provider.ToolSpec{Name: "echo", Description: "Echo the given text back.", Schema: map[string]any{
		"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []string{"text"},
	}}
	sid, _, _ := auth.NewToken()
	sess, err := provider.New(ep, provider.SessionConfig{Model: ep.Model(model), Tools: []provider.ToolSpec{spec}, SessionID: "connectivity-test-" + sid[:12]})
	if err != nil {
		writeJSON(w, http.StatusOK, TestEndpointResult{Error: err.Error()})
		return
	}
	sess.AddUserText(`This is a connectivity test. Call the echo tool once with text "ping", and do nothing else.`)
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	release, err := s.Endpoints.Acquire(ctx, ep.ID)
	if err != nil {
		writeJSON(w, http.StatusOK, TestEndpointResult{Error: err.Error()})
		return
	}
	defer release()
	start := time.Now()
	turn, err := sess.Next(ctx, func(provider.Delta) {})
	res := TestEndpointResult{LatencyMS: time.Since(start).Milliseconds()}
	if err != nil {
		res.Error = err.Error()
		writeJSON(w, http.StatusOK, res)
		return
	}
	res.OK, res.Text = true, turn.Text
	for _, c := range turn.ToolCalls {
		var in echoInput
		if c.Name == "echo" && json.Unmarshal(c.Input, &in) == nil {
			res.ToolCall = true
		}
	}
	if turn.Stop == core.StopRefusal {
		res.Error = "模型拒绝了测试请求：" + turn.StopDetail
	}
	if res.Error == "" {
		ok, text := probeVision(ctx, ep, ep.Model(model))
		res.Vision, res.VisionText = &ok, text
	}
	writeJSON(w, http.StatusOK, res)
}

// probeVision shows the model a picture of one colour and asks which it is.
func probeVision(ctx context.Context, ep config.Endpoint, m config.Model) (bool, string) {
	colors := []struct {
		name string
		c    color.RGBA
	}{{"red", color.RGBA{220, 30, 30, 255}}, {"green", color.RGBA{30, 170, 60, 255}}, {"blue", color.RGBA{30, 70, 220, 255}}, {"yellow", color.RGBA{240, 210, 20, 255}}}
	pick := colors[time.Now().UnixNano()%int64(len(colors))]
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(img, img.Bounds(), &image.Uniform{pick.c}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return false, err.Error()
	}
	m.Vision = true // send the picture whatever the setting says
	sid, _, _ := auth.NewToken()
	sess, err := provider.New(ep, provider.SessionConfig{Model: m, SessionID: "vision-test-" + sid[:12]})
	if err != nil {
		return false, err.Error()
	}
	sess.AddUserContent("This is a test. What colour fills this picture? Answer with one English word: red, green, blue or yellow.", []provider.Image{{MediaType: "image/png", Data: buf.Bytes()}})
	turn, err := sess.Next(ctx, func(provider.Delta) {})
	if err != nil {
		return false, err.Error()
	}
	answer := strings.TrimSpace(turn.Text)
	return strings.Contains(strings.ToLower(answer), pick.name), answer
}

// listProviderModels queries an OpenAI-compatible endpoint's /models and
// turns each entry into a suggested model configuration. Providers that
// publish extended metadata (protocol per model, base URL, prices, tool
// support, reasoning field — as OpenCode does) get it pre-filled.
func (s *Server) listProviderModels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ep, ok := s.Endpoints.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "Endpoint not found")
		return
	}
	if ep.Protocol != config.ProtoOpenAIChat || !ep.Available() {
		writeErr(w, http.StatusBadRequest, "Only openai-chat endpoints with a key can list models")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(ep.BaseURL, "/")+"/models", nil)
	req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	req.Header.Set("User-Agent", provider.UserAgent)
	for k, v := range ep.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "Cannot reach the provider: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("The provider returned HTTP %d", resp.StatusCode))
		return
	}
	var body struct {
		Data []providerModel `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadGateway, "Could not read the model list from the provider")
		return
	}
	ids := map[string]bool{}
	for _, m := range body.Data {
		ids[m.ID] = true
	}
	out := make([]ModelSuggestion, 0, len(body.Data))
	for _, m := range body.Data {
		if !ids[m.Name] {
			m.Name = "" // an alias is only skipped when its target is listed too
		}
		if m.ID != "" {
			out = append(out, suggestModel(ep, m))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Supported != out[j].Supported {
			return out[i].Supported
		}
		return out[i].Model.ID < out[j].Model.ID
	})
	writeJSON(w, http.StatusOK, out)
}

type providerAPI struct {
	BaseURL       string `json:"base_url"`
	Compatibility struct {
		ReasoningField string `json:"reasoning_field"`
	} `json:"compatibility"`
}

type providerModel struct {
	ID           string                 `json:"id"`
	API          map[string]providerAPI `json:"api"`
	Capabilities struct {
		Tools *struct {
			Supported bool `json:"supported"`
		} `json:"tools"`
		// Mistral's model cards.
		CompletionChat  *bool `json:"completion_chat"`
		FunctionCalling *bool `json:"function_calling"`
		Vision          bool  `json:"vision"`
	} `json:"capabilities"`
	// OpenCode lists input modalities ("text", "image/png"…).
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	// Mistral lists each alias (…-latest) as its own entry whose name is
	// the dated model it points to.
	Name        string `json:"name"`
	Deprecation string `json:"deprecation"`
	Archived    bool   `json:"archived"`
	Cost        struct {
		Text struct {
			Input struct {
				Price float64 `json:"price"`
				Cache struct {
					Read float64 `json:"read"`
				} `json:"cache"`
			} `json:"input"`
			Output struct {
				Price float64 `json:"price"`
			} `json:"output"`
		} `json:"text"`
	} `json:"cost"`
}

var apiLabels = map[string]string{"responses": "OpenAI Responses", "generate-content": "Google Gemini"}

func suggestModel(ep config.Endpoint, m providerModel) ModelSuggestion {
	ms := ModelSettings{ID: m.ID, PriceIn: m.Cost.Text.Input.Price, PriceOut: m.Cost.Text.Output.Price, PriceRead: m.Cost.Text.Input.Cache.Read,
		Vision: m.Capabilities.Vision || slices.ContainsFunc(m.Modalities.Input, func(x string) bool { return strings.HasPrefix(x, "image") })}
	sug := ModelSuggestion{Model: ms, Supported: true}
	caps := m.Capabilities
	switch {
	case caps.CompletionChat != nil && !*caps.CompletionChat:
		sug.Supported, sug.Note = false, "不是对话模型"
		return sug
	case (caps.Tools != nil && !caps.Tools.Supported) || (caps.FunctionCalling != nil && !*caps.FunctionCalling):
		sug.Supported, sug.Note = false, "不支持工具调用，不能用作智能体"
		return sug
	case m.Archived:
		sug.Supported, sug.Note = false, "已归档"
		return sug
	case m.Name != "" && m.Name != m.ID && caps.FunctionCalling != nil:
		// Only the dated model is imported, so a run records exactly
		// which model it used even after the alias moves on.
		sug.Supported, sug.Note = false, "别名，指向 "+m.Name+"（已导入该型号）"
		return sug
	}
	if t, err := time.Parse(time.RFC3339, m.Deprecation); err == nil {
		if t.Before(time.Now()) {
			sug.Supported, sug.Note = false, "已于 "+t.Format("2006-01-02")+" 停用"
			return sug
		}
		sug.Note = "将于 " + t.Format("2006-01-02") + " 停用"
	}
	if len(m.API) == 0 {
		return sug // plain OpenAI-style listing: same protocol and base URL as the endpoint
	}
	base := strings.TrimRight(ep.BaseURL, "/")
	if a, ok := m.API["chat-completions"]; ok {
		if b := strings.TrimRight(a.BaseURL, "/"); b != "" && b != base {
			sug.Model.BaseURL = b
		}
		sug.Model.Reasoning = a.Compatibility.ReasoningField
		return sug
	}
	if a, ok := m.API["messages"]; ok {
		// The Anthropic SDK appends /v1/messages itself.
		sug.Model.Protocol = string(config.ProtoAnthropic)
		sug.Model.BaseURL = strings.TrimSuffix(strings.TrimRight(a.BaseURL, "/"), "/v1")
		sug.Note = "使用 Anthropic 协议（已自动设置）"
		return sug
	}
	var names []string
	for k := range m.API {
		if l, ok := apiLabels[k]; ok {
			k = l
		}
		names = append(names, k)
	}
	sort.Strings(names)
	sug.Supported, sug.Note = false, "使用 "+strings.Join(names, "、")+" 协议，平台暂不支持"
	return sug
}

// ---- teams ----

func (s *Server) listTeams(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	teams, err := s.Store.ListTeams(r.Context(), project)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, teams)
}

func (s *Server) getTeam(w http.ResponseWriter, r *http.Request, _ auth.User) {
	t, err := s.Store.GetTeam(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Team not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func normalizeTeam(in *TeamInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 40 {
		return errors.New("团队名称不能为空，且不超过 40 个字符")
	}
	in.Config.Topology = core.TopologyHierarchical
	trim := func(a *core.AgentConfig) {
		a.Name, a.Endpoint, a.Model, a.Duty = strings.TrimSpace(a.Name), strings.TrimSpace(a.Endpoint), strings.TrimSpace(a.Model), strings.TrimSpace(a.Duty)
	}
	trim(&in.Config.Leader)
	for i := range in.Config.Members {
		trim(&in.Config.Members[i])
	}
	if err := prompts.CheckDuties(in.Config); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), prompts.ErrInvalid.Error()+": "))
	}
	return orchestrator.ValidateTeam(in.Config)
}

func (s *Server) createTeam(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in TeamInput
	if !decodeBody(w, r, &in) {
		return
	}
	if err := normalizeTeam(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	project, ok := s.projectFor(w, r, in.ProjectID)
	if !ok {
		return
	}
	t, err := s.Store.CreateTeam(r.Context(), project, in.Name, in.Config)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "This project already has a team with this name")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	s.recordDuties(r, u, t, core.TeamConfig{})
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) updateTeam(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in TeamInput
	if !decodeBody(w, r, &in) {
		return
	}
	if err := normalizeTeam(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	before, _ := s.Store.GetTeam(r.Context(), r.PathValue("id"))
	t, err := s.Store.UpdateTeam(r.Context(), r.PathValue("id"), in.Name, in.Config)
	if err == nil {
		s.recordDuties(r, u, t, before.Config)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Team not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "A team with this name already exists")
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, t)
	}
}

func (s *Server) deleteTeam(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := s.Store.DeleteTeam(r.Context(), r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "Team not found")
			return
		}
		s.internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// effortLevels is never nil, so the client always gets a list.
func effortLevels(p config.Protocol) []string {
	if l := config.EffortLevels(p); l != nil {
		return l
	}
	return []string{}
}
