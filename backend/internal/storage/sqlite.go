// Package storage implementa a persistência SQLite de usuários e histórico de partidas.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
)

// ErrNotFound indica que o registro solicitado não existe no banco.
var ErrNotFound = sql.ErrNoRows

// UserStats armazena os dados acumulados de um jogador no banco.
type UserStats struct {
	TelegramID  int64     `json:"telegram_id"`
	Name        string    `json:"name"`
	Username    string    `json:"username"`
	GamesPlayed int       `json:"games_played"`
	Wins        int       `json:"wins"`
	Losses      int       `json:"losses"`
	Draws       int       `json:"draws"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// MatchRecord descreve uma partida encerrada a ser persistida ou consultada.
type MatchRecord struct {
	ID            int64              `json:"id"`
	RoomCode      string             `json:"room_code"`
	Mode          checkers.Mode      `json:"mode"`
	Ruleset       checkers.Ruleset   `json:"ruleset"`
	WhiteUserID   int64              `json:"white_user_id"`
	WhiteName     string             `json:"white_name,omitempty"`
	WhiteUsername string             `json:"white_username,omitempty"`
	BlackUserID   int64              `json:"black_user_id"`
	BlackName     string             `json:"black_name,omitempty"`
	BlackUsername string             `json:"black_username,omitempty"`
	WinnerColor   checkers.Color     `json:"winner_color"`
	WinnerUserID  int64              `json:"winner_user_id"`
	WinReason     checkers.WinReason `json:"win_reason"`
	MoveCount     int                `json:"move_count"`
	StartedAt     time.Time          `json:"started_at"`
	FinishedAt    time.Time          `json:"finished_at"`
}

// Store encapsula o acesso ao banco SQLite.
type Store struct {
	db *sql.DB
}

// Open abre (ou cria) o banco SQLite em path, configura PRAGMAs de produção e aplica a migração.
func Open(ctx context.Context, path string) (*Store, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("caminho do banco SQLite vazio")
	}

	if trimmed != ":memory:" && !strings.HasPrefix(trimmed, "file:") {
		dir := filepath.Dir(trimmed)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("criar diretório do banco %q: %w", dir, err)
			}
		}
	}

	dsn := buildDSN(trimmed)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("abrir sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db}
	if err := s.configureAndMigrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func buildDSN(path string) string {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "synchronous(NORMAL)")
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + q.Encode()
}

func (s *Store) configureAndMigrate(ctx context.Context) error {
	pragmas := []string{
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA busy_timeout = 5000;`,
		`PRAGMA foreign_keys = ON;`,
		`PRAGMA synchronous = NORMAL;`,
	}
	for _, p := range pragmas {
		if _, err := s.db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("executar %s: %w", p, err)
		}
	}

	const schema = `
CREATE TABLE IF NOT EXISTS users (
	telegram_id  INTEGER PRIMARY KEY,
	name         TEXT NOT NULL,
	username     TEXT NOT NULL DEFAULT '',
	games_played INTEGER NOT NULL DEFAULT 0,
	wins         INTEGER NOT NULL DEFAULT 0,
	losses       INTEGER NOT NULL DEFAULT 0,
	draws        INTEGER NOT NULL DEFAULT 0,
	updated_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS matches (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	room_code      TEXT NOT NULL,
	mode           TEXT NOT NULL,
	ruleset        TEXT NOT NULL,
	white_user_id  INTEGER NOT NULL,
	black_user_id  INTEGER NOT NULL,
	winner_color   TEXT NOT NULL DEFAULT '',
	winner_user_id INTEGER NOT NULL DEFAULT 0,
	win_reason     TEXT NOT NULL,
	move_count     INTEGER NOT NULL DEFAULT 0,
	started_at     INTEGER NOT NULL,
	finished_at    INTEGER NOT NULL,
	FOREIGN KEY (white_user_id) REFERENCES users(telegram_id),
	FOREIGN KEY (black_user_id) REFERENCES users(telegram_id)
);

CREATE INDEX IF NOT EXISTS idx_matches_finished_at ON matches(finished_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_matches_white_user ON matches(white_user_id);
CREATE INDEX IF NOT EXISTS idx_matches_black_user ON matches(black_user_id);
`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("migrar schema sqlite: %w", err)
	}
	return nil
}

// Close fecha a conexão com o banco SQLite.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// UpsertUser insere ou atualiza nome e username do jogador autenticado.
func (s *Store) UpsertUser(ctx context.Context, user auth.User) error {
	if user.ID == 0 {
		return errors.New("telegram_id inválido (0)")
	}
	nowMs := time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx, `
INSERT INTO users (telegram_id, name, username, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(telegram_id) DO UPDATE SET
	name = excluded.name,
	username = excluded.username,
	updated_at = excluded.updated_at
`, user.ID, user.DisplayName(), user.Username, nowMs)
	if err != nil {
		return fmt.Errorf("upsert user %d: %w", user.ID, err)
	}
	return nil
}

// RecordMatch grava a partida encerrada e atualiza as estatísticas dos jogadores em transação.
func (s *Store) RecordMatch(ctx context.Context, m MatchRecord) error {
	if m.WhiteUserID == 0 || m.BlackUserID == 0 {
		return errors.New("white_user_id e black_user_id são obrigatórios")
	}

	finished := m.FinishedAt
	if finished.IsZero() {
		finished = time.Now()
	}
	started := m.StartedAt
	if started.IsZero() {
		started = finished
	}

	winnerColor := m.WinnerColor
	var winnerUserID int64
	switch winnerColor {
	case checkers.ColorWhite:
		winnerUserID = m.WhiteUserID
	case checkers.ColorBlack:
		winnerUserID = m.BlackUserID
	case checkers.ColorNone:
		winnerUserID = 0
	default:
		return fmt.Errorf("winner_color inválido: %q", winnerColor)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transação RecordMatch: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	nowMs := finished.UnixMilli()
	if err := upsertMatchPlayerTx(ctx, tx, m.WhiteUserID, m.WhiteName, m.WhiteUsername, nowMs); err != nil {
		return err
	}
	if err := upsertMatchPlayerTx(ctx, tx, m.BlackUserID, m.BlackName, m.BlackUsername, nowMs); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO matches (
	room_code, mode, ruleset,
	white_user_id, black_user_id,
	winner_color, winner_user_id, win_reason,
	move_count, started_at, finished_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
		m.RoomCode,
		string(m.Mode),
		string(m.Ruleset),
		m.WhiteUserID,
		m.BlackUserID,
		string(winnerColor),
		winnerUserID,
		string(m.WinReason),
		m.MoveCount,
		started.UnixMilli(),
		finished.UnixMilli(),
	); err != nil {
		return fmt.Errorf("inserir partida: %w", err)
	}

	var whiteWin, whiteLoss, whiteDraw int
	var blackWin, blackLoss, blackDraw int
	switch winnerColor {
	case checkers.ColorWhite:
		whiteWin = 1
		blackLoss = 1
	case checkers.ColorBlack:
		blackWin = 1
		whiteLoss = 1
	default:
		whiteDraw = 1
		blackDraw = 1
	}

	const updateStatsSQL = `
UPDATE users
SET games_played = games_played + 1,
    wins         = wins + ?,
    losses       = losses + ?,
    draws        = draws + ?,
    updated_at   = ?
WHERE telegram_id = ?
`
	if _, err := tx.ExecContext(ctx, updateStatsSQL, whiteWin, whiteLoss, whiteDraw, nowMs, m.WhiteUserID); err != nil {
		return fmt.Errorf("atualizar stats brancas (%d): %w", m.WhiteUserID, err)
	}
	if _, err := tx.ExecContext(ctx, updateStatsSQL, blackWin, blackLoss, blackDraw, nowMs, m.BlackUserID); err != nil {
		return fmt.Errorf("atualizar stats pretas (%d): %w", m.BlackUserID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit RecordMatch: %w", err)
	}
	return nil
}

func upsertMatchPlayerTx(ctx context.Context, tx *sql.Tx, id int64, name, username string, nowMs int64) error {
	trimmedName := strings.TrimSpace(name)
	insertName := trimmedName
	if insertName == "" {
		if username != "" {
			insertName = "@" + username
		} else {
			insertName = "Jogador " + strconv.FormatInt(id, 10)
		}
	}

	_, err := tx.ExecContext(ctx, `
INSERT INTO users (telegram_id, name, username, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(telegram_id) DO UPDATE SET
	name = CASE WHEN ? <> '' THEN excluded.name ELSE users.name END,
	username = CASE WHEN ? <> '' THEN excluded.username ELSE users.username END,
	updated_at = excluded.updated_at
`, id, insertName, username, nowMs, trimmedName, username)
	if err != nil {
		return fmt.Errorf("garantir jogador %d: %w", id, err)
	}
	return nil
}

// GetUserStats retorna as estatísticas acumuladas de um jogador.
func (s *Store) GetUserStats(ctx context.Context, telegramID int64) (UserStats, error) {
	var st UserStats
	var updatedMs int64
	err := s.db.QueryRowContext(ctx, `
SELECT telegram_id, name, username, games_played, wins, losses, draws, updated_at
FROM users
WHERE telegram_id = ?
`, telegramID).Scan(
		&st.TelegramID,
		&st.Name,
		&st.Username,
		&st.GamesPlayed,
		&st.Wins,
		&st.Losses,
		&st.Draws,
		&updatedMs,
	)
	if err != nil {
		return UserStats{}, err
	}
	st.UpdatedAt = time.UnixMilli(updatedMs)
	return st, nil
}

// RecentMatches lista as partidas mais recentes (em ordem decrescente de término).
func (s *Store) RecentMatches(ctx context.Context, limit int) ([]MatchRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, room_code, mode, ruleset,
       white_user_id, black_user_id,
       winner_color, winner_user_id, win_reason,
       move_count, started_at, finished_at
FROM matches
ORDER BY finished_at DESC, id DESC
LIMIT ?
`, limit)
	if err != nil {
		return nil, fmt.Errorf("consultar partidas recentes: %w", err)
	}
	defer rows.Close()

	out := make([]MatchRecord, 0)
	for rows.Next() {
		var m MatchRecord
		var mode, ruleset, winnerColor, winReason string
		var startedMs, finishedMs int64
		if err := rows.Scan(
			&m.ID,
			&m.RoomCode,
			&mode,
			&ruleset,
			&m.WhiteUserID,
			&m.BlackUserID,
			&winnerColor,
			&m.WinnerUserID,
			&winReason,
			&m.MoveCount,
			&startedMs,
			&finishedMs,
		); err != nil {
			return nil, fmt.Errorf("ler partida: %w", err)
		}
		m.Mode = checkers.Mode(mode)
		m.Ruleset = checkers.Ruleset(ruleset)
		m.WinnerColor = checkers.Color(winnerColor)
		m.WinReason = checkers.WinReason(winReason)
		m.StartedAt = time.UnixMilli(startedMs)
		m.FinishedAt = time.UnixMilli(finishedMs)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
