// Comando server inicia o backend HTTP/WebSocket do Telegram Mini App de Damas.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
	"damas-tma/internal/config"
	"damas-tma/internal/httpapi"
	"damas-tma/internal/room"
	"damas-tma/internal/storage"
)

func main() {
	if err := run(); err != nil {
		slog.Error("servidor encerrado com erro", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("carregar configuração: %w", err)
	}

	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)

	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return errors.New("TLS_CERT_FILE e TLS_KEY_FILE devem ser definidos juntos")
	}

	signalCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	store, err := storage.Open(signalCtx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("abrir storage SQLite (%s): %w", cfg.DBPath, err)
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			log.Warn("erro ao fechar SQLite", "err", closeErr)
		}
	}()

	mgr := room.NewManager(checkers.New, store, room.Options{
		ClassicClockDuration: cfg.ClockDuration,
		DynamicClockDuration: cfg.DynamicClockDuration,
		DraftDuration:        cfg.DraftDuration,
		ReconnectWindow:      cfg.ReconnectWindow,
		DefaultRuleset:       checkers.Ruleset(cfg.DefaultRuleset),
		Logger:          log,
		Now: func() time.Time {
			if cfg.Location != nil {
				return time.Now().In(cfg.Location)
			}
			return time.Now()
		},
	})
	defer mgr.Close()

	validator := auth.NewValidator(cfg.BotToken, cfg.InitDataTTL)
	api := httpapi.New(mgr, validator, cfg.StaticDir, cfg.DevMode, log)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			log.Info("iniciando servidor HTTPS/WSS",
				"addr", cfg.ListenAddr,
				"dev_mode", cfg.DevMode,
				"default_ruleset", cfg.DefaultRuleset,
			)
			errCh <- srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
			return
		}
		log.Info("iniciando servidor HTTP/WS",
			"addr", cfg.ListenAddr,
			"dev_mode", cfg.DevMode,
			"default_ruleset", cfg.DefaultRuleset,
		)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case serveErr := <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("servidor HTTP falhou: %w", serveErr)
		}
		return nil

	case <-signalCtx.Done():
		log.Info("sinal de encerramento recebido; iniciando shutdown gracioso")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
		log.Warn("shutdown HTTP excedeu prazo ou retornou erro", "err", shutdownErr)
		_ = srv.Close()
	}

	if serveErr := <-errCh; serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("erro no término do servidor HTTP: %w", serveErr)
	}

	log.Info("servidor encerrado com sucesso")
	return nil
}

func newLogger(levelStr string) *slog.Logger {
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
}
