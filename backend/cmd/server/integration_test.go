package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
	"damas-tma/internal/httpapi"
	"damas-tma/internal/room"
	"damas-tma/internal/storage"
)

func signInitData(token string, userJSON, startParam string) string {
	vals := url.Values{}
	vals.Set("auth_date", strconv.FormatInt(time.Now().Unix(), 10))
	vals.Set("query_id", "Q1")
	vals.Set("user", userJSON)
	if startParam != "" {
		vals.Set("start_param", startParam)
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+vals.Get(k))
	}
	secret := hmac.New(sha256.New, []byte("WebAppData"))
	secret.Write([]byte(token))
	mac := hmac.New(sha256.New, secret.Sum(nil))
	mac.Write([]byte(strings.Join(pairs, "\n")))
	vals.Set("hash", hex.EncodeToString(mac.Sum(nil)))
	return vals.Encode()
}

type rawOutgoing struct {
	Type    httpapi.ServerMessageType `json:"type"`
	Payload json.RawMessage           `json:"payload"`
}

func readUntil(t *testing.T, ctx context.Context, conn *websocket.Conn, want httpapi.ServerMessageType) rawOutgoing {
	t.Helper()
	for {
		var msg rawOutgoing
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			t.Fatalf("erro lendo WS aguardando %s: %v", want, err)
		}
		if msg.Type == want {
			return msg
		}
		if msg.Type == httpapi.MsgError {
			t.Fatalf("recebeu ERROR inesperado aguardando %s: %s", want, string(msg.Payload))
		}
	}
}

func TestEndToEndMatchWithRealEngineAndSQLite(t *testing.T) {
	const botToken = "999999:INTEGRATION_SECRET"

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dbPath := filepath.Join(t.TempDir(), "damas-e2e.db")
	store, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	mgr := room.NewManager(checkers.New, store, room.Options{
		ClockDuration:   2*time.Minute + 30*time.Second,
		DraftDuration:   10 * time.Second,
		ReconnectWindow: 30 * time.Second,
		TickInterval:    200 * time.Millisecond,
		DefaultRuleset:  checkers.RulesetBrazilian,
	})
	defer mgr.Close()

	validator := auth.NewValidator(botToken, time.Hour)
	srv := httptest.NewServer(httpapi.New(mgr, validator, filepath.Join(t.TempDir(), "missing-web"), false, nil))
	defer srv.Close()

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"

	// Jogador 1 conecta e cria sala dynamic
	init1 := signInitData(botToken, `{"id":1001,"first_name":"Alice","username":"alice"}`, "")
	c1, _, err := websocket.Dial(ctx, wsBase+"?initData="+url.QueryEscape(init1), nil)
	if err != nil {
		t.Fatalf("dial player 1: %v", err)
	}
	defer c1.Close(websocket.StatusNormalClosure, "bye")

	if err := wsjson.Write(ctx, c1, map[string]any{
		"type": httpapi.MsgCreateRoom,
		"payload": httpapi.CreateRoomPayload{
			Mode:    checkers.ModeDynamic,
			Ruleset: checkers.RulesetBrazilian,
		},
	}); err != nil {
		t.Fatalf("send CREATE_ROOM: %v", err)
	}

	roomMsg := readUntil(t, ctx, c1, httpapi.MsgRoomState)
	var rs httpapi.RoomStatePayload
	if err := json.Unmarshal(roomMsg.Payload, &rs); err != nil {
		t.Fatalf("unmarshal ROOM_STATE: %v", err)
	}
	if len(rs.Code) != 6 || rs.StartAppParam != "room_"+rs.Code {
		t.Fatalf("ROOM_STATE inválido: %+v", rs)
	}

	// Jogador 2 conecta com start_param=room_<CODE> e entra automaticamente
	init2 := signInitData(botToken, `{"id":2002,"first_name":"Bob","username":"bob"}`, rs.StartAppParam)
	c2, _, err := websocket.Dial(ctx, wsBase+"?initData="+url.QueryEscape(init2), nil)
	if err != nil {
		t.Fatalf("dial player 2: %v", err)
	}
	defer c2.Close(websocket.StatusNormalClosure, "bye")

	gs1Msg := readUntil(t, ctx, c1, httpapi.MsgGameState)
	_ = readUntil(t, ctx, c2, httpapi.MsgGameState)

	var gs1 httpapi.GameStatePayload
	if err := json.Unmarshal(gs1Msg.Payload, &gs1); err != nil {
		t.Fatalf("unmarshal GAME_STATE: %v", err)
	}
	if gs1.Snapshot.Turn != checkers.ColorWhite || len(gs1.Snapshot.LegalMoves) == 0 {
		t.Fatalf("estado inicial inesperado: turn=%s legal=%d", gs1.Snapshot.Turn, len(gs1.Snapshot.LegalMoves))
	}

	// Brancas (Jogador 1) executam primeiro lance legal real
	firstMove := gs1.Snapshot.LegalMoves[0]
	if err := wsjson.Write(ctx, c1, map[string]any{
		"type": httpapi.MsgMakeMove,
		"payload": httpapi.MakeMovePayload{
			From: firstMove.From,
			To:   firstMove.To,
			Path: firstMove.Path,
		},
	}); err != nil {
		t.Fatalf("send MAKE_MOVE white: %v", err)
	}

	gs2Msg := readUntil(t, ctx, c2, httpapi.MsgGameState)
	var gs2 httpapi.GameStatePayload
	if err := json.Unmarshal(gs2Msg.Payload, &gs2); err != nil {
		t.Fatalf("unmarshal GAME_STATE after move: %v", err)
	}
	if gs2.Snapshot.Turn != checkers.ColorBlack || gs2.Snapshot.MoveCount != 1 {
		t.Fatalf("esperava turno black e moveCount=1, got turn=%s count=%d", gs2.Snapshot.Turn, gs2.Snapshot.MoveCount)
	}

	// Jogador 1 desiste -> Jogador 2 vence e partida é persistida no SQLite
	if err := wsjson.Write(ctx, c1, map[string]any{
		"type":    httpapi.MsgResign,
		"payload": httpapi.ResignPayload{Reason: "test"},
	}); err != nil {
		t.Fatalf("send RESIGN: %v", err)
	}

	goMsg := readUntil(t, ctx, c2, httpapi.MsgGameOver)
	var goPayload httpapi.GameOverPayload
	if err := json.Unmarshal(goMsg.Payload, &goPayload); err != nil {
		t.Fatalf("unmarshal GAME_OVER: %v", err)
	}
	if goPayload.Winner != checkers.ColorBlack || goPayload.WinnerUserID != 2002 || goPayload.Reason != checkers.WinReasonResign {
		t.Fatalf("GAME_OVER inesperado: %+v", goPayload)
	}

	// Verifica persistência em SQLite
	statsBob, err := store.GetUserStats(ctx, 2002)
	if err != nil {
		t.Fatalf("GetUserStats Bob: %v", err)
	}
	if statsBob.Wins != 1 || statsBob.GamesPlayed != 1 {
		t.Fatalf("stats Bob inesperadas: %+v", statsBob)
	}
	matches, err := store.RecentMatches(ctx, 10)
	if err != nil {
		t.Fatalf("RecentMatches: %v", err)
	}
	if len(matches) != 1 || matches[0].RoomCode != rs.Code {
		t.Fatalf("matches inesperados: %+v", matches)
	}
}
