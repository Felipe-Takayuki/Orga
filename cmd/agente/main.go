// Command agente sobe o organizador de tarefas: bot do Telegram, dashboard web
// e scheduler de lembretes, tudo compartilhando um banco SQLite local.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"agente-tarefas/internal/agent"
	"agente-tarefas/internal/config"
	"agente-tarefas/internal/planner"
	"agente-tarefas/internal/scheduler"
	"agente-tarefas/internal/store"
	"agente-tarefas/internal/telegram"
	"agente-tarefas/internal/web"
)

const version = "0.1.0"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		os.Exit(1)
	}
}

func run() error {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "serve":
		return serve()
	case "migrate":
		return migrate()
	case "backup":
		return backup()
	case "version", "-v", "--version":
		fmt.Printf("agente %s\n", version)
		return nil
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("subcomando desconhecido: %q", cmd)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `agente %s — organizador de tarefas

uso:
  agente serve     sobe bot, dashboard e scheduler (padrão)
  agente migrate   aplica as migrations pendentes e sai
  agente backup    gera um backup do banco em BACKUP_DIR e sai
  agente version   mostra a versão

Variáveis de ambiente principais:
  TELEGRAM_BOT_TOKEN, TELEGRAM_ALLOWED_USER_ID, OPENROUTER_API_KEY,
  DASHBOARD_PASSWORD, SESSION_SECRET, DOMAIN, TZ, DB_PATH, BACKUP_DIR,
  LISTEN_ADDR, LOG_LEVEL
`, version)
}

func newLogger(cfg *config.Config) *slog.Logger {
	h := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel})
	return slog.New(h)
}

func openStore(ctx context.Context, cfg *config.Config) (*store.Store, error) {
	st, err := store.Open(ctx, cfg.DBPath, cfg.Location)
	if err != nil {
		return nil, fmt.Errorf("abrir banco: %w", err)
	}
	if err := st.Migrate(ctx); err != nil {
		st.Close()
		return nil, fmt.Errorf("migrar banco: %w", err)
	}
	return st, nil
}

func migrate() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	log.Info("migrations aplicadas", "banco", cfg.DBPath)
	return nil
}

func backup() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	st, err := store.Open(ctx, cfg.DBPath, cfg.Location)
	if err != nil {
		return fmt.Errorf("abrir banco: %w", err)
	}
	defer st.Close()

	name := fmt.Sprintf("app-%s.db", time.Now().In(cfg.Location).Format("20060102-150405"))
	dest := filepath.Join(cfg.BackupDir, name)
	if err := st.Backup(ctx, dest); err != nil {
		return err
	}
	log.Info("backup gerado", "arquivo", dest)
	return nil
}

func serve() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	log.Info("banco pronto", "caminho", cfg.DBPath, "fuso", cfg.Location.String())

	// Cliente do LLM e agente.
	llm := agent.NewClient(cfg.OpenRouterAPIKey, cfg.OpenRouterBaseURL, cfg.OpenRouterModels, log)
	if cfg.OpenRouterAPIKey == "" {
		log.Warn("OPENROUTER_API_KEY ausente; o bot responderá só comandos rápidos")
	}
	ag := agent.New(st, llm, cfg.Location, log)

	// Canal de notificação (Telegram). Sem token, o dashboard sobe sozinho.
	var (
		botSvc   *telegram.Service
		notifier scheduler.Notifier
	)
	if cfg.TelegramToken != "" {
		botSvc, err = telegram.New(cfg, ag, st, log)
		if err != nil {
			return err
		}
		notifier = botSvc
	} else {
		log.Warn("TELEGRAM_BOT_TOKEN ausente; bot e lembretes automáticos desativados")
	}

	// Dashboard web.
	webSrv, err := web.New(cfg, st, log)
	if err != nil {
		return err
	}
	webSrv.SetAgent(ag)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Info("dashboard ouvindo", "endereço", cfg.ListenAddr, "domínio", cfg.Domain)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("falha no dashboard", "erro", err)
			stop()
		}
	}()

	if botSvc != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			botSvc.Start(ctx)
		}()

		if notifier != nil {
			p := planner.New(st, cfg.Location)
			sch := scheduler.New(st, p, notifier, cfg.Location, log, time.Minute)
			wg.Add(1)
			go func() {
				defer wg.Done()
				sch.Run(ctx)
			}()
		}
	}

	<-ctx.Done()
	log.Info("encerrando…")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Warn("desligamento do dashboard incompleto", "erro", err)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Warn("tempo esgotado esperando goroutines")
	}
	log.Info("até logo")
	return nil
}
