package config

import (
	"testing"
	"time"
)

func TestLoadDefaultsDevMode(t *testing.T) {
	t.Setenv("BOT_TK", "")
	t.Setenv("DEV_MODE", "true")
	t.Setenv("LISTEN_ADDR", "")
	t.Setenv("DB_PATH", "")
	t.Setenv("STATIC_DIR", "")
	t.Setenv("CLOCK_DURATION", "")
	t.Setenv("DRAFT_DURATION", "")
	t.Setenv("RECONNECT_WINDOW", "")
	t.Setenv("DEFAULT_RULESET", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() falhou: %v", err)
	}
	if cfg.ListenAddr != ":8080" {
		t.Fatalf("ListenAddr = %q, esperado :8080", cfg.ListenAddr)
	}
	if cfg.StaticDir != "../web" {
		t.Fatalf("StaticDir = %q, esperado ../web", cfg.StaticDir)
	}
	if cfg.ClockDuration != 4*time.Minute {
		t.Fatalf("ClockDuration = %v, esperado 4m", cfg.ClockDuration)
	}
	if cfg.DynamicClockDuration != 3*time.Minute {
		t.Fatalf("DynamicClockDuration = %v, esperado 3m", cfg.DynamicClockDuration)
	}
	if cfg.DraftDuration != 10*time.Second {
		t.Fatalf("DraftDuration = %v, esperado 10s", cfg.DraftDuration)
	}
	if cfg.ReconnectWindow != 30*time.Second {
		t.Fatalf("ReconnectWindow = %v, esperado 30s", cfg.ReconnectWindow)
	}
	if cfg.DefaultRuleset != "brazilian" {
		t.Fatalf("DefaultRuleset = %q, esperado brazilian", cfg.DefaultRuleset)
	}
}

func TestLoadRequiresBotTokenOutsideDev(t *testing.T) {
	t.Setenv("BOT_TK", "")
	t.Setenv("DEV_MODE", "false")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro sem BOT_TK e DEV_MODE=false")
	}
}

func TestLoadInvalidRuleset(t *testing.T) {
	t.Setenv("BOT_TK", "123:ABC")
	t.Setenv("DEFAULT_RULESET", "russian")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro para DEFAULT_RULESET inválido")
	}
}
