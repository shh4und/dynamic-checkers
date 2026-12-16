package room

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
	"damas-tma/internal/httpapi"
	"damas-tma/internal/storage"
)

// ---------- Fakes para testes determinísticos de internal/room ----------

type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{cur: time.Unix(1700000000, 0)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur = c.cur.Add(d)
	return c.cur
}

type fakeSink struct {
	mu           sync.Mutex
	msgs         []httpapi.OutgoingMessage
	closed       bool
	closeReason  string
	notifyCh     chan struct{}
	onCloseHook  func()
}

func newFakeSink() *fakeSink {
	return &fakeSink{notifyCh: make(chan struct{}, 1)}
}

func (s *fakeSink) Send(msg httpapi.OutgoingMessage) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("sink fechado")
	}
	s.msgs = append(s.msgs, msg)
	s.mu.Unlock()

	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
	return nil
}

func (s *fakeSink) Close(reason string) {
	s.mu.Lock()
	already := s.closed
	s.closed = true
	s.closeReason = reason
	hook := s.onCloseHook
	s.mu.Unlock()

	if !already && hook != nil {
		hook()
	}
}

func (s *fakeSink) IsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *fakeSink) Messages() []httpapi.OutgoingMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]httpapi.OutgoingMessage, len(s.msgs))
	copy(cp, s.msgs)
	return cp
}

func (s *fakeSink) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = nil
}

func (s *fakeSink) WaitForType(t *testing.T, typ httpapi.ServerMessageType, timeout time.Duration) httpapi.OutgoingMessage {
	t.Helper()
	deadline := time.Now().Add(timeout)
	seen := 0
	for {
		msgs := s.Messages()
		for i := seen; i < len(msgs); i++ {
			if msgs[i].Type == typ {
				return msgs[i]
			}
		}
		seen = len(msgs)
		rem := time.Until(deadline)
		if rem <= 0 {
			t.Fatalf("timeout aguardando mensagem %s (recebidas=%d)", typ, len(msgs))
		}
		select {
		case <-s.notifyCh:
		case <-time.After(minDuration(rem, 15*time.Millisecond)):
		}
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

type fakeStore struct {
	mu      sync.Mutex
	users   map[int64]auth.User
	matches []storage.MatchRecord
}

func newFakeStore() *fakeStore {
	return &fakeStore{users: make(map[int64]auth.User)}
}

func (s *fakeStore) UpsertUser(_ context.Context, u auth.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[u.ID] = u
	return nil
}

func (s *fakeStore) RecordMatch(_ context.Context, m storage.MatchRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.matches = append(s.matches, m)
	return nil
}

func (s *fakeStore) Matches() []storage.MatchRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]storage.MatchRecord, len(s.matches))
	copy(cp, s.matches)
	return cp
}

func (s *fakeStore) WaitForMatches(t *testing.T, count int, timeout time.Duration) []storage.MatchRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if m := s.Matches(); len(m) >= count {
			return m
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout aguardando %d partida(s) persistida(s), obteve %d", count, len(s.Matches()))
	return nil
}

// fakeEngine implementa checkers.Engine para testar internal/room isoladamente do Worker 1.
type fakeEngine struct {
	mu               sync.Mutex
	cfg              checkers.Config
	turn             checkers.Color
	moveCount        int
	pendingDraft     *checkers.DraftOffer
	triggerDraftNext bool
	winOnNextMove    bool
	targets          map[checkers.BuffID][]checkers.Position
	gameOver         bool
	winner           checkers.Color
	winReason        checkers.WinReason
	autoSelectedCnt  int
}

func newFakeEngine(cfg checkers.Config) *fakeEngine {
	return &fakeEngine{
		cfg:  cfg,
		turn: checkers.ColorWhite,
		targets: map[checkers.BuffID][]checkers.Position{
			checkers.BuffAnchorShield: {{Row: 5, Col: 0}, {Row: 5, Col: 2}},
		},
	}
}

func (e *fakeEngine) Config() checkers.Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

func (e *fakeEngine) Snapshot() checkers.Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked()
}

func (e *fakeEngine) snapshotLocked() checkers.Snapshot {
	var draftCopy *checkers.DraftOffer
	if e.pendingDraft != nil {
		cp := *e.pendingDraft
		draftCopy = &cp
	}
	return checkers.Snapshot{
		Mode:         e.cfg.Mode,
		Ruleset:      e.cfg.Ruleset,
		AllowHuffing: e.cfg.AllowHuffing,
		Turn:         e.turn,
		MoveCount:    e.moveCount,
		PendingDraft: draftCopy,
		GameOver:     e.gameOver,
		Winner:       e.winner,
		WinReason:    e.winReason,
	}
}

func (e *fakeEngine) LegalMoves(color checkers.Color) []checkers.Move {
	return []checkers.Move{{From: checkers.Position{Row: 5, Col: 0}, To: checkers.Position{Row: 4, Col: 1}}}
}

func (e *fakeEngine) ApplyMove(color checkers.Color, move checkers.Move) (checkers.MoveResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gameOver {
		return checkers.MoveResult{}, checkers.ErrGameOver
	}
	if e.pendingDraft != nil {
		return checkers.MoveResult{}, checkers.ErrDraftPending
	}
	if color != e.turn {
		return checkers.MoveResult{}, checkers.ErrNotYourTurn
	}
	if move.From == move.To {
		return checkers.MoveResult{}, checkers.ErrInvalidMove
	}

	e.moveCount++
	if e.winOnNextMove {
		e.winOnNextMove = false
		e.gameOver = true
		e.winner = color
		e.winReason = checkers.WinReasonNoPieces
		snap := e.snapshotLocked()
		return checkers.MoveResult{
			Move:      move,
			GameOver:  true,
			Winner:    color,
			WinReason: checkers.WinReasonNoPieces,
			Snapshot:  snap,
		}, nil
	}

	if e.triggerDraftNext {
		e.triggerDraftNext = false
		offer := &checkers.DraftOffer{
			DraftID: "draft-1",
			Player:  color,
			Options: []checkers.BuffID{checkers.BuffAnchorShield, checkers.BuffOvercharge, checkers.BuffPhantomStep},
		}
		e.pendingDraft = offer
		snap := e.snapshotLocked()
		offerCopy := *offer
		return checkers.MoveResult{
			Move:           move,
			DraftTriggered: &offerCopy,
			Snapshot:       snap,
		}, nil
	}

	e.turn = e.turn.Opponent()
	return checkers.MoveResult{
		Move:     move,
		Snapshot: e.snapshotLocked(),
	}, nil
}

func (e *fakeEngine) SelectBuff(color checkers.Color, sel checkers.BuffSelection) (checkers.DraftResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pendingDraft == nil {
		return checkers.DraftResult{}, checkers.ErrNoPendingDraft
	}
	if e.pendingDraft.Player != color {
		return checkers.DraftResult{}, checkers.ErrNotYourTurn
	}
	if sel.DraftID != "" && sel.DraftID != e.pendingDraft.DraftID {
		return checkers.DraftResult{}, checkers.ErrInvalidDraftID
	}
	valid := false
	for _, opt := range e.pendingDraft.Options {
		if opt == sel.BuffID {
			valid = true
			break
		}
	}
	if !valid {
		return checkers.DraftResult{}, checkers.ErrInvalidBuff
	}
	draftID := e.pendingDraft.DraftID
	e.pendingDraft = nil
	if sel.BuffID != checkers.BuffOvercharge {
		e.turn = color.Opponent()
	}
	return checkers.DraftResult{
		DraftID:   draftID,
		Player:    color,
		Selected:  sel.BuffID,
		Target:    sel.Target,
		ExtraTurn: sel.BuffID == checkers.BuffOvercharge,
		Snapshot:  e.snapshotLocked(),
	}, nil
}

func (e *fakeEngine) AutoSelectBuff(color checkers.Color) (checkers.DraftResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pendingDraft == nil {
		return checkers.DraftResult{}, checkers.ErrNoPendingDraft
	}
	draftID := e.pendingDraft.DraftID
	chosen := e.pendingDraft.Options[0]
	e.pendingDraft = nil
	e.autoSelectedCnt++
	e.turn = color.Opponent()
	return checkers.DraftResult{
		DraftID:      draftID,
		Player:       color,
		Selected:     chosen,
		AutoSelected: true,
		Snapshot:     e.snapshotLocked(),
	}, nil
}

func (e *fakeEngine) ValidBuffTargets(_ checkers.Color, buff checkers.BuffID) []checkers.Position {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.targets[buff]
}

func (e *fakeEngine) GameOver() (bool, checkers.Color, checkers.WinReason) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.gameOver, e.winner, e.winReason
}

// ---------- Testes ----------

func TestCreateAndJoinRoomWithStartParam(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	mgr := NewManager(func(cfg checkers.Config) (httpapi.CheckersEngine, error) {
		return newFakeEngine(cfg), nil
	}, store, Options{TickInterval: 25 * time.Millisecond})
	defer mgr.Close()

	u1 := auth.User{ID: 1, FirstName: "Alice", Username: "alice"}
	u2 := auth.User{ID: 2, FirstName: "Bob", Username: "bob"}
	s1 := newFakeSink()
	s2 := newFakeSink()

	code, err := mgr.CreateRoom(ctx, u1, s1, httpapi.CreateRoomPayload{
		Mode: checkers.ModeClassic,
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("esperava código de 6 caracteres, obteve %q", code)
	}

	rsMsg := s1.WaitForType(t, httpapi.MsgRoomState, time.Second)
	rs := rsMsg.Payload.(httpapi.RoomStatePayload)
	if rs.Status != httpapi.RoomStatusWaiting || rs.StartAppParam != "room_"+code || rs.YourColor != checkers.ColorWhite {
		t.Fatalf("RoomState inicial inesperado: %+v", rs)
	}

	s1.Clear()
	// Entra usando o formato startapp "room_<code minúsculo>".
	if err := mgr.JoinRoom(ctx, u2, s2, "room_"+code); err != nil {
		t.Fatalf("JoinRoom via room_CODE: %v", err)
	}

	rs2 := s2.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	if rs2.Status != httpapi.RoomStatusPlaying || rs2.YourColor != checkers.ColorBlack || len(rs2.Players) != 2 {
		t.Fatalf("RoomState após JoinRoom inesperado: %+v", rs2)
	}
	s2.WaitForType(t, httpapi.MsgGameState, time.Second)
	s2.WaitForType(t, httpapi.MsgClockTick, time.Second)
	s1.WaitForType(t, httpapi.MsgGameState, time.Second)

	// Terceiro jogador não pode entrar em sala cheia.
	u3 := auth.User{ID: 3, FirstName: "Carol"}
	if err := mgr.JoinRoom(ctx, u3, newFakeSink(), code); !errors.Is(err, ErrRoomFull) {
		t.Fatalf("esperava ErrRoomFull, obteve %v", err)
	}
}

func TestQuickMatchFIFOAndCancelOnDisconnect(t *testing.T) {
	ctx := context.Background()
	// Valida também funcionamento com store == nil.
	mgr := NewManager(func(cfg checkers.Config) (httpapi.CheckersEngine, error) {
		return newFakeEngine(cfg), nil
	}, nil, Options{TickInterval: 25 * time.Millisecond})
	defer mgr.Close()

	u1 := auth.User{ID: 10, FirstName: "P1"}
	u2 := auth.User{ID: 20, FirstName: "P2"}
	u3 := auth.User{ID: 30, FirstName: "P3"}
	s1, s2, s3 := newFakeSink(), newFakeSink(), newFakeSink()

	// P1 entra na fila classic, mas desconecta antes de parear.
	if err := mgr.QuickMatch(ctx, u1, s1, httpapi.QuickMatchPayload{Mode: checkers.ModeClassic}); err != nil {
		t.Fatalf("QuickMatch u1: %v", err)
	}
	mgr.HandleDisconnect(u1.ID, s1)

	// P2 entra na fila dynamic (config diferente) e P3 entra na fila classic (não deve parear com P1 nem com P2).
	if err := mgr.QuickMatch(ctx, u2, s2, httpapi.QuickMatchPayload{Mode: checkers.ModeDynamic}); err != nil {
		t.Fatalf("QuickMatch u2: %v", err)
	}
	if err := mgr.QuickMatch(ctx, u3, s3, httpapi.QuickMatchPayload{Mode: checkers.ModeClassic}); err != nil {
		t.Fatalf("QuickMatch u3: %v", err)
	}
	if len(s2.Messages()) != 0 || len(s3.Messages()) != 0 {
		t.Fatalf("não deveria ter pareado configurações diferentes ou usuário desconectado")
	}

	// Agora P1 volta e pede fila dynamic -> deve parear FIFO com P2 (P2=white, P1=black).
	s1New := newFakeSink()
	if err := mgr.QuickMatch(ctx, u1, s1New, httpapi.QuickMatchPayload{Mode: checkers.ModeDynamic}); err != nil {
		t.Fatalf("QuickMatch u1 dynamic: %v", err)
	}

	rsWhite := s2.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	rsBlack := s1New.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	if rsWhite.YourColor != checkers.ColorWhite || rsBlack.YourColor != checkers.ColorBlack {
		t.Fatalf("cores inesperadas no pareamento FIFO: white=%s black=%s", rsWhite.YourColor, rsBlack.YourColor)
	}
}

func TestMoveClockAndTimeout(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	store := newFakeStore()

	mgr := NewManager(func(cfg checkers.Config) (httpapi.CheckersEngine, error) {
		return newFakeEngine(cfg), nil
	}, store, Options{
		ClockDuration: 150 * time.Second,
		TickInterval:  10 * time.Millisecond,
		Now:           clk.Now,
	})
	defer mgr.Close()

	u1 := auth.User{ID: 101, FirstName: "White"}
	u2 := auth.User{ID: 202, FirstName: "Black"}
	s1, s2 := newFakeSink(), newFakeSink()

	code, err := mgr.CreateRoom(ctx, u1, s1, httpapi.CreateRoomPayload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.JoinRoom(ctx, u2, s2, code); err != nil {
		t.Fatal(err)
	}
	s1.WaitForType(t, httpapi.MsgGameState, time.Second)
	s1.Clear()
	s2.Clear()

	// White gasta 20s e faz um lance válido.
	clk.Advance(20 * time.Second)
	if err := mgr.HandleMove(ctx, u1.ID, httpapi.MakeMovePayload{
		From: checkers.Position{Row: 5, Col: 0},
		To:   checkers.Position{Row: 4, Col: 1},
	}); err != nil {
		t.Fatalf("HandleMove white: %v", err)
	}

	gs := s1.WaitForType(t, httpapi.MsgGameState, time.Second).Payload.(httpapi.GameStatePayload)
	if gs.WhiteClockMs != 130_000 || gs.BlackClockMs != 150_000 {
		t.Fatalf("relógios inesperados após lance de 20s: white=%d black=%d", gs.WhiteClockMs, gs.BlackClockMs)
	}

	// Agora é a vez das Pretas (u2). Avança o relógio além dos 150s restantes de Black.
	clk.Advance(151 * time.Second)
	goMsg := s1.WaitForType(t, httpapi.MsgGameOver, time.Second).Payload.(httpapi.GameOverPayload)
	if goMsg.Reason != checkers.WinReasonTimeout || goMsg.Winner != checkers.ColorWhite || goMsg.WinnerUserID != u1.ID {
		t.Fatalf("GameOver por timeout inesperado: %+v", goMsg)
	}

	matches := store.WaitForMatches(t, 1, time.Second)
	if matches[0].WinReason != checkers.WinReasonTimeout || matches[0].WinnerUserID != u1.ID {
		t.Fatalf("partida persistida inesperada: %+v", matches[0])
	}
}

func TestDraftClockPauseManualSelectAndAutoSelectTimeout(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	var eng *fakeEngine

	mgr := NewManager(func(cfg checkers.Config) (httpapi.CheckersEngine, error) {
		eng = newFakeEngine(cfg)
		return eng, nil
	}, nil, Options{
		ClockDuration: 150 * time.Second,
		DraftDuration: 10 * time.Second,
		TickInterval:  10 * time.Millisecond,
		Now:           clk.Now,
	})
	defer mgr.Close()

	u1 := auth.User{ID: 1, FirstName: "W"}
	u2 := auth.User{ID: 2, FirstName: "B"}
	s1, s2 := newFakeSink(), newFakeSink()

	code, err := mgr.CreateRoom(ctx, u1, s1, httpapi.CreateRoomPayload{Mode: checkers.ModeDynamic})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.JoinRoom(ctx, u2, s2, code); err != nil {
		t.Fatal(err)
	}
	s1.WaitForType(t, httpapi.MsgGameState, time.Second)

	// 1) Seleção manual durante draft: comprova pausa do relógio principal.
	eng.mu.Lock()
	eng.triggerDraftNext = true
	eng.mu.Unlock()

	clk.Advance(5 * time.Second)
	s1.Clear()
	if err := mgr.HandleMove(ctx, u1.ID, httpapi.MakeMovePayload{
		From: checkers.Position{Row: 5, Col: 0},
		To:   checkers.Position{Row: 4, Col: 1},
	}); err != nil {
		t.Fatalf("HandleMove com draft: %v", err)
	}

	draftMsg := s1.WaitForType(t, httpapi.MsgDraftOffer, time.Second).Payload.(httpapi.DraftOfferPayload)
	if draftMsg.DurationMs != 10_000 || len(draftMsg.ValidTargets[checkers.BuffAnchorShield]) != 2 {
		t.Fatalf("DraftOfferPayload inesperado: %+v", draftMsg)
	}

	// Passam-se 7s durante o draft: o relógio de 145s de White NÃO pode diminuir!
	clk.Advance(7 * time.Second)
	s1.Clear()
	target := checkers.Position{Row: 5, Col: 0}
	if err := mgr.HandleSelectBuff(ctx, u1.ID, httpapi.SelectBuffPayload{
		DraftID: draftMsg.Offer.DraftID,
		BuffID:  checkers.BuffAnchorShield,
		Target:  &target,
	}); err != nil {
		t.Fatalf("HandleSelectBuff: %v", err)
	}

	gsAfterManual := s1.WaitForType(t, httpapi.MsgGameState, time.Second).Payload.(httpapi.GameStatePayload)
	if gsAfterManual.ClockPaused || gsAfterManual.WhiteClockMs != 145_000 {
		t.Fatalf("relógio deveria ter ficado pausado em 145000ms durante o draft: %+v", gsAfterManual)
	}
	rsAfterManual := s1.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	if rsAfterManual.Status != httpapi.RoomStatusPlaying {
		t.Fatalf("esperava retorno a RoomStatusPlaying, obteve %s", rsAfterManual.Status)
	}
	s1.WaitForType(t, httpapi.MsgClockTick, time.Second)

	// 2) Auto-seleção por expiração dos 10s do draft (vez de Black = u2).
	eng.mu.Lock()
	eng.triggerDraftNext = true
	eng.mu.Unlock()

	s2.Clear()
	if err := mgr.HandleMove(ctx, u2.ID, httpapi.MakeMovePayload{
		From: checkers.Position{Row: 2, Col: 1},
		To:   checkers.Position{Row: 3, Col: 2},
	}); err != nil {
		t.Fatalf("HandleMove black com draft: %v", err)
	}
	s2.WaitForType(t, httpapi.MsgDraftOffer, time.Second)
	s2.Clear()

	// Avança 11s (> DraftDuration=10s) -> deve disparar AutoSelectBuff e retomar RoomStatusPlaying sem gastar relógio de Black!
	clk.Advance(11 * time.Second)
	rsAuto := s2.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	if rsAuto.Status != httpapi.RoomStatusPlaying {
		t.Fatalf("esperava RoomStatusPlaying após auto-select, obteve %s", rsAuto.Status)
	}
	gsAuto := s2.WaitForType(t, httpapi.MsgGameState, time.Second).Payload.(httpapi.GameStatePayload)
	if gsAuto.BlackClockMs != 150_000 || gsAuto.ClockPaused {
		t.Fatalf("relógio de Black não deveria ter sido consumido no draft: %+v", gsAuto)
	}
	eng.mu.Lock()
	autoCnt := eng.autoSelectedCnt
	eng.mu.Unlock()
	if autoCnt != 1 {
		t.Fatalf("esperava AutoSelectBuff chamado 1 vez, obteve %d", autoCnt)
	}
}

func TestReconnectWithinWindowSessionReplacementAndDisconnectExpiry(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	store := newFakeStore()
	var eng *fakeEngine

	mgr := NewManager(func(cfg checkers.Config) (httpapi.CheckersEngine, error) {
		eng = newFakeEngine(cfg)
		return eng, nil
	}, store, Options{
		ClockDuration:   150 * time.Second,
		DraftDuration:   10 * time.Second,
		ReconnectWindow: 30 * time.Second,
		TickInterval:    10 * time.Millisecond,
		Now:             clk.Now,
	})
	defer mgr.Close()

	u1 := auth.User{ID: 11, FirstName: "W"}
	u2 := auth.User{ID: 22, FirstName: "B"}
	s1 := newFakeSink()
	s2 := newFakeSink()

	code, err := mgr.CreateRoom(ctx, u1, s1, httpapi.CreateRoomPayload{Mode: checkers.ModeDynamic})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.JoinRoom(ctx, u2, s2, code); err != nil {
		t.Fatal(err)
	}
	s1.WaitForType(t, httpapi.MsgGameState, time.Second)

	// Substituição de sessão/aba: quando s1 é fechado, seu hook chama HandleDisconnect(u1.ID, s1),
	// o que NÃO deve desconectar u1 após Reconnect com s1Tab2!
	s1.onCloseHook = func() {
		mgr.HandleDisconnect(u1.ID, s1)
	}
	s1Tab2 := newFakeSink()
	ok, err := mgr.Reconnect(ctx, u1, s1Tab2)
	if err != nil || !ok {
		t.Fatalf("Reconnect substituição de aba falhou: ok=%v err=%v", ok, err)
	}
	if !s1.IsClosed() {
		t.Fatalf("sink antigo deveria ter sido fechado na substituição de sessão")
	}
	s1Tab2.WaitForType(t, httpapi.MsgRoomState, time.Second)
	s1Tab2.WaitForType(t, httpapi.MsgGameState, time.Second)

	// Coloca a partida em draft e desconecta u1 (s1Tab2), depois reconecta dentro dos 30s -> deve receber DRAFT_OFFER também.
	eng.mu.Lock()
	eng.triggerDraftNext = true
	eng.mu.Unlock()
	if err := mgr.HandleMove(ctx, u1.ID, httpapi.MakeMovePayload{
		From: checkers.Position{Row: 5, Col: 0},
		To:   checkers.Position{Row: 4, Col: 1},
	}); err != nil {
		t.Fatal(err)
	}
	s1Tab2.WaitForType(t, httpapi.MsgDraftOffer, time.Second)

	s2.Clear()
	mgr.HandleDisconnect(u1.ID, s1Tab2)
	rsDisc := s2.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	if rsDisc.Players[0].Connected || rsDisc.Players[0].ReconnectDeadlineUnixMs == 0 {
		t.Fatalf("esperava u1 marcado desconectado com prazo: %+v", rsDisc.Players[0])
	}

	clk.Advance(5 * time.Second) // Ainda dentro da janela de 30s (e dos 10s do draft).
	s1Tab3 := newFakeSink()
	ok, err = mgr.Reconnect(ctx, u1, s1Tab3)
	if err != nil || !ok {
		t.Fatalf("Reconnect durante draft falhou: ok=%v err=%v", ok, err)
	}
	s1Tab3.WaitForType(t, httpapi.MsgRoomState, time.Second)
	s1Tab3.WaitForType(t, httpapi.MsgGameState, time.Second)
	s1Tab3.WaitForType(t, httpapi.MsgClockTick, time.Second)
	s1Tab3.WaitForType(t, httpapi.MsgDraftOffer, time.Second)

	// Agora u2 (Black) desconecta e NÃO volta em 30s -> u1 (White) vence por WinReasonDisconnect.
	s1Tab3.Clear()
	mgr.HandleDisconnect(u2.ID, s2)
	clk.Advance(31 * time.Second)

	goMsg := s1Tab3.WaitForType(t, httpapi.MsgGameOver, time.Second).Payload.(httpapi.GameOverPayload)
	if goMsg.Reason != checkers.WinReasonDisconnect || goMsg.Winner != checkers.ColorWhite || goMsg.WinnerUserID != u1.ID {
		t.Fatalf("GameOver por desconexão inesperado: %+v", goMsg)
	}
	matches := store.WaitForMatches(t, 1, time.Second)
	if matches[0].WinReason != checkers.WinReasonDisconnect || matches[0].WinnerColor != checkers.ColorWhite {
		t.Fatalf("registro de desconexão inesperado: %+v", matches[0])
	}
}

func TestResignAndCloseCleanly(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	mgr := NewManager(func(cfg checkers.Config) (httpapi.CheckersEngine, error) {
		return newFakeEngine(cfg), nil
	}, store, Options{TickInterval: 20 * time.Millisecond})

	u1 := auth.User{ID: 501, FirstName: "W"}
	u2 := auth.User{ID: 502, FirstName: "B"}
	s1, s2 := newFakeSink(), newFakeSink()

	code, err := mgr.CreateRoom(ctx, u1, s1, httpapi.CreateRoomPayload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.JoinRoom(ctx, u2, s2, code); err != nil {
		t.Fatal(err)
	}
	s1.WaitForType(t, httpapi.MsgGameState, time.Second)
	s2.Clear()

	if err := mgr.HandleResign(ctx, u1.ID); err != nil {
		t.Fatalf("HandleResign: %v", err)
	}
	goMsg := s2.WaitForType(t, httpapi.MsgGameOver, time.Second).Payload.(httpapi.GameOverPayload)
	if goMsg.Reason != checkers.WinReasonResign || goMsg.Winner != checkers.ColorBlack || goMsg.WinnerUserID != u2.ID {
		t.Fatalf("GameOver por desistência inesperado: %+v", goMsg)
	}
	matches := store.WaitForMatches(t, 1, time.Second)
	if matches[0].WinReason != checkers.WinReasonResign || matches[0].WinnerUserID != u2.ID {
		t.Fatalf("persistência de desistência inesperada: %+v", matches[0])
	}

	// Cria salas adicionais em andamento/espera e garante que Close() encerra todas as goroutines sem travar.
	_, err = mgr.CreateRoom(ctx, auth.User{ID: 601, FirstName: "Solo"}, newFakeSink(), httpapi.CreateRoomPayload{})
	if err != nil {
		t.Fatal(err)
	}
	mgr.Close()
}

func TestWaitingRoomCleanupOnCreatorDisconnectTimeout(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	mgr := NewManager(func(cfg checkers.Config) (httpapi.CheckersEngine, error) {
		return newFakeEngine(cfg), nil
	}, nil, Options{
		ReconnectWindow: 30 * time.Second,
		TickInterval:    10 * time.Millisecond,
		Now:             clk.Now,
	})
	defer mgr.Close()

	creator := auth.User{ID: 701, FirstName: "Creator"}
	s1 := newFakeSink()
	code, err := mgr.CreateRoom(ctx, creator, s1, httpapi.CreateRoomPayload{})
	if err != nil {
		t.Fatal(err)
	}
	s1.WaitForType(t, httpapi.MsgRoomState, time.Second)

	mgr.HandleDisconnect(creator.ID, s1)
	clk.Advance(31 * time.Second)

	// Aguarda remoção da sala waiting órfã.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if err := mgr.JoinRoom(ctx, auth.User{ID: 702, FirstName: "Joiner"}, newFakeSink(), code); errors.Is(err, ErrRoomNotFound) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("sala waiting %s deveria ter sido removida após expirar janela de reconexão", code)
}

func TestDefaultClocksByModeAndCaptureRulePropagation(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(checkers.New, nil, Options{
		TickInterval: 50 * time.Millisecond,
	})
	defer mgr.Close()

	// 1) Classic + free => 4 min (240_000 ms) e capture_rule="free" em ROOM_STATE e GAME_STATE.
	w1, b1 := auth.User{ID: 801, FirstName: "W1"}, auth.User{ID: 802, FirstName: "B1"}
	sw1, sb1 := newFakeSink(), newFakeSink()
	codeClassic, err := mgr.CreateRoom(ctx, w1, sw1, httpapi.CreateRoomPayload{
		Mode:        checkers.ModeClassic,
		Ruleset:     checkers.RulesetBrazilian,
		CaptureRule: checkers.CaptureRuleFree,
	})
	if err != nil {
		t.Fatalf("CreateRoom classic: %v", err)
	}
	rsClassic := sw1.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	if rsClassic.CaptureRule != checkers.CaptureRuleFree {
		t.Fatalf("ROOM_STATE classic capture_rule = %q, esperado free", rsClassic.CaptureRule)
	}
	if err := mgr.JoinRoom(ctx, b1, sb1, codeClassic); err != nil {
		t.Fatalf("JoinRoom classic: %v", err)
	}
	gsClassic := sw1.WaitForType(t, httpapi.MsgGameState, time.Second).Payload.(httpapi.GameStatePayload)
	if gsClassic.WhiteClockMs != 240_000 || gsClassic.BlackClockMs != 240_000 {
		t.Fatalf("clocks classic inesperados: white=%d black=%d (esperado 240000)", gsClassic.WhiteClockMs, gsClassic.BlackClockMs)
	}
	if gsClassic.CaptureRule != checkers.CaptureRuleFree || gsClassic.Snapshot.CaptureRule != checkers.CaptureRuleFree {
		t.Fatalf("GAME_STATE classic capture_rule inesperado: payload=%q snap=%q", gsClassic.CaptureRule, gsClassic.Snapshot.CaptureRule)
	}

	// 2) Dynamic + huffing => 3 min (180_000 ms) e capture_rule="huffing".
	w2, b2 := auth.User{ID: 803, FirstName: "W2"}, auth.User{ID: 804, FirstName: "B2"}
	sw2, sb2 := newFakeSink(), newFakeSink()
	codeDyn, err := mgr.CreateRoom(ctx, w2, sw2, httpapi.CreateRoomPayload{
		Mode:        checkers.ModeDynamic,
		Ruleset:     checkers.RulesetBrazilian,
		CaptureRule: checkers.CaptureRuleHuffing,
	})
	if err != nil {
		t.Fatalf("CreateRoom dynamic: %v", err)
	}
	if err := mgr.JoinRoom(ctx, b2, sb2, codeDyn); err != nil {
		t.Fatalf("JoinRoom dynamic: %v", err)
	}
	gsDyn := sw2.WaitForType(t, httpapi.MsgGameState, time.Second).Payload.(httpapi.GameStatePayload)
	if gsDyn.WhiteClockMs != 180_000 || gsDyn.BlackClockMs != 180_000 {
		t.Fatalf("clocks dynamic inesperados: white=%d black=%d (esperado 180000)", gsDyn.WhiteClockMs, gsDyn.BlackClockMs)
	}
	if gsDyn.CaptureRule != checkers.CaptureRuleHuffing || gsDyn.Snapshot.CaptureRule != checkers.CaptureRuleHuffing {
		t.Fatalf("GAME_STATE dynamic capture_rule inesperado: payload=%q snap=%q", gsDyn.CaptureRule, gsDyn.Snapshot.CaptureRule)
	}

	// 3) QuickMatch usa capture_rule="official" por padrão.
	q1, q2 := auth.User{ID: 805, FirstName: "Q1"}, auth.User{ID: 806, FirstName: "Q2"}
	sq1, sq2 := newFakeSink(), newFakeSink()
	if err := mgr.QuickMatch(ctx, q1, sq1, httpapi.QuickMatchPayload{Mode: checkers.ModeDynamic}); err != nil {
		t.Fatalf("QuickMatch q1: %v", err)
	}
	if err := mgr.QuickMatch(ctx, q2, sq2, httpapi.QuickMatchPayload{Mode: checkers.ModeDynamic}); err != nil {
		t.Fatalf("QuickMatch q2: %v", err)
	}
	rsQuick := sq1.WaitForType(t, httpapi.MsgRoomState, time.Second).Payload.(httpapi.RoomStatePayload)
	if rsQuick.CaptureRule != checkers.CaptureRuleOfficial {
		t.Fatalf("QuickMatch capture_rule padrão = %q, esperado official", rsQuick.CaptureRule)
	}
	gsQuick := sq1.WaitForType(t, httpapi.MsgGameState, time.Second).Payload.(httpapi.GameStatePayload)
	if gsQuick.WhiteClockMs != 180_000 || gsQuick.BlackClockMs != 180_000 {
		t.Fatalf("QuickMatch dynamic clocks inesperados: white=%d black=%d", gsQuick.WhiteClockMs, gsQuick.BlackClockMs)
	}
}
