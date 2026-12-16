// Package httpapi define o protocolo WebSocket JSON, os contratos entre checkers e room,
// o endpoint /ws autenticado via Telegram initData e o servidor de arquivos estáticos.
package httpapi

import (
	"context"
	"encoding/json"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
)

// ---------- Tipos de Mensagens WebSocket ----------

// ClientMessageType identifica os comandos enviados do Cliente para o Servidor.
type ClientMessageType string

const (
	MsgCreateRoom ClientMessageType = "CREATE_ROOM"
	MsgJoinRoom   ClientMessageType = "JOIN_ROOM"
	MsgQuickMatch ClientMessageType = "QUICK_MATCH"
	MsgMakeMove   ClientMessageType = "MAKE_MOVE"
	MsgSelectBuff ClientMessageType = "SELECT_BUFF"
	MsgResign     ClientMessageType = "RESIGN"
)

// ServerMessageType identifica os eventos enviados do Servidor para o Cliente.
type ServerMessageType string

const (
	MsgRoomState  ServerMessageType = "ROOM_STATE"
	MsgGameState  ServerMessageType = "GAME_STATE"
	MsgClockTick  ServerMessageType = "CLOCK_TICK"
	MsgDraftOffer ServerMessageType = "DRAFT_OFFER"
	MsgGameOver   ServerMessageType = "GAME_OVER"
	MsgError      ServerMessageType = "ERROR"
)

// IncomingMessage é o envelope JSON recebido pelo servidor via WebSocket.
type IncomingMessage struct {
	Type    ClientMessageType `json:"type"`
	Payload json.RawMessage   `json:"payload,omitempty"`
}

// OutgoingMessage é o envelope JSON enviado pelo servidor via WebSocket.
type OutgoingMessage struct {
	Type    ServerMessageType `json:"type"`
	Payload any               `json:"payload,omitempty"`
}

// ---------- Payloads: Cliente -> Servidor ----------

// CreateRoomPayload cria uma nova sala privada com código de 6 caracteres.
type CreateRoomPayload struct {
	Mode         checkers.Mode        `json:"mode,omitempty"`
	Ruleset      checkers.Ruleset     `json:"ruleset,omitempty"`
	CaptureRule  checkers.CaptureRule `json:"capture_rule,omitempty"`
	AllowHuffing bool                 `json:"allow_huffing,omitempty"`
}

// JoinRoomPayload entra em uma sala existente via código de 6 caracteres ou parâmetro startapp=room_<CODIGO>.
type JoinRoomPayload struct {
	Code string `json:"code"`
}

// QuickMatchPayload entra na fila rápida de matchmaking.
type QuickMatchPayload struct {
	Mode         checkers.Mode        `json:"mode,omitempty"`
	Ruleset      checkers.Ruleset     `json:"ruleset,omitempty"`
	CaptureRule  checkers.CaptureRule `json:"capture_rule,omitempty"`
	AllowHuffing bool                 `json:"allow_huffing,omitempty"`
}

// MakeMovePayload solicita a execução de um lance no tabuleiro.
type MakeMovePayload struct {
	From checkers.Position   `json:"from"`
	To   checkers.Position   `json:"to"`
	Path []checkers.Position `json:"path,omitempty"`
}

// SelectBuffPayload escolhe um buff (e alvo opcional) durante o draft do modo dynamic.
type SelectBuffPayload struct {
	DraftID string             `json:"draft_id,omitempty"`
	BuffID  checkers.BuffID    `json:"buff_id"`
	Target  *checkers.Position `json:"target,omitempty"`
}

// ResignPayload abandona a partida em andamento.
type ResignPayload struct {
	Reason string `json:"reason,omitempty"`
}

// ---------- Payloads: Servidor -> Cliente ----------

// RoomStatus descreve o ciclo de vida da sala.
type RoomStatus string

const (
	RoomStatusWaiting  RoomStatus = "waiting"
	RoomStatusPlaying  RoomStatus = "playing"
	RoomStatusDrafting RoomStatus = "drafting"
	RoomStatusFinished RoomStatus = "finished"
)

// RoomPlayerInfo descreve um jogador conectado ou em janela de reconexão na sala.
type RoomPlayerInfo struct {
	TelegramUserID          int64          `json:"telegram_user_id"`
	Name                    string         `json:"name"`
	Username                string         `json:"username,omitempty"`
	Color                   checkers.Color `json:"color"`
	Connected               bool           `json:"connected"`
	ReconnectDeadlineUnixMs int64          `json:"reconnect_deadline_unix_ms,omitempty"`
}

// RoomStatePayload informa o estado atual da sala e seus participantes.
type RoomStatePayload struct {
	Code          string               `json:"code"`
	Status        RoomStatus           `json:"status"`
	Mode          checkers.Mode        `json:"mode"`
	Ruleset       checkers.Ruleset     `json:"ruleset"`
	CaptureRule   checkers.CaptureRule `json:"capture_rule"`
	AllowHuffing  bool                 `json:"allow_huffing"`
	Players       []RoomPlayerInfo     `json:"players"`
	YourColor     checkers.Color       `json:"your_color,omitempty"`
	StartAppParam string               `json:"startapp_param"`
}

// GameStatePayload envia o snapshot completo do motor de Damas sincronizado com o relógio.
type GameStatePayload struct {
	RoomCode     string               `json:"room_code"`
	CaptureRule  checkers.CaptureRule `json:"capture_rule"`
	Snapshot     checkers.Snapshot    `json:"snapshot"`
	LastMove     *checkers.Move       `json:"last_move,omitempty"`
	HuffedPiece  *checkers.Position   `json:"huffed_piece,omitempty"`
	WhiteClockMs int64                `json:"white_clock_ms"`
	BlackClockMs int64                `json:"black_clock_ms"`
	ClockPaused  bool                 `json:"clock_paused"`
}

// ClockTickPayload atualiza o relógio dos jogadores e o contador regressivo do draft.
type ClockTickPayload struct {
	RoomCode         string         `json:"room_code"`
	ActiveColor      checkers.Color `json:"active_color"`
	WhiteClockMs     int64          `json:"white_clock_ms"`
	BlackClockMs     int64          `json:"black_clock_ms"`
	Paused           bool           `json:"paused"`
	DraftRemainingMs int64          `json:"draft_remaining_ms,omitempty"`
	ServerTimeUnixMs int64          `json:"server_time_unix_ms"`
}

// DraftOfferPayload notifica os jogadores sobre uma oferta de draft no modo dynamic.
type DraftOfferPayload struct {
	RoomCode        string                                `json:"room_code"`
	Offer           checkers.DraftOffer                   `json:"offer"`
	ExpiresAtUnixMs int64                                 `json:"expires_at_unix_ms"`
	DurationMs      int64                                 `json:"duration_ms"`
	ValidTargets    map[checkers.BuffID][]checkers.Position `json:"valid_targets,omitempty"`
}

// GameOverPayload informa o encerramento da partida e o resultado final.
type GameOverPayload struct {
	RoomCode     string             `json:"room_code"`
	Winner       checkers.Color     `json:"winner,omitempty"`
	WinnerUserID int64              `json:"winner_user_id,omitempty"`
	Reason       checkers.WinReason `json:"reason"`
	WhiteClockMs int64              `json:"white_clock_ms"`
	BlackClockMs int64              `json:"black_clock_ms"`
	MoveCount    int                `json:"move_count"`
}

// ErrorPayload comunica um erro estruturado ao cliente WebSocket.
type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ---------- Interfaces entre checkers, room e httpapi ----------

// CheckersEngine re-exporta a interface do motor puro de Damas consumida pelo pacote room.
type CheckersEngine = checkers.Engine

// EngineFactory cria uma instância determinística de checkers.Engine para cada sala.
type EngineFactory func(cfg checkers.Config) (CheckersEngine, error)

// ClientSink abstrai a conexão WebSocket ativa de um usuário autenticado.
// Implementado por httpapi e utilizado pela goroutine actor de cada sala em room.
type ClientSink interface {
	Send(msg OutgoingMessage) error
	Close(reason string)
}

// RoomManager é o contrato de orquestração de salas, fila rápida, reconexão e comandos de jogo.
// Implementado pelo pacote internal/room e consumido pelo handler WebSocket em internal/httpapi.
type RoomManager interface {
	CreateRoom(ctx context.Context, user auth.User, sink ClientSink, req CreateRoomPayload) (string, error)
	JoinRoom(ctx context.Context, user auth.User, sink ClientSink, code string) error
	QuickMatch(ctx context.Context, user auth.User, sink ClientSink, req QuickMatchPayload) error
	Reconnect(ctx context.Context, user auth.User, sink ClientSink) (reconnected bool, err error)
	HandleMove(ctx context.Context, userID int64, req MakeMovePayload) error
	HandleSelectBuff(ctx context.Context, userID int64, req SelectBuffPayload) error
	HandleResign(ctx context.Context, userID int64) error
	HandleDisconnect(userID int64, sink ClientSink)
	Close()
}
