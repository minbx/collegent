// Command server runs the API, WebSocket gateway and agent orchestrator.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/minbx/collegent/internal/plugins"
	"github.com/minbx/collegent/internal/provider"

	"github.com/minbx/collegent/internal/api"
	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/health"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/runlimits"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/settings"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/vault"
)

func main() {
	health.RunIfRequested("http://127.0.0.1:8080/api/health")
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	startedAt := time.Now()
	cfg := config.FromEnv()

	// A signal leads to the graceful shutdown path further down.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.ModelStallSec > 0 {
		provider.StallTimeout = time.Duration(cfg.ModelStallSec) * time.Second
	}
	box, err := secret.Load(cfg.AppSecret, cfg.SecretFile)
	if err != nil {
		return err
	}

	openCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	st, err := store.Open(openCtx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		return err
	}
	defer st.Close()
	// Runs the previous process left "running" were interrupted by the
	// restart. They are picked up again below, once the platform is ready.
	interrupted, err := st.MarkInterruptedRuns(ctx)
	if err != nil {
		return err
	}
	if len(interrupted) > 0 {
		log.Warn("runs interrupted by the restart; they will be resumed", "count", len(interrupted))
	}
	// Missions whose runs all ended (including those just marked failed)
	// are finished, so their whiteboards enter the knowledge base.
	if err := st.FinishIdleMissions(ctx); err != nil {
		return err
	}
	if n, err := st.MarkInterruptedConversations(ctx); err != nil {
		return err
	} else if n > 0 {
		log.Warn("marked interrupted conversation replies", "count", n)
	}

	endpoints, err := settings.New(ctx, st, box, cfg.EndpointsFile, log)
	if err != nil {
		return err
	}
	for _, ep := range endpoints.List() {
		log.Info("endpoint", "id", ep.ID, "protocol", ep.Protocol, "available", ep.Available(), "models", len(ep.Models))
	}

	toolCfg, err := toolcfg.New(ctx, st, box, cfg.SearxngURL, cfg.FetcherURL, st, log)
	if err != nil {
		return err
	}

	// Per-run limits: the environment supplies the defaults, the web UI the
	// values in force (read at the start of every run).
	runLimits, err := runlimits.New(ctx, st, runlimits.Limits{MaxTurns: cfg.MaxTurns, LeaderMaxTurns: cfg.MaxTurns * 3, TimeoutMinutes: cfg.RunTimeoutMin, AttachmentTTLHours: runlimits.DefaultAttachmentTTLHours})
	if err != nil {
		return err
	}

	sandboxes := sandbox.NewClient(cfg.SandboxURL)
	promptCfg, err := prompts.New(ctx, st)
	if err != nil {
		return err
	}
	layers := prompts.NewLayers(st, promptCfg)
	remotes, err := remote.New(ctx, st, box, log)
	if err != nil {
		return err
	}
	defer remotes.Close()
	pluginMgr, err := plugins.New(ctx, st, box, log)
	if err != nil {
		return err
	}
	defer pluginMgr.Close()
	vaults, err := vault.New(ctx, st, box, log)
	if err != nil {
		return err
	}
	defer vaults.Close()
	vaults.Start(ctx)

	bus := eventbus.New()
	mods, err := modules(st, sandboxes, toolCfg, vaults, remotes, pluginMgr, log)
	if err != nil {
		return err
	}
	runner := orchestrator.New(orchestrator.Options{
		Store: st, Bus: bus, Endpoints: endpoints, Tools: toolCfg, Files: sandboxes, Prompts: promptCfg, Modules: mods, Layers: layers,
		MaxTurns: cfg.MaxTurns, RunTimeout: time.Duration(cfg.RunTimeoutMin) * time.Minute,
		Limits: func() (int, int, time.Duration) {
			l := runLimits.Get()
			return l.MaxTurns, l.LeaderMaxTurns, time.Duration(l.TimeoutMinutes) * time.Minute
		},
		TurnsUnlimited: func() bool { return runLimits.Get().TurnsUnlimited },
		RestartPolicy: func() (string, time.Duration) {
			l := runLimits.Get()
			return l.RestartResume, time.Duration(l.ResumeWithinMinutes) * time.Minute
		},
		Log: log,
	})

	apiServer := &api.Server{Store: st, Bus: bus, Runner: runner, Endpoints: endpoints, Tools: toolCfg, Sandbox: sandboxes, Prompts: promptCfg, Layers: layers, Native: remotes, Modules: mods, Limits: runLimits, Log: log}
	apiServer.Chats = orchestrator.NewChatManager(runner, st, func(ctx context.Context) (core.CommanderModel, error) {
		var cm core.CommanderModel
		err := st.GetSetting(ctx, "commander", &cm)
		return cm, err
	})
	apiServer.Chats.SetAdminCheck(func(ctx context.Context, userID string) bool {
		u, err := st.GetUser(ctx, userID)
		return err == nil && u.Role == auth.RoleAdmin && !u.Disabled
	})
	if err := apiServer.Init(ctx); err != nil {
		return err
	}
	// Conversations from before titles were generated still carry their
	// first message; let the Commander's model name them.
	if ids, err := st.ListConversationsToTitle(ctx); err != nil {
		log.Warn("list conversations to title", "err", err)
	} else if len(ids) > 0 {
		apiServer.Chats.RetitlePlaceholders(ids)
	}
	apiServer.Chats.LabelMissionsSoon() // tasks from before labels existed
	runner.StartModules(ctx)            // their cleaning up and catching up (the dossier: team runs from before it)
	// The runs a restart interrupted go back to work on their own, once the
	// platform itself is listening again. It may not hold up the start.
	{
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			runner.RecoverAfterRestart(ctx, interrupted)
			// End notices of missions that finished while the previous
			// process was going down never reached their conversation.
			apiServer.Chats.RecoverMissionNotices(ctx)
		}()
	}
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = st.DeleteExpiredSessions(ctx)
				_, _ = st.DeleteStaleAttachments(ctx, runLimits.Get().AttachmentTTLHours)
			}
		}
	}()

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: apiServer.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		log.Info("server listening", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
		close(errc)
	}()
	// One platform notice per successful start, written only once /api/health
	// answers. It is not a run event: it belongs to the process itself.
	go recordStartupNotice(ctx, log, st, runner, runLimits, ln.Addr(), startedAt, interrupted)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	runner.Shutdown(15 * time.Second)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// recordStartupNotice writes the one platform notice for this process start.
// It waits until /api/health answers, so the notice only appears once the
// server really serves requests; one row per start means restarts never
// replay older notices.
func recordStartupNotice(ctx context.Context, log *slog.Logger, st *store.Store, runner *orchestrator.Runner, limits *runlimits.Store, addr net.Addr, startedAt time.Time, interrupted []string) {
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		log.Warn("startup notice: bad listen address", "addr", addr.String(), "err", err)
		return
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	healthURL := "http://" + net.JoinHostPort(host, port) + "/api/health"
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
		resp, err := client.Get(healthURL)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Since(startedAt) > 60*time.Second {
			log.Warn("startup notice: health never answered", "url", healthURL)
			return
		}
	}
	// Interrupted runs are proof of a restart (a deploy, a crash); without
	// them this is a cold start.
	reason := "cold"
	prev, prevErr := st.LatestStartupNotice(ctx)
	if prevErr != nil && !errors.Is(prevErr, store.ErrNotFound) {
		log.Warn("startup notice: read previous", "err", prevErr)
	}
	if len(interrupted) > 0 {
		reason = "restart"
	}
	n, err := st.RecordStartupNotice(ctx, store.StartupNotice{
		StartedAt: startedAt,
		PID:       os.Getpid(),
		Reason:    reason,
		Recovered: len(interrupted),
	})
	if err != nil {
		log.Warn("startup notice", "err", err)
		return
	}
	log.Info("startup notice recorded", "id", n.ID, "reason", reason, "recovered", len(interrupted))
	// Once per process start, after the notice exists: the Commander's report
	// is an extra, never a reason for the start to fail.
	startupBriefOnce.Do(func() {
		announceStartup(ctx, log, st, runner, n, prev, prevErr, limits.Get())
	})
}

// startupCommanderSetting is the app_settings switch for the Commander's
// one-line report about a start: true unless an admin turned it off.
const startupCommanderSetting = "startup.commander_notice"

// startupBriefOnce makes "one Commander call per process start" explicit.
var startupBriefOnce sync.Once

// announceStartup asks the Commander to tell the user about this start. It is
// one model call without a conversation: nothing enters a chat log, no run or
// mission is touched and no tool is called. A failure is logged and dropped —
// the notice is already written and must never depend on a model.
func announceStartup(ctx context.Context, log *slog.Logger, st *store.Store, runner *orchestrator.Runner, notice, previous store.StartupNotice, previousErr error, limits runlimits.Limits) {
	if !startupCommanderNoticeEnabled(ctx, log, st) {
		log.Info("startup notice: Commander report disabled", "setting", startupCommanderSetting)
		return
	}
	// A start seconds after the previous one is a crash loop: the container's
	// restart policy keeps replacing a process that dies. One report is enough, and every
	// call costs money.
	if previousErr == nil && time.Since(previous.CreatedAt) < 10*time.Second {
		log.Info("startup notice: previous start was less than 10s ago, not asking the Commander again", "previous", previous.ID)
		return
	}
	var cm core.CommanderModel
	if err := st.GetSetting(ctx, "commander", &cm); err != nil || cm.Endpoint == "" || cm.Model == "" {
		log.Warn("startup notice: no Commander model to report with", "err", err)
		return
	}
	briefCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	began := time.Now()
	note, usage, cost, err := runner.StartupNote(briefCtx, cm, orchestrator.StartupBrief{
		StartedAt:      notice.StartedAt,
		Reason:         notice.Reason,
		Recovered:      notice.Recovered,
		MaxTurns:       limits.MaxTurns,
		LeaderMaxTurns: limits.LeaderMaxTurns,
		TurnsUnlimited: limits.TurnsUnlimited,
		TimeoutMinutes: limits.TimeoutMinutes,
	})
	tokens := usage.InputTokens + usage.OutputTokens
	saveCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if err != nil {
		log.Warn("startup notice: Commander report failed", "notice", notice.ID, "err", err)
		if e := st.SetStartupCommanderNote(saveCtx, notice.ID, "", cm.Model, 0, 0, err.Error()); e != nil {
			log.Warn("startup notice: save Commander error", "notice", notice.ID, "err", e)
		}
		return
	}
	if err := st.SetStartupCommanderNote(saveCtx, notice.ID, note, cm.Model, tokens, cost, ""); err != nil {
		log.Warn("startup notice: save Commander report", "notice", notice.ID, "err", err)
		return
	}
	log.Info("startup notice: Commander reported", "notice", notice.ID, "chars", len([]rune(note)),
		"tokens", tokens, "cost_usd", cost, "ms", time.Since(began).Milliseconds())
}

// startupCommanderNoticeEnabled reads the app_settings switch; true when the
// row is absent (or unreadable, which keeps the documented default).
func startupCommanderNoticeEnabled(ctx context.Context, log *slog.Logger, st *store.Store) bool {
	var enabled bool
	switch err := st.GetSetting(ctx, startupCommanderSetting, &enabled); {
	case err == nil:
		return enabled
	case errors.Is(err, store.ErrNotFound):
		return true
	default:
		log.Warn("startup notice: read switch", "setting", startupCommanderSetting, "err", err)
		return true
	}
}
