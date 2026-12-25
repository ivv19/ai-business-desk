package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/experience"
	"pet-grooming-agent/internal/graphicbrief"
	"pet-grooming-agent/internal/graphicdraft"
	"pet-grooming-agent/internal/graphicflow"
	"pet-grooming-agent/internal/graphicimage"
	"pet-grooming-agent/internal/graphicref"
	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/model"
	"pet-grooming-agent/internal/office"
	"pet-grooming-agent/internal/profile"
	"pet-grooming-agent/internal/progress"
	"pet-grooming-agent/internal/retrieval"
	onboarding "pet-grooming-agent/internal/setup"
	"pet-grooming-agent/internal/studio"
)

//go:embed web/*
var assets embed.FS

func page(w http.ResponseWriter, r *http.Request, app *office.App, public *template.Template) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	service, err := app.Published(r.Context())
	if err != nil {
		http.Error(w, "服务页面暂不可用", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if err := public.Execute(w, struct{ Service *office.Service }{service}); err != nil {
		slog.Error("render service page", "error", err)
	}
}

type measuredResponse struct {
	http.ResponseWriter
	status int
}

func (w *measuredResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *measuredResponse) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		res := &measuredResponse{ResponseWriter: w}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(res, r)
		if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
			slog.Info("http request", "method", r.Method, "route", r.Pattern, "status", res.status, "elapsed_ms", time.Since(start).Milliseconds())
		}
	})
}

func run(ctx context.Context) error {
	dsn, password := os.Getenv("DESK_DATABASE_URL"), os.Getenv("DESK_OWNER_PASSWORD")
	if dsn == "" || len(password) < 12 {
		return errors.New("set DESK_DATABASE_URL and DESK_OWNER_PASSWORD (at least 12 characters)")
	}
	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return errors.New("DESK_DATABASE_URL is invalid")
	}
	poolConfig.MaxConns = 16
	setup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(setup, poolConfig)
	if err != nil {
		return errors.New("database connection could not be opened")
	}
	defer pool.Close()
	if err := pool.Ping(setup); err != nil {
		return errors.New("database did not respond; verify address and credentials")
	}
	app, err := office.New(setup, pool, password)
	if err != nil {
		return fmt.Errorf("office initialization: %w", err)
	}
	wechat, wechatSend, wechatSimulated, wechatErr := wechatFromEnvironment()
	if wechatErr != nil {
		slog.Warn("WeChat customer service disabled, verify DESK_WECHAT_KF settings")
	} else if wechat != nil {
		app.SetWeChat(wechat, wechatSend, wechatSimulated)
		slog.Info("WeChat customer service configured", "allow_send", wechatSend, "simulated", wechatSimulated)
	}
	renderer := studio.NewRenderer(os.Getenv("DESK_FFMPEG"), os.Getenv("DESK_CJK_FONT"))
	if renderer == nil {
		slog.Warn("PNG and MP4 exports are unavailable until FFmpeg and a CJK font are configured")
	}
	content, err := studio.New(setup, pool, renderer)
	if err != nil {
		return fmt.Errorf("studio initialization: %w", err)
	}
	configuration, err := onboarding.New(setup, pool)
	if err != nil {
		return fmt.Errorf("onboarding initialization: %w", err)
	}
	trialModel, modelErr := model.New(model.Config{
		BaseURL: os.Getenv("DESK_MODEL_BASE_URL"), APIKey: os.Getenv("DESK_MODEL_API_KEY"),
		Model: os.Getenv("DESK_MODEL_NAME"),
	})
	if modelErr != nil {
		slog.Warn("inquiry model unavailable, trial uses local rules", "error", modelErr)
	}
	configuration.SetTrialModel(trialModel)
	app.SetReplyModel(trialModel)
	graphicModel := trialModel
	graphicAPIKey := strings.TrimSpace(os.Getenv("DESK_GRAPHIC_DEEPSEEK_API_KEY"))
	if graphicAPIKey != "" {
		name := strings.TrimSpace(os.Getenv("DESK_GRAPHIC_DEEPSEEK_MODEL"))
		if name == "" {
			name = "deepseek-flash"
		}
		graphicModel, modelErr = model.New(model.Config{
			BaseURL: "https://api.deepseek.com", APIKey: graphicAPIKey, Model: name, Timeout: graphicbrief.ModelTimeout,
		})
		if modelErr != nil {
			slog.Warn("graphic model unavailable, graphic suggestions use local rules", "error", modelErr)
		} else {
			slog.Info("graphic model configured", "model", name)
		}
	}
	library, err := knowledge.New(setup, pool)
	if err != nil {
		return fmt.Errorf("knowledge initialization: %w", err)
	}
	embeddings, retrievalErr := retrieval.New(os.Getenv("DESK_EMBED_BASE_URL"), os.Getenv("DESK_EMBED_MODEL"))
	if retrievalErr != nil {
		slog.Warn("semantic knowledge search unavailable", "error", retrievalErr)
	}
	library.SetRetrieval(embeddings)
	personalInfo, err := profile.New(setup, pool)
	if err != nil {
		return fmt.Errorf("personal information initialization: %w", err)
	}
	graphicDraft, err := graphicdraft.New(setup, pool)
	if err != nil {
		return fmt.Errorf("graphic draft initialization: %w", err)
	}
	var graphicBackgrounds graphicdraft.BackgroundGenerator
	arkKey := strings.TrimSpace(os.Getenv("DESK_GRAPHIC_ARK_API_KEY"))
	if arkKey == "" {
		arkKey = os.Getenv("ARK_API_KEY")
	}
	if imageClient, err := graphicimage.New(arkKey, os.Getenv("DESK_GRAPHIC_ARK_BASE_URL")); err != nil {
		slog.Warn("graphic background provider unavailable", "error", err)
	} else if imageClient != nil {
		graphicBackgrounds = imageClient
	}
	public, err := template.ParseFS(assets, "web/index.html")
	if err != nil {
		return err
	}
	web, err := fs.Sub(assets, "web")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	app.Register(mux)
	content.Register(mux, app.RequireOwner)
	configuration.Register(mux, app.RequireOwner)
	library.Register(mux, app.RequireOwner)
	progress.New(pool).Register(mux, app.RequireOwner)
	personalInfo.Register(mux, app.RequireOwner)
	experience.New(pool).Register(mux, app.RequireOwner)
	graphicDraft.Register(mux, app.RequireOwner)
	graphicDraft.RegisterBackgrounds(mux, app.RequireOwner, graphicBackgrounds)
	graphicflow.Register(mux, app.RequireOwner, graphicAPIKey)
	graphicref.Register(mux, app.RequireOwner)
	graphicbrief.Register(mux, app.RequireOwner, graphicModel)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { page(w, r, app, public) })
	mux.HandleFunc("GET /desk", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFileFS(w, r, web, "desk.html")
	})
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.Trim(r.URL.Path, "/") {
		case "desk.js", "site.js", "style.css", "onboarding.js", "profile.js", "inbox.js", "inbox.css", "outreach.js",
			"customers.js", "calendar.js", "operations.css", "outreach.css", "consult.css", "consult-detail.css",
			"graphic.js", "graphic-render.js", "graphic-composer.js", "graphic-export.js", "graphic.css", "graphic-demo-coffee.jpg", "graphic-demo-interior.jpg":
			http.ServeFileFS(w, r, web, strings.Trim(r.URL.Path, "/"))
		default:
			http.NotFound(w, r)
		}
	})))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		check, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := pool.Ping(check); err != nil {
			http.Error(w, "database unavailable", 503)
			return
		}
		_, _ = w.Write([]byte("ready\n"))
	})
	addr := os.Getenv("DESK_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	server := &http.Server{Addr: addr, Handler: observe(configuration.Guard(mux, app.RequireOwner)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 * 1024}
	cadenceCtx, stopCadence := context.WithCancel(ctx)
	cadenceDone := make(chan struct{})
	followupDone := make(chan struct{})
	inboxDone := make(chan struct{})
	wechatDone := make(chan struct{})
	go func() {
		defer close(cadenceDone)
		content.RunCadence(cadenceCtx)
	}()
	go func() {
		defer close(followupDone)
		app.RunFollowupSchedule(cadenceCtx)
	}()
	go func() {
		defer close(inboxDone)
		app.RunInboxReplies(cadenceCtx)
	}()
	go func() {
		defer close(wechatDone)
		app.RunWeChat(cadenceCtx)
	}()
	defer func() {
		stopCadence()
		<-cadenceDone
		<-followupDone
		<-inboxDone
		<-wechatDone
	}()
	done := make(chan error, 1)
	go func() {
		slog.Info("operating desk ready", "address", addr)
		done <- server.ListenAndServe()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := server.Shutdown(stop); err != nil {
			_ = server.Close()
			return err
		}
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("operating desk stopped", "error", err)
		os.Exit(1)
	}
}
