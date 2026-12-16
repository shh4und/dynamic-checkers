package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
)

func TestStoreLifecycleAndStats(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "sub", "damas.db")

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open falhou: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// Verifica PRAGMAs essenciais (WAL e foreign_keys).
	var journalMode string
	if err := st.db.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("esperava journal_mode=wal, obteve %q", journalMode)
	}
	var fk int
	if err := st.db.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("esperava foreign_keys=1, obteve %d", fk)
	}

	// Usuário inexistente retorna ErrNotFound.
	if _, err := st.GetUserStats(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("esperava ErrNotFound, obteve %v", err)
	}

	ana := auth.User{ID: 101, FirstName: "Ana", LastName: "Silva", Username: "anasilva"}
	bruno := auth.User{ID: 202, FirstName: "Bruno", Username: "bruno"}

	if err := st.UpsertUser(ctx, ana); err != nil {
		t.Fatalf("UpsertUser ana: %v", err)
	}
	if err := st.UpsertUser(ctx, bruno); err != nil {
		t.Fatalf("UpsertUser bruno: %v", err)
	}

	// Atualiza perfil da Ana sem perder contadores futuros.
	anaUpdated := ana
	anaUpdated.Username = "ana_pro"
	if err := st.UpsertUser(ctx, anaUpdated); err != nil {
		t.Fatalf("UpsertUser anaUpdated: %v", err)
	}

	t0 := time.Unix(1700000000, 0)
	// Partida 1: Ana (white) vence Bruno (black).
	if err := st.RecordMatch(ctx, MatchRecord{
		RoomCode:    "AB12CD",
		Mode:        checkers.ModeClassic,
		Ruleset:     checkers.RulesetBrazilian,
		WhiteUserID: ana.ID,
		BlackUserID: bruno.ID,
		WinnerColor: checkers.ColorWhite,
		WinReason:   checkers.WinReasonNoPieces,
		MoveCount:   34,
		StartedAt:   t0,
		FinishedAt:  t0.Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("RecordMatch 1: %v", err)
	}

	// Partida 2: Empate entre Bruno (white) e Carlos (black, ainda não registrado previamente).
	if err := st.RecordMatch(ctx, MatchRecord{
		RoomCode:      "EF34GH",
		Mode:          checkers.ModeDynamic,
		Ruleset:       checkers.RulesetInternational,
		WhiteUserID:   bruno.ID,
		BlackUserID:   303,
		BlackName:     "Carlos",
		BlackUsername: "carlos",
		WinnerColor:   checkers.ColorNone,
		WinReason:     checkers.WinReasonDrawMoves,
		MoveCount:     80,
		StartedAt:     t0.Add(5 * time.Minute),
		FinishedAt:    t0.Add(9 * time.Minute),
	}); err != nil {
		t.Fatalf("RecordMatch 2: %v", err)
	}

	// Partida 3: Carlos (black) vence Ana (white) por timeout.
	if err := st.RecordMatch(ctx, MatchRecord{
		RoomCode:    "IJ56KL",
		Mode:        checkers.ModeDynamic,
		Ruleset:     checkers.RulesetBrazilian,
		WhiteUserID: ana.ID,
		BlackUserID: 303,
		WinnerColor: checkers.ColorBlack,
		WinReason:   checkers.WinReasonTimeout,
		MoveCount:   21,
		StartedAt:   t0.Add(10 * time.Minute),
		FinishedAt:  t0.Add(13 * time.Minute),
	}); err != nil {
		t.Fatalf("RecordMatch 3: %v", err)
	}

	anaStats, err := st.GetUserStats(ctx, ana.ID)
	if err != nil {
		t.Fatalf("GetUserStats ana: %v", err)
	}
	if anaStats.Name != "Ana Silva" || anaStats.Username != "ana_pro" {
		t.Fatalf("perfil inesperado para Ana: %+v", anaStats)
	}
	if anaStats.GamesPlayed != 2 || anaStats.Wins != 1 || anaStats.Losses != 1 || anaStats.Draws != 0 {
		t.Fatalf("stats inesperadas para Ana: %+v", anaStats)
	}

	brunoStats, err := st.GetUserStats(ctx, bruno.ID)
	if err != nil {
		t.Fatalf("GetUserStats bruno: %v", err)
	}
	if brunoStats.GamesPlayed != 2 || brunoStats.Wins != 0 || brunoStats.Losses != 1 || brunoStats.Draws != 1 {
		t.Fatalf("stats inesperadas para Bruno: %+v", brunoStats)
	}

	carlosStats, err := st.GetUserStats(ctx, 303)
	if err != nil {
		t.Fatalf("GetUserStats carlos: %v", err)
	}
	if carlosStats.Name != "Carlos" || carlosStats.GamesPlayed != 2 || carlosStats.Wins != 1 || carlosStats.Draws != 1 || carlosStats.Losses != 0 {
		t.Fatalf("stats inesperadas para Carlos: %+v", carlosStats)
	}

	recent, err := st.RecentMatches(ctx, 2)
	if err != nil {
		t.Fatalf("RecentMatches: %v", err)
	}
	if len(recent) != 2 {
		t.Fatalf("esperava 2 partidas recentes, obteve %d", len(recent))
	}
	if recent[0].RoomCode != "IJ56KL" || recent[0].WinnerUserID != 303 || recent[0].WinnerColor != checkers.ColorBlack {
		t.Fatalf("primeira partida recente inesperada: %+v", recent[0])
	}
	if recent[1].RoomCode != "EF34GH" || recent[1].WinnerUserID != 0 || recent[1].WinnerColor != checkers.ColorNone {
		t.Fatalf("segunda partida recente inesperada: %+v", recent[1])
	}

	// Reabrir o mesmo banco deve preservar dados e rodar migração de forma idempotente.
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer st2.Close()

	anaAgain, err := st2.GetUserStats(ctx, ana.ID)
	if err != nil || anaAgain.GamesPlayed != 2 {
		t.Fatalf("dados não persistiram após reabertura: %+v, err=%v", anaAgain, err)
	}
}
