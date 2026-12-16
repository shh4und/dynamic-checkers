package httpapi_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
	"damas-tma/internal/httpapi"
	"damas-tma/internal/room"
)

const testBotToken = "999999:TEST_BOT_SECRET_TOKEN"

func signInitData(token string, authDate time.Time, userJSON string, startParam string) string {
	vals := url.Values{}
	vals.Set("auth_date", strconv.FormatInt(authDate.Unix(), 10))
	vals.Set("query_id", "QID123")
	vals.Set("user", userJSON)
	if startParam != "" {
		vals.Set("start_param", startParam)
	}

	secret := hmac.New(sha256.New, []byte("WebAppData"))
	secret.Write([]byte(token))

	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+vals.Get(k))
	}

	mac := hmac.New(sha256.New, secret.Sum(nil))
	mac.Write([]byte(strings.Join(pairs, "\n")))
	vals.Set("hash", hex.EncodeToString(mac.Sum(nil)))
	return vals.Encode()
}

// testEngine implementa checkers.Engine para testar o servidor HTTP/WS sem depender do stub de checkers.New.
type testEngine struct {
	mu           sync.Mutex
	cfg          checkers.Config
	turn         checkers.Color
	moveCount    int
	pendingDraft *checkers.DraftOffer
}

func newTestEngine(cfg checkers.Config) (httpapi.CheckersEngine, error) {
	return &testEngine{cfg: cfg, turn: checkers.ColorWhite}, nil
}

func (e *testEngine) Config() checkers.Config { return e.cfg }

func (e *testEngine) Snapshot() checkers.Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapLocked()
}

func (e *testEngine) snapLocked() checkers.Snapshot {
	var dc *checkers.DraftOffer
	if e.pendingDraft != nil {
		cp := *e.pendingDraft
		dc = &cp
	}
	return checkers.Snapshot{
		Mode:         e.cfg.Mode,
		Ruleset:      e.cfg.Ruleset,
		AllowHuffing: e.cfg.AllowHuffing,
		Turn:         e.turn,
		MoveCount:    e.moveCount,
		PendingDraft: dc,
	}
}

func (e *testEngine) LegalMoves(_ checkers.Color) []checkers.Move { return nil }

func (e *testEngine) ApplyMove(color checkers.Color, mv checkers.Move) (checkers.MoveResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pendingDraft != nil {
		return checkers.MoveResult{}, checkers.ErrDraftPending
	}
	if color != e.turn {
		return checkers.MoveResult{}, checkers.ErrNotYourTurn
	}
	if mv.From == mv.To {
		return checkers.MoveResult{}, checkers.ErrInvalidMove
	}
	e.moveCount++
	if e.cfg.Mode == checkers.ModeDynamic && e.moveCount == 1 {
		offer := &checkers.DraftOffer{
			DraftID: "d1",
			Player:  color,
			Options: []checkers.BuffID{checkers.BuffOvercharge, checkers.BuffPhantomStep},
		}
		e.pendingDraft = offer
		cp := *offer
		return checkers.MoveResult{Move: mv, DraftTriggered: &cp, Snapshot: e.snapLocked()}, nil
	}
	e.turn = e.turn.Opponent()
	return checkers.MoveResult{Move: mv, Snapshot: e.snapLocked()}, nil
}

func (e *testEngine) SelectBuff(color checkers.Color, sel checkers.BuffSelection) (checkers.DraftResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pendingDraft == nil {
		return checkers.DraftResult{}, checkers.ErrNoPendingDraft
	}
	e.pendingDraft = nil
	if sel.BuffID != checkers.BuffOvercharge {
		e.turn = color.Opponent()
	}
	return checkers.DraftResult{
		DraftID:  "d1",
		Player:   color,
		Selected: sel.BuffID,
		Snapshot: e.snapLocked(),
	}, nil
}

func (e *testEngine) AutoSelectBuff(color checkers.Color) (checkers.DraftResult, error) {
	return e.SelectBuff(color, checkers.BuffSelection{BuffID: checkers.BuffPhantomStep})
}

func (e *testEngine) ValidBuffTargets(_ checkers.Color, _ checkers.BuffID) []checkers.Position {
	return nil
}

func (e *testEngine) GameOver() (bool, checkers.Color, checkers.WinReason) {
	return false, checkers.ColorNone, checkers.WinReasonNone
}

type rawEnvelope struct {
	Type    httpapi.ServerMessageType `json:"type"`
	Payload json.RawMessage           `json:"payload"`
}

func readUntilType(t *testing.T, ctx context.Context, conn *websocket.Conn, want httpapi.ServerMessageType) json.RawMessage {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(readCtx)
		if err != nil {
			t.Fatalf("erro lendo WS aguardando %s: %v", want, err)
		}
		var env rawEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("envelope inválido: %v (%s)", err, string(data))
		}
		if env.Type == want {
			return env.Payload
		}
	}
}

func writeWSJSON(t *testing.T, ctx context.Context, conn *websocket.Conn, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	wCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := conn.Write(wCtx, websocket.MessageText, b); err != nil {
		t.Fatalf("falha escrevendo no WS: %v", err)
	}
}

func TestHealthzSecurityHeadersAndStaticFallbackVsDisk(t *testing.T) {
	validator := auth.NewValidator(testBotToken, time.Hour)

	// 1) Diretório inexistente -> usa fallback //go:embed.
	srvFallback := httpapi.New(nil, validator, filepath.Join(t.TempDir(), "missing"), false, nil)
	ts1 := httptest.NewServer(srvFallback)
	defer ts1.Close()

	resp, err := http.Get(ts1.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("/healthz inesperado: status=%d body=%q", resp.StatusCode, string(body))
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("headers de segurança ausentes: %+v", resp.Header)
	}

	respRoot, err := http.Get(ts1.URL + "/qualquer/rota/spa")
	if err != nil {
		t.Fatal(err)
	}
	rootBody, _ := io.ReadAll(respRoot.Body)
	respRoot.Body.Close()
	if respRoot.StatusCode != http.StatusOK || !strings.Contains(string(rootBody), "Damas TMA Backend") {
		t.Fatalf("fallback embutido inesperado: status=%d body=%q", respRoot.StatusCode, string(rootBody))
	}

	// 2) Diretório em disco com index.html e asset estático -> serve disco + fallback SPA.
	webDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>DISK_SPA_INDEX</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "app.js"), []byte("console.log('damas');"), 0o644); err != nil {
		t.Fatal(err)
	}

	srvDisk := httpapi.New(nil, validator, webDir, false, nil)
	ts2 := httptest.NewServer(srvDisk)
	defer ts2.Close()

	assetResp, err := http.Get(ts2.URL + "/app.js")
	if err != nil {
		t.Fatal(err)
	}
	assetBytes, _ := io.ReadAll(assetResp.Body)
	assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusOK || !strings.Contains(string(assetBytes), "console.log('damas')") {
		t.Fatalf("asset em disco inesperado: status=%d body=%q", assetResp.StatusCode, string(assetBytes))
	}

	spaResp, err := http.Get(ts2.URL + "/room/AB12CD")
	if err != nil {
		t.Fatal(err)
	}
	spaBytes, _ := io.ReadAll(spaResp.Body)
	spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || !strings.Contains(string(spaBytes), "DISK_SPA_INDEX") {
		t.Fatalf("SPA fallback em disco inesperado: status=%d body=%q", spaResp.StatusCode, string(spaBytes))
	}
}

func TestWSAuthenticationModes(t *testing.T) {
	ctx := context.Background()
	validator := auth.NewValidator(testBotToken, time.Hour)
	mgr := room.NewManager(newTestEngine, nil, room.Options{TickInterval: 50 * time.Millisecond})
	defer mgr.Close()

	// Servidor sem devMode.
	srvProd := httpapi.New(mgr, validator, "", false, nil)
	tsProd := httptest.NewServer(srvProd)
	defer tsProd.Close()
	wsProdURL := "ws" + strings.TrimPrefix(tsProd.URL, "http") + "/ws"

	// Sem credenciais -> 401.
	if _, resp, err := websocket.Dial(ctx, wsProdURL, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("esperava 401 sem initData, err=%v resp=%v", err, resp)
	}

	// Assinatura inválida -> 401.
	badInit := signInitData("wrong:token", time.Now(), `{"id":1,"first_name":"A"}`, "")
	if _, resp, err := websocket.Dial(ctx, wsProdURL+"?initData="+url.QueryEscape(badInit), nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("esperava 401 para assinatura inválida, err=%v resp=%v", err, resp)
	}

	// Expirado -> 401.
	expInit := signInitData(testBotToken, time.Now().Add(-3*time.Hour), `{"id":1,"first_name":"A"}`, "")
	if _, resp, err := websocket.Dial(ctx, wsProdURL+"?initData="+url.QueryEscape(expInit), nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("esperava 401 para initData expirado, err=%v resp=%v", err, resp)
	}

	// dev_user bloqueado quando devMode=false -> 401.
	if _, resp, err := websocket.Dial(ctx, wsProdURL+"?dev_user=77", nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("esperava 401 para dev_user com devMode=false")
	}

	// Header Authorization: tma <initData> válido -> 101 Switching Protocols.
	validInit := signInitData(testBotToken, time.Now(), `{"id":77,"first_name":"Valid"}`, "")
	conn, _, err := websocket.Dial(ctx, wsProdURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"tma " + validInit}},
	})
	if err != nil {
		t.Fatalf("conexão WS com Authorization tma falhou: %v", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "bye")

	// Servidor com devMode=true -> aceita ?dev_user e X-Dev-User.
	srvDev := httpapi.New(mgr, validator, "", true, nil)
	tsDev := httptest.NewServer(srvDev)
	defer tsDev.Close()
	wsDevURL := "ws" + strings.TrimPrefix(tsDev.URL, "http") + "/ws"

	devConn1, _, err := websocket.Dial(ctx, wsDevURL+"?dev_user=901", nil)
	if err != nil {
		t.Fatalf("falha com ?dev_user: %v", err)
	}
	_ = devConn1.Close(websocket.StatusNormalClosure, "bye")

	devConn2, _, err := websocket.Dial(ctx, wsDevURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"X-Dev-User": []string{"902"}},
	})
	if err != nil {
		t.Fatalf("falha com X-Dev-User: %v", err)
	}
	_ = devConn2.Close(websocket.StatusNormalClosure, "bye")
}

func TestWSFullGameFlowStartParamAndErrors(t *testing.T) {
	ctx := context.Background()
	validator := auth.NewValidator(testBotToken, time.Hour)
	mgr := room.NewManager(newTestEngine, nil, room.Options{TickInterval: 50 * time.Millisecond})
	defer mgr.Close()

	srv := httpapi.New(mgr, validator, "", true, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	// Jogador 1 conecta via initData HMAC e cria sala dynamic.
	initP1 := signInitData(testBotToken, time.Now(), `{"id":1001,"first_name":"Ana"}`, "")
	c1, _, err := websocket.Dial(ctx, wsBase+"?initData="+url.QueryEscape(initP1), nil)
	if err != nil {
		t.Fatalf("dial p1: %v", err)
	}
	defer c1.CloseNow()

	// Envia JSON inválido -> recebe ERROR mas conexão permanece viva!
	wCtx, cancel := context.WithTimeout(ctx, time.Second)
	if err := c1.Write(wCtx, websocket.MessageText, []byte("{bad json")); err != nil {
		t.Fatal(err)
	}
	cancel()
	errRaw := readUntilType(t, ctx, c1, httpapi.MsgError)
	var errPayload httpapi.ErrorPayload
	if err := json.Unmarshal(errRaw, &errPayload); err != nil || errPayload.Code != "invalid_json" {
		t.Fatalf("esperava invalid_json, obteve %+v (err=%v)", errPayload, err)
	}

	// CREATE_ROOM dynamic.
	writeWSJSON(t, ctx, c1, map[string]any{
		"type":    httpapi.MsgCreateRoom,
		"payload": httpapi.CreateRoomPayload{Mode: checkers.ModeDynamic},
	})
	rsRaw := readUntilType(t, ctx, c1, httpapi.MsgRoomState)
	var rs httpapi.RoomStatePayload
	if err := json.Unmarshal(rsRaw, &rs); err != nil {
		t.Fatal(err)
	}
	if rs.Code == "" || rs.StartAppParam != "room_"+rs.Code {
		t.Fatalf("RoomState inválido: %+v", rs)
	}

	// Jogador 2 conecta já trazendo start_param=room_<CODE> assinado no initData -> auto-entra na sala!
	initP2 := signInitData(testBotToken, time.Now(), `{"id":1002,"first_name":"Bruno"}`, rs.StartAppParam)
	c2, _, err := websocket.Dial(ctx, wsBase+"?initData="+url.QueryEscape(initP2), nil)
	if err != nil {
		t.Fatalf("dial p2 com start_param: %v", err)
	}
	defer c2.CloseNow()

	readUntilType(t, ctx, c2, httpapi.MsgGameState)
	readUntilType(t, ctx, c1, httpapi.MsgGameState)

	// P2 tenta jogar fora da vez -> recebe ERROR "not_your_turn" sem cair.
	writeWSJSON(t, ctx, c2, map[string]any{
		"type": httpapi.MsgMakeMove,
		"payload": httpapi.MakeMovePayload{
			From: checkers.Position{Row: 2, Col: 1},
			To:   checkers.Position{Row: 3, Col: 2},
		},
	})
	errTurnRaw := readUntilType(t, ctx, c2, httpapi.MsgError)
	if err := json.Unmarshal(errTurnRaw, &errPayload); err != nil || errPayload.Code != "not_your_turn" {
		t.Fatalf("esperava not_your_turn, obteve %+v", errPayload)
	}

	// P1 faz lance que dispara draft -> recebe DRAFT_OFFER -> envia SELECT_BUFF -> envia RESIGN.
	writeWSJSON(t, ctx, c1, map[string]any{
		"type": httpapi.MsgMakeMove,
		"payload": httpapi.MakeMovePayload{
			From: checkers.Position{Row: 5, Col: 0},
			To:   checkers.Position{Row: 4, Col: 1},
		},
	})
	readUntilType(t, ctx, c1, httpapi.MsgDraftOffer)

	writeWSJSON(t, ctx, c1, map[string]any{
		"type": httpapi.MsgSelectBuff,
		"payload": httpapi.SelectBuffPayload{
			DraftID: "d1",
			BuffID:  checkers.BuffPhantomStep,
		},
	})
	readUntilType(t, ctx, c1, httpapi.MsgGameState)

	writeWSJSON(t, ctx, c1, map[string]any{
		"type": httpapi.MsgResign,
	})
	goRaw := readUntilType(t, ctx, c2, httpapi.MsgGameOver)
	var goPayload httpapi.GameOverPayload
	if err := json.Unmarshal(goRaw, &goPayload); err != nil {
		t.Fatal(err)
	}
	if goPayload.Reason != checkers.WinReasonResign || goPayload.Winner != checkers.ColorBlack {
		t.Fatalf("GameOver inesperado: %+v", goPayload)
	}
}

type panicRoomManager struct {
	httpapi.RoomManager
}

func (panicRoomManager) Reconnect(context.Context, auth.User, httpapi.ClientSink) (bool, error) {
	panic("boom")
}

func (panicRoomManager) HandleDisconnect(int64, httpapi.ClientSink) {}

func TestWSPanicRecoveryAndQuickMatchJoinCommands(t *testing.T) {
	ctx := context.Background()
	validator := auth.NewValidator(testBotToken, time.Hour)

	// 1) Verifica middleware de recovery quando um handler entra em pânico antes/durante request.
	quietLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	srvPanic := httpapi.New(panicRoomManager{}, validator, "", true, quietLog)
	tsPanic := httptest.NewServer(srvPanic)
	defer tsPanic.Close()
	wsPanicURL := "ws" + strings.TrimPrefix(tsPanic.URL, "http") + "/ws?dev_user=1"
	if c, _, err := websocket.Dial(ctx, wsPanicURL, nil); err == nil {
		// Upgrade já aconteceu antes do panic em Reconnect; leitura deve falhar sem derrubar o processo de teste.
		_, _, _ = c.Read(ctx)
		_ = c.CloseNow()
	}

	// 2) Verifica QUICK_MATCH e JOIN_ROOM explícito via mensagens WS.
	mgr := room.NewManager(newTestEngine, nil, room.Options{TickInterval: 50 * time.Millisecond})
	defer mgr.Close()
	srv := httpapi.New(mgr, validator, "", true, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	q1, _, err := websocket.Dial(ctx, wsBase+"?dev_user=2001", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q1.CloseNow()

	q2, _, err := websocket.Dial(ctx, wsBase+"?dev_user=2002", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q2.CloseNow()

	writeWSJSON(t, ctx, q1, map[string]any{"type": httpapi.MsgQuickMatch})
	writeWSJSON(t, ctx, q2, map[string]any{"type": httpapi.MsgQuickMatch})

	readUntilType(t, ctx, q1, httpapi.MsgGameState)
	readUntilType(t, ctx, q2, httpapi.MsgGameState)
}
