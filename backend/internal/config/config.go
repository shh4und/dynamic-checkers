// Package config carrega a configuração do servidor a partir de variáveis de ambiente.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BotToken        string         // BOT_TK (token do bot do Telegram)
	ListenAddr      string         // LISTEN_ADDR (padrão :8080)
	TLSCertFile     string         // TLS_CERT_FILE (opcional: serve HTTPS direto)
	TLSKeyFile      string         // TLS_KEY_FILE
	DBPath          string         // DB_PATH (padrão data/damas-tma.db)
	StaticDir       string         // STATIC_DIR (padrão ../web)
	Location        *time.Location // GAME_TZ (padrão America/Sao_Paulo)
	InitDataTTL          time.Duration  // INITDATA_MAX_AGE (padrão 24h)
	ClockDuration        time.Duration  // CLOCK_DURATION (padrão 4m por jogador no modo clássico)
	DynamicClockDuration time.Duration  // DYNAMIC_CLOCK_DURATION (padrão 3m por jogador no modo dinâmico)
	DraftDuration        time.Duration  // DRAFT_DURATION (padrão 10s para escolha de buff)
	ReconnectWindow time.Duration  // RECONNECT_WINDOW (padrão 30s de tolerância de reconexão)
	DefaultRuleset  string         // DEFAULT_RULESET (padrão brazilian; aceita brazilian|international)
	DevMode         bool           // DEV_MODE (aceita usuário dev sem Telegram)
	LogLevel        string         // LOG_LEVEL (padrão info)
}

func Load() (*Config, error) {
	tzName := env("GAME_TZ", "America/Sao_Paulo")
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		BotToken:        os.Getenv("BOT_TK"),
		ListenAddr:      env("LISTEN_ADDR", ":8080"),
		TLSCertFile:     os.Getenv("TLS_CERT_FILE"),
		TLSKeyFile:      os.Getenv("TLS_KEY_FILE"),
		DBPath:          env("DB_PATH", "data/damas-tma.db"),
		StaticDir:       env("STATIC_DIR", "../web"),
		Location:        loc,
		InitDataTTL:          envDuration("INITDATA_MAX_AGE", 24*time.Hour),
		ClockDuration:        envDuration("CLOCK_DURATION", 4*time.Minute),
		DynamicClockDuration: envDuration("DYNAMIC_CLOCK_DURATION", 3*time.Minute),
		DraftDuration:        envDuration("DRAFT_DURATION", 10*time.Second),
		ReconnectWindow: envDuration("RECONNECT_WINDOW", 30*time.Second),
		DefaultRuleset:  strings.ToLower(strings.TrimSpace(env("DEFAULT_RULESET", "brazilian"))),
		DevMode:         os.Getenv("DEV_MODE") == "true",
		LogLevel:        env("LOG_LEVEL", "info"),
	}

	if cfg.BotToken == "" && !cfg.DevMode {
		return nil, errors.New("BOT_TK é obrigatório (ou DEV_MODE=true para desenvolvimento)")
	}
	if cfg.DefaultRuleset != "brazilian" && cfg.DefaultRuleset != "international" {
		return nil, fmt.Errorf("DEFAULT_RULESET inválido: %q (use brazilian ou international)", cfg.DefaultRuleset)
	}
	if cfg.ClockDuration <= 0 {
		return nil, errors.New("CLOCK_DURATION deve ser positivo")
	}
	if cfg.DynamicClockDuration <= 0 {
		return nil, errors.New("DYNAMIC_CLOCK_DURATION deve ser positivo")
	}
	if cfg.DraftDuration <= 0 {
		return nil, errors.New("DRAFT_DURATION deve ser positivo")
	}
	if cfg.ReconnectWindow <= 0 {
		return nil, errors.New("RECONNECT_WINDOW deve ser positivo")
	}
	return cfg, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return d
	}
	return def
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return n
	}
	return def
}
