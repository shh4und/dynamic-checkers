package room

import (
	"context"
	"sync"
	"time"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
	"damas-tma/internal/httpapi"
	"damas-tma/internal/storage"
)

type playerSlot struct {
	user              auth.User
	color             checkers.Color
	sink              httpapi.ClientSink
	connected         bool
	reconnectDeadline time.Time
}

type cmdJoin struct {
	user  auth.User
	sink  httpapi.ClientSink
	reply chan error
}

type cmdReconnect struct {
	user  auth.User
	sink  httpapi.ClientSink
	reply chan reconnectResult
}

type reconnectResult struct {
	ok  bool
	err error
}

type cmdMove struct {
	userID int64
	req    httpapi.MakeMovePayload
	reply  chan error
}

type cmdSelectBuff struct {
	userID int64
	req    httpapi.SelectBuffPayload
	reply  chan error
}

type cmdResign struct {
	userID int64
	reply  chan error
}

type cmdDisconnect struct {
	userID int64
	sink   httpapi.ClientSink
	at     time.Time
}

type cmdCancelWaiting struct {
	userID int64
	reply  chan cancelWaitingResult
}

type cancelWaitingResult struct {
	cancelled bool
	active    bool
}

type roomActor struct {
	mgr    *Manager
	code   string
	cfg    checkers.Config
	engine httpapi.CheckersEngine

	cmds     chan any
	stopCh   chan struct{}
	stopOnce sync.Once
	done     chan struct{}

	// Estado mutável exclusivo da goroutine run().
	status       httpapi.RoomStatus
	white        *playerSlot
	black        *playerSlot
	whiteClock   time.Duration
	blackClock   time.Duration
	lastTurnTick time.Time
	startedAt    time.Time
	lastMove     *checkers.Move
	huffedPiece  *checkers.Position

	draftOffer    *checkers.DraftOffer
	draftDeadline time.Time

	tickTicker  *time.Ticker
	turnTimer   *time.Timer
	draftTimer  *time.Timer
	whiteRecTmr *time.Timer
	blackRecTmr *time.Timer
}

func newRoomActor(
	mgr *Manager,
	code string,
	cfg checkers.Config,
	eng httpapi.CheckersEngine,
	white playerSlot,
	black *playerSlot,
) *roomActor {
	wCopy := white
	var bCopy *playerSlot
	status := httpapi.RoomStatusWaiting
	if black != nil {
		tmp := *black
		bCopy = &tmp
		status = httpapi.RoomStatusPlaying
	}
	clockDur := mgr.clockDurationForMode(cfg.Mode)
	return &roomActor{
		mgr:        mgr,
		code:       code,
		cfg:        cfg,
		engine:     eng,
		cmds:       make(chan any, 32),
		stopCh:     make(chan struct{}),
		done:       make(chan struct{}),
		status:     status,
		white:      &wCopy,
		black:      bCopy,
		whiteClock: clockDur,
		blackClock: clockDur,
	}
}

func (r *roomActor) now() time.Time {
	return r.mgr.opts.Now()
}

func (r *roomActor) stop() {
	r.stopOnce.Do(func() {
		close(r.stopCh)
	})
}

func (r *roomActor) sendCmd(ctx context.Context, cmd any) bool {
	select {
	case r.cmds <- cmd:
		return true
	case <-r.done:
		return false
	case <-r.stopCh:
		return false
	case <-ctx.Done():
		return false
	}
}

func (r *roomActor) join(ctx context.Context, user auth.User, sink httpapi.ClientSink) error {
	reply := make(chan error, 1)
	if !r.sendCmd(ctx, cmdJoin{user: user, sink: sink, reply: reply}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return ErrRoomFinished
	}
	select {
	case err := <-reply:
		return err
	case <-r.done:
		return ErrRoomFinished
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *roomActor) reconnect(ctx context.Context, user auth.User, sink httpapi.ClientSink) (bool, error) {
	reply := make(chan reconnectResult, 1)
	if !r.sendCmd(ctx, cmdReconnect{user: user, sink: sink, reply: reply}) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return false, nil
	}
	select {
	case res := <-reply:
		return res.ok, res.err
	case <-r.done:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (r *roomActor) applyMove(ctx context.Context, userID int64, req httpapi.MakeMovePayload) error {
	reply := make(chan error, 1)
	if !r.sendCmd(ctx, cmdMove{userID: userID, req: req, reply: reply}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return checkers.ErrGameOver
	}
	select {
	case err := <-reply:
		return err
	case <-r.done:
		return checkers.ErrGameOver
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *roomActor) selectBuff(ctx context.Context, userID int64, req httpapi.SelectBuffPayload) error {
	reply := make(chan error, 1)
	if !r.sendCmd(ctx, cmdSelectBuff{userID: userID, req: req, reply: reply}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return checkers.ErrGameOver
	}
	select {
	case err := <-reply:
		return err
	case <-r.done:
		return checkers.ErrGameOver
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *roomActor) resign(ctx context.Context, userID int64) error {
	reply := make(chan error, 1)
	if !r.sendCmd(ctx, cmdResign{userID: userID, reply: reply}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return checkers.ErrGameOver
	}
	select {
	case err := <-reply:
		return err
	case <-r.done:
		return checkers.ErrGameOver
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *roomActor) disconnect(userID int64, sink httpapi.ClientSink, at time.Time) {
	select {
	case r.cmds <- cmdDisconnect{userID: userID, sink: sink, at: at}:
	case <-r.done:
	case <-r.stopCh:
	}
}

func (r *roomActor) cancelIfWaiting(userID int64) (cancelled bool, active bool) {
	reply := make(chan cancelWaitingResult, 1)
	select {
	case r.cmds <- cmdCancelWaiting{userID: userID, reply: reply}:
	case <-r.done:
		return false, false
	case <-r.stopCh:
		return false, false
	}
	select {
	case res := <-reply:
		return res.cancelled, res.active
	case <-r.done:
		return false, false
	}
}

func (r *roomActor) run() {
	defer func() {
		r.stopAllTimers()
		r.unregister()
		close(r.done)
		r.mgr.wg.Done()
	}()

	now := r.now()
	if r.status == httpapi.RoomStatusPlaying && r.black != nil {
		r.startPlaying(now)
	} else {
		r.broadcastRoomState()
	}

	for {
		var tickC <-chan time.Time
		if r.tickTicker != nil {
			tickC = r.tickTicker.C
		}
		var turnC <-chan time.Time
		if r.turnTimer != nil {
			turnC = r.turnTimer.C
		}
		var draftC <-chan time.Time
		if r.draftTimer != nil {
			draftC = r.draftTimer.C
		}
		var whiteRecC <-chan time.Time
		if r.whiteRecTmr != nil {
			whiteRecC = r.whiteRecTmr.C
		}
		var blackRecC <-chan time.Time
		if r.blackRecTmr != nil {
			blackRecC = r.blackRecTmr.C
		}

		select {
		case <-r.stopCh:
			return

		case rawCmd := <-r.cmds:
			if shouldExit := r.handleCommand(rawCmd); shouldExit {
				return
			}

		case <-tickC:
			if shouldExit := r.handlePeriodicTick(); shouldExit {
				return
			}

		case <-turnC:
			r.turnTimer = nil
			if shouldExit := r.handleTurnTimerExpired(); shouldExit {
				return
			}

		case <-draftC:
			r.draftTimer = nil
			if shouldExit := r.handleDraftTimerExpired(); shouldExit {
				return
			}

		case <-whiteRecC:
			r.whiteRecTmr = nil
			if shouldExit := r.handleReconnectExpired(checkers.ColorWhite); shouldExit {
				return
			}

		case <-blackRecC:
			r.blackRecTmr = nil
			if shouldExit := r.handleReconnectExpired(checkers.ColorBlack); shouldExit {
				return
			}
		}
	}
}

func (r *roomActor) startPlaying(now time.Time) {
	r.status = httpapi.RoomStatusPlaying
	r.startedAt = now
	r.lastTurnTick = now
	if r.tickTicker == nil {
		r.tickTicker = time.NewTicker(r.mgr.opts.TickInterval)
	}
	r.armTurnTimer()
	r.broadcastRoomState()
	r.broadcastGameState()
	r.broadcastClockTick(now)
}

func (r *roomActor) handleCommand(rawCmd any) bool {
	switch cmd := rawCmd.(type) {
	case cmdJoin:
		return r.onJoin(cmd)
	case cmdReconnect:
		return r.onReconnect(cmd)
	case cmdMove:
		return r.onMove(cmd)
	case cmdSelectBuff:
		return r.onSelectBuff(cmd)
	case cmdResign:
		return r.onResign(cmd)
	case cmdDisconnect:
		r.onDisconnect(cmd)
		return false
	case cmdCancelWaiting:
		return r.onCancelWaiting(cmd)
	default:
		return false
	}
}

func (r *roomActor) onJoin(cmd cmdJoin) bool {
	if r.status == httpapi.RoomStatusFinished {
		cmd.reply <- ErrRoomFinished
		return true
	}
	// Se o usuário já pertence à sala, trata como reconexão.
	if slot := r.slotByUserID(cmd.user.ID); slot != nil {
		finished := r.reattachSlot(slot, cmd.user, cmd.sink)
		cmd.reply <- nil
		return finished
	}
	if r.status != httpapi.RoomStatusWaiting || r.black != nil {
		cmd.reply <- ErrRoomFull
		return false
	}
	if err := r.mgr.bindUserToRoom(cmd.user.ID, r); err != nil {
		cmd.reply <- err
		return false
	}

	r.black = &playerSlot{
		user:      cmd.user,
		color:     checkers.ColorBlack,
		sink:      cmd.sink,
		connected: true,
	}
	r.startPlaying(r.now())
	cmd.reply <- nil
	return false
}

func (r *roomActor) onReconnect(cmd cmdReconnect) bool {
	if r.status == httpapi.RoomStatusFinished {
		cmd.reply <- reconnectResult{ok: false}
		return true
	}
	slot := r.slotByUserID(cmd.user.ID)
	if slot == nil {
		cmd.reply <- reconnectResult{ok: false}
		return false
	}
	finished := r.reattachSlot(slot, cmd.user, cmd.sink)
	cmd.reply <- reconnectResult{ok: true}
	return finished
}

func (r *roomActor) reattachSlot(slot *playerSlot, user auth.User, newSink httpapi.ClientSink) bool {
	now := r.now()
	var timedOut checkers.Color
	if r.status == httpapi.RoomStatusPlaying {
		timedOut = r.syncClock(now)
	}

	oldSink := slot.sink
	slot.user = user
	slot.sink = newSink
	slot.connected = true
	slot.reconnectDeadline = time.Time{}
	r.clearReconnectTimer(slot.color)

	if oldSink != nil && oldSink != newSink {
		oldSink.Close("session_replaced")
	}

	if timedOut.Valid() {
		r.finishMatch(timedOut.Opponent(), checkers.WinReasonTimeout, r.engine.Snapshot().MoveCount, now)
		return true
	}

	r.broadcastRoomState()
	if r.status == httpapi.RoomStatusPlaying || r.status == httpapi.RoomStatusDrafting {
		r.sendToSlot(slot, httpapi.OutgoingMessage{
			Type:    httpapi.MsgGameState,
			Payload: r.buildGameStatePayload(),
		})
		r.sendToSlot(slot, httpapi.OutgoingMessage{
			Type:    httpapi.MsgClockTick,
			Payload: r.buildClockTickPayload(now),
		})
		if r.status == httpapi.RoomStatusDrafting && r.draftOffer != nil {
			r.sendToSlot(slot, httpapi.OutgoingMessage{
				Type:    httpapi.MsgDraftOffer,
				Payload: r.buildDraftOfferPayload(*r.draftOffer),
			})
		}
	}
	return false
}

func (r *roomActor) onMove(cmd cmdMove) bool {
	switch r.status {
	case httpapi.RoomStatusWaiting:
		cmd.reply <- ErrGameNotStarted
		return false
	case httpapi.RoomStatusDrafting:
		cmd.reply <- checkers.ErrDraftPending
		return false
	case httpapi.RoomStatusFinished:
		cmd.reply <- checkers.ErrGameOver
		return true
	}

	slot := r.slotByUserID(cmd.userID)
	if slot == nil {
		cmd.reply <- ErrNotInRoom
		return false
	}

	now := r.now()
	if timedOut := r.syncClock(now); timedOut.Valid() {
		r.finishMatch(timedOut.Opponent(), checkers.WinReasonTimeout, r.engine.Snapshot().MoveCount, now)
		cmd.reply <- checkers.ErrGameOver
		return true
	}

	res, err := r.engine.ApplyMove(slot.color, checkers.Move{
		From: cmd.req.From,
		To:   cmd.req.To,
		Path: cmd.req.Path,
	})
	if err != nil {
		r.armTurnTimer()
		cmd.reply <- err
		return false
	}

	mv := res.Move
	r.lastMove = &mv
	r.huffedPiece = res.HuffedPiece

	if res.GameOver {
		r.status = httpapi.RoomStatusFinished
		r.broadcastGameStateSnapshot(res.Snapshot, true)
		r.completeAndPersistMatch(res.Winner, res.WinReason, res.Snapshot.MoveCount, now)
		cmd.reply <- nil
		return true
	}

	offer := res.DraftTriggered
	if offer == nil && res.Snapshot.PendingDraft != nil {
		offer = res.Snapshot.PendingDraft
	}
	if offer != nil {
		offerCopy := *offer
		r.status = httpapi.RoomStatusDrafting
		r.stopTimer(&r.turnTimer)
		r.draftOffer = &offerCopy
		r.draftDeadline = now.Add(r.mgr.opts.DraftDuration)
		r.armDraftTimer(r.mgr.opts.DraftDuration)

		r.broadcastRoomState()
		r.broadcastGameStateSnapshot(res.Snapshot, true)
		r.broadcast(httpapi.OutgoingMessage{
			Type:    httpapi.MsgDraftOffer,
			Payload: r.buildDraftOfferPayload(offerCopy),
		})
		cmd.reply <- nil
		return false
	}

	r.lastTurnTick = now
	r.armTurnTimer()
	r.broadcastGameStateSnapshot(res.Snapshot, false)
	r.broadcastClockTick(now)
	cmd.reply <- nil
	return false
}

func (r *roomActor) onSelectBuff(cmd cmdSelectBuff) bool {
	if r.status == httpapi.RoomStatusFinished {
		cmd.reply <- checkers.ErrGameOver
		return true
	}
	if r.status != httpapi.RoomStatusDrafting || r.draftOffer == nil {
		cmd.reply <- checkers.ErrNoPendingDraft
		return false
	}

	slot := r.slotByUserID(cmd.userID)
	if slot == nil {
		cmd.reply <- ErrNotInRoom
		return false
	}

	res, err := r.engine.SelectBuff(slot.color, checkers.BuffSelection{
		DraftID: cmd.req.DraftID,
		BuffID:  cmd.req.BuffID,
		Target:  cmd.req.Target,
	})
	if err != nil {
		cmd.reply <- err
		return false
	}

	now := r.now()
	shouldExit := r.completeDraftResolution(res, now)
	cmd.reply <- nil
	return shouldExit
}

func (r *roomActor) handleDraftTimerExpired() bool {
	if r.status != httpapi.RoomStatusDrafting || r.draftOffer == nil {
		return false
	}
	now := r.now()
	if now.Before(r.draftDeadline) {
		r.armDraftTimer(r.draftDeadline.Sub(now))
		return false
	}
	return r.expireDraft(now)
}

func (r *roomActor) expireDraft(now time.Time) bool {
	if r.status != httpapi.RoomStatusDrafting || r.draftOffer == nil {
		return false
	}
	player := r.draftOffer.Player
	res, err := r.engine.AutoSelectBuff(player)
	if err != nil {
		r.mgr.opts.Logger.Warn("falha em AutoSelectBuff", "room", r.code, "err", err)
		r.stopTimer(&r.draftTimer)
		r.draftOffer = nil
		r.draftDeadline = time.Time{}
		r.status = httpapi.RoomStatusPlaying
		r.lastTurnTick = now
		r.armTurnTimer()
		r.broadcastRoomState()
		r.broadcastGameState()
		r.broadcastClockTick(now)
		return false
	}
	return r.completeDraftResolution(res, now)
}

func (r *roomActor) completeDraftResolution(res checkers.DraftResult, now time.Time) bool {
	r.stopTimer(&r.draftTimer)
	r.draftOffer = nil
	r.draftDeadline = time.Time{}
	r.huffedPiece = nil

	if res.GameOver {
		r.status = httpapi.RoomStatusFinished
		r.broadcastGameStateSnapshot(res.Snapshot, true)
		r.completeAndPersistMatch(res.Winner, res.WinReason, res.Snapshot.MoveCount, now)
		return true
	}

	r.status = httpapi.RoomStatusPlaying
	r.lastTurnTick = now
	r.armTurnTimer()

	r.broadcastRoomState()
	r.broadcastGameStateSnapshot(res.Snapshot, false)
	r.broadcastClockTick(now)
	return false
}

func (r *roomActor) onResign(cmd cmdResign) bool {
	switch r.status {
	case httpapi.RoomStatusWaiting:
		cmd.reply <- ErrGameNotStarted
		return false
	case httpapi.RoomStatusFinished:
		cmd.reply <- checkers.ErrGameOver
		return true
	}

	slot := r.slotByUserID(cmd.userID)
	if slot == nil {
		cmd.reply <- ErrNotInRoom
		return false
	}

	now := r.now()
	if r.status == httpapi.RoomStatusPlaying {
		_ = r.syncClock(now)
	}
	r.finishMatch(slot.color.Opponent(), checkers.WinReasonResign, r.engine.Snapshot().MoveCount, now)
	cmd.reply <- nil
	return true
}

func (r *roomActor) onDisconnect(cmd cmdDisconnect) {
	if r.status == httpapi.RoomStatusFinished {
		return
	}
	slot := r.slotByUserID(cmd.userID)
	if slot == nil || slot.sink != cmd.sink {
		return
	}

	disconnectedAt := cmd.at
	if disconnectedAt.IsZero() {
		disconnectedAt = r.now()
	}
	slot.connected = false
	slot.sink = nil
	slot.reconnectDeadline = disconnectedAt.Add(r.mgr.opts.ReconnectWindow)
	r.armReconnectTimer(slot.color, slot.reconnectDeadline.Sub(r.now()))

	if r.status == httpapi.RoomStatusPlaying || r.status == httpapi.RoomStatusDrafting {
		r.broadcastRoomState()
	}
	// Para salas waiting com tickTicker ainda nil, iniciamos tickTicker caso Now seja controlado em testes.
	if r.status == httpapi.RoomStatusWaiting && r.tickTicker == nil {
		r.tickTicker = time.NewTicker(r.mgr.opts.TickInterval)
	}
}

func (r *roomActor) onCancelWaiting(cmd cmdCancelWaiting) bool {
	if r.status == httpapi.RoomStatusWaiting && r.white != nil && r.white.user.ID == cmd.userID && r.black == nil {
		r.status = httpapi.RoomStatusFinished
		cmd.reply <- cancelWaitingResult{cancelled: true, active: false}
		return true
	}
	if r.status == httpapi.RoomStatusPlaying || r.status == httpapi.RoomStatusDrafting {
		cmd.reply <- cancelWaitingResult{cancelled: false, active: true}
		return false
	}
	cmd.reply <- cancelWaitingResult{cancelled: false, active: false}
	return false
}

func (r *roomActor) handlePeriodicTick() bool {
	if r.status == httpapi.RoomStatusFinished {
		return true
	}
	now := r.now()

	// Verifica janelas de reconexão vencidas (cobre relógio real e relógio injetado em testes).
	whiteExpired := r.white != nil && !r.white.connected && !r.white.reconnectDeadline.IsZero() && !now.Before(r.white.reconnectDeadline)
	blackExpired := r.black != nil && !r.black.connected && !r.black.reconnectDeadline.IsZero() && !now.Before(r.black.reconnectDeadline)
	switch {
	case whiteExpired && blackExpired:
		switch {
		case r.white.reconnectDeadline.Before(r.black.reconnectDeadline):
			return r.expireReconnect(checkers.ColorWhite, now)
		case r.black.reconnectDeadline.Before(r.white.reconnectDeadline):
			return r.expireReconnect(checkers.ColorBlack, now)
		default:
			if r.status == httpapi.RoomStatusPlaying {
				_ = r.syncClock(now)
			}
			r.finishMatch(checkers.ColorNone, checkers.WinReasonDisconnect, r.engine.Snapshot().MoveCount, now)
			return true
		}
	case whiteExpired:
		return r.expireReconnect(checkers.ColorWhite, now)
	case blackExpired:
		return r.expireReconnect(checkers.ColorBlack, now)
	}

	switch r.status {
	case httpapi.RoomStatusPlaying:
		if timedOut := r.syncClock(now); timedOut.Valid() {
			r.finishMatch(timedOut.Opponent(), checkers.WinReasonTimeout, r.engine.Snapshot().MoveCount, now)
			return true
		}
		r.broadcastClockTick(now)

	case httpapi.RoomStatusDrafting:
		if r.draftOffer != nil && !now.Before(r.draftDeadline) {
			return r.expireDraft(now)
		}
		r.broadcastClockTick(now)
	}
	return false
}

func (r *roomActor) handleTurnTimerExpired() bool {
	if r.status != httpapi.RoomStatusPlaying {
		return false
	}
	now := r.now()
	if timedOut := r.syncClock(now); timedOut.Valid() {
		r.finishMatch(timedOut.Opponent(), checkers.WinReasonTimeout, r.engine.Snapshot().MoveCount, now)
		return true
	}
	r.armTurnTimer()
	return false
}

func (r *roomActor) handleReconnectExpired(color checkers.Color) bool {
	slot := r.slotByColor(color)
	if slot == nil || slot.connected || slot.reconnectDeadline.IsZero() || r.status == httpapi.RoomStatusFinished {
		return false
	}
	now := r.now()
	if now.Before(slot.reconnectDeadline) {
		r.armReconnectTimer(color, slot.reconnectDeadline.Sub(now))
		return false
	}
	return r.expireReconnect(color, now)
}

func (r *roomActor) expireReconnect(color checkers.Color, now time.Time) bool {
	if r.status == httpapi.RoomStatusWaiting {
		r.status = httpapi.RoomStatusFinished
		return true
	}
	if r.status == httpapi.RoomStatusPlaying {
		_ = r.syncClock(now)
	}
	r.finishMatch(color.Opponent(), checkers.WinReasonDisconnect, r.engine.Snapshot().MoveCount, now)
	return true
}

func (r *roomActor) syncClock(now time.Time) checkers.Color {
	if r.status != httpapi.RoomStatusPlaying {
		return checkers.ColorNone
	}
	turn := r.engine.Snapshot().Turn
	elapsed := now.Sub(r.lastTurnTick)
	if elapsed > 0 {
		switch turn {
		case checkers.ColorWhite:
			r.whiteClock -= elapsed
			if r.whiteClock < 0 {
				r.whiteClock = 0
			}
		case checkers.ColorBlack:
			r.blackClock -= elapsed
			if r.blackClock < 0 {
				r.blackClock = 0
			}
		}
	}
	r.lastTurnTick = now

	if turn == checkers.ColorWhite && r.whiteClock <= 0 {
		return checkers.ColorWhite
	}
	if turn == checkers.ColorBlack && r.blackClock <= 0 {
		return checkers.ColorBlack
	}
	return checkers.ColorNone
}

func (r *roomActor) finishMatch(winner checkers.Color, reason checkers.WinReason, moveCount int, now time.Time) {
	if r.status == httpapi.RoomStatusFinished {
		return
	}
	r.status = httpapi.RoomStatusFinished
	r.completeAndPersistMatch(winner, reason, moveCount, now)
}

func (r *roomActor) completeAndPersistMatch(winner checkers.Color, reason checkers.WinReason, moveCount int, now time.Time) {
	r.stopAllTimers()

	var winnerUserID int64
	switch winner {
	case checkers.ColorWhite:
		if r.white != nil {
			winnerUserID = r.white.user.ID
		}
	case checkers.ColorBlack:
		if r.black != nil {
			winnerUserID = r.black.user.ID
		}
	}

	r.broadcastRoomState()
	r.broadcast(httpapi.OutgoingMessage{
		Type: httpapi.MsgGameOver,
		Payload: httpapi.GameOverPayload{
			RoomCode:     r.code,
			Winner:       winner,
			WinnerUserID: winnerUserID,
			Reason:       reason,
			WhiteClockMs: r.whiteClock.Milliseconds(),
			BlackClockMs: r.blackClock.Milliseconds(),
			MoveCount:    moveCount,
		},
	})

	if r.mgr.store != nil && r.white != nil && r.black != nil {
		rec := storage.MatchRecord{
			RoomCode:      r.code,
			Mode:          r.cfg.Mode,
			Ruleset:       r.cfg.Ruleset,
			WhiteUserID:   r.white.user.ID,
			WhiteName:     r.white.user.DisplayName(),
			WhiteUsername: r.white.user.Username,
			BlackUserID:   r.black.user.ID,
			BlackName:     r.black.user.DisplayName(),
			BlackUsername: r.black.user.Username,
			WinnerColor:   winner,
			WinnerUserID:  winnerUserID,
			WinReason:     reason,
			MoveCount:     moveCount,
			StartedAt:     r.startedAt,
			FinishedAt:    now,
		}
		if err := r.mgr.store.RecordMatch(context.Background(), rec); err != nil {
			r.mgr.opts.Logger.Error("falha ao persistir partida encerrada", "room", r.code, "err", err)
		}
	}
}

func (r *roomActor) buildRoomStatePayload(yourColor checkers.Color) httpapi.RoomStatePayload {
	players := make([]httpapi.RoomPlayerInfo, 0, 2)
	if r.white != nil {
		players = append(players, slotToInfo(r.white))
	}
	if r.black != nil {
		players = append(players, slotToInfo(r.black))
	}
	return httpapi.RoomStatePayload{
		Code:          r.code,
		Status:        r.status,
		Mode:          r.cfg.Mode,
		Ruleset:       r.cfg.Ruleset,
		CaptureRule:   r.cfg.CaptureRule,
		AllowHuffing:  r.cfg.AllowHuffing,
		Players:       players,
		YourColor:     yourColor,
		StartAppParam: "room_" + r.code,
	}
}

func slotToInfo(s *playerSlot) httpapi.RoomPlayerInfo {
	var deadlineMs int64
	if !s.connected && !s.reconnectDeadline.IsZero() {
		deadlineMs = s.reconnectDeadline.UnixMilli()
	}
	return httpapi.RoomPlayerInfo{
		TelegramUserID:          s.user.ID,
		Name:                    s.user.DisplayName(),
		Username:                s.user.Username,
		Color:                   s.color,
		Connected:               s.connected,
		ReconnectDeadlineUnixMs: deadlineMs,
	}
}

func (r *roomActor) buildGameStatePayload() httpapi.GameStatePayload {
	paused := r.status != httpapi.RoomStatusPlaying
	return httpapi.GameStatePayload{
		RoomCode:     r.code,
		CaptureRule:  r.cfg.CaptureRule,
		Snapshot:     r.engine.Snapshot(),
		LastMove:     r.lastMove,
		HuffedPiece:  r.huffedPiece,
		WhiteClockMs: r.whiteClock.Milliseconds(),
		BlackClockMs: r.blackClock.Milliseconds(),
		ClockPaused:  paused,
	}
}

func (r *roomActor) buildClockTickPayload(now time.Time) httpapi.ClockTickPayload {
	paused := r.status != httpapi.RoomStatusPlaying
	active := r.engine.Snapshot().Turn
	var draftRemMs int64
	if r.status == httpapi.RoomStatusDrafting && r.draftOffer != nil {
		active = r.draftOffer.Player
		rem := r.draftDeadline.Sub(now).Milliseconds()
		if rem < 0 {
			rem = 0
		}
		draftRemMs = rem
	}
	return httpapi.ClockTickPayload{
		RoomCode:         r.code,
		ActiveColor:      active,
		WhiteClockMs:     r.whiteClock.Milliseconds(),
		BlackClockMs:     r.blackClock.Milliseconds(),
		Paused:           paused,
		DraftRemainingMs: draftRemMs,
		ServerTimeUnixMs: now.UnixMilli(),
	}
}

func (r *roomActor) buildDraftOfferPayload(offer checkers.DraftOffer) httpapi.DraftOfferPayload {
	targets := make(map[checkers.BuffID][]checkers.Position)
	for _, b := range offer.Options {
		if valid := r.engine.ValidBuffTargets(offer.Player, b); len(valid) > 0 {
			copied := make([]checkers.Position, len(valid))
			copy(copied, valid)
			targets[b] = copied
		}
	}
	var validTargets map[checkers.BuffID][]checkers.Position
	if len(targets) > 0 {
		validTargets = targets
	}
	return httpapi.DraftOfferPayload{
		RoomCode:        r.code,
		Offer:           offer,
		ExpiresAtUnixMs: r.draftDeadline.UnixMilli(),
		DurationMs:      r.mgr.opts.DraftDuration.Milliseconds(),
		ValidTargets:    validTargets,
	}
}

func (r *roomActor) broadcastRoomState() {
	if r.white != nil {
		r.sendToSlot(r.white, httpapi.OutgoingMessage{
			Type:    httpapi.MsgRoomState,
			Payload: r.buildRoomStatePayload(checkers.ColorWhite),
		})
	}
	if r.black != nil {
		r.sendToSlot(r.black, httpapi.OutgoingMessage{
			Type:    httpapi.MsgRoomState,
			Payload: r.buildRoomStatePayload(checkers.ColorBlack),
		})
	}
}

func (r *roomActor) broadcastGameState() {
	r.broadcast(httpapi.OutgoingMessage{
		Type:    httpapi.MsgGameState,
		Payload: r.buildGameStatePayload(),
	})
}

func (r *roomActor) broadcastGameStateSnapshot(snap checkers.Snapshot, paused bool) {
	r.broadcast(httpapi.OutgoingMessage{
		Type: httpapi.MsgGameState,
		Payload: httpapi.GameStatePayload{
			RoomCode:     r.code,
			CaptureRule:  r.cfg.CaptureRule,
			Snapshot:     snap,
			LastMove:     r.lastMove,
			HuffedPiece:  r.huffedPiece,
			WhiteClockMs: r.whiteClock.Milliseconds(),
			BlackClockMs: r.blackClock.Milliseconds(),
			ClockPaused:  paused,
		},
	})
}

func (r *roomActor) broadcastClockTick(now time.Time) {
	r.broadcast(httpapi.OutgoingMessage{
		Type:    httpapi.MsgClockTick,
		Payload: r.buildClockTickPayload(now),
	})
}

func (r *roomActor) broadcast(msg httpapi.OutgoingMessage) {
	r.sendToSlot(r.white, msg)
	r.sendToSlot(r.black, msg)
}

func (r *roomActor) sendToSlot(slot *playerSlot, msg httpapi.OutgoingMessage) {
	if slot == nil || !slot.connected || slot.sink == nil {
		return
	}
	_ = slot.sink.Send(msg)
}

func (r *roomActor) slotByUserID(userID int64) *playerSlot {
	if r.white != nil && r.white.user.ID == userID {
		return r.white
	}
	if r.black != nil && r.black.user.ID == userID {
		return r.black
	}
	return nil
}

func (r *roomActor) slotByColor(color checkers.Color) *playerSlot {
	switch color {
	case checkers.ColorWhite:
		return r.white
	case checkers.ColorBlack:
		return r.black
	default:
		return nil
	}
}

func (r *roomActor) armTurnTimer() {
	r.stopTimer(&r.turnTimer)
	if r.status != httpapi.RoomStatusPlaying {
		return
	}
	rem := r.whiteClock
	if r.engine.Snapshot().Turn == checkers.ColorBlack {
		rem = r.blackClock
	}
	if rem <= 0 {
		rem = time.Millisecond
	}
	r.turnTimer = time.NewTimer(rem)
}

func (r *roomActor) armDraftTimer(d time.Duration) {
	r.stopTimer(&r.draftTimer)
	if d <= 0 {
		d = time.Millisecond
	}
	r.draftTimer = time.NewTimer(d)
}

func (r *roomActor) armReconnectTimer(color checkers.Color, d time.Duration) {
	if d <= 0 {
		d = time.Millisecond
	}
	switch color {
	case checkers.ColorWhite:
		r.stopTimer(&r.whiteRecTmr)
		r.whiteRecTmr = time.NewTimer(d)
	case checkers.ColorBlack:
		r.stopTimer(&r.blackRecTmr)
		r.blackRecTmr = time.NewTimer(d)
	}
}

func (r *roomActor) clearReconnectTimer(color checkers.Color) {
	switch color {
	case checkers.ColorWhite:
		r.stopTimer(&r.whiteRecTmr)
	case checkers.ColorBlack:
		r.stopTimer(&r.blackRecTmr)
	}
}

func (r *roomActor) stopTimer(tp **time.Timer) {
	if *tp != nil {
		if !(*tp).Stop() {
			select {
			case <-(*tp).C:
			default:
			}
		}
		*tp = nil
	}
}

func (r *roomActor) stopAllTimers() {
	if r.tickTicker != nil {
		r.tickTicker.Stop()
		r.tickTicker = nil
	}
	r.stopTimer(&r.turnTimer)
	r.stopTimer(&r.draftTimer)
	r.stopTimer(&r.whiteRecTmr)
	r.stopTimer(&r.blackRecTmr)
}

func (r *roomActor) unregister() {
	var whiteID, blackID int64
	if r.white != nil {
		whiteID = r.white.user.ID
	}
	if r.black != nil {
		blackID = r.black.user.ID
	}
	r.mgr.unregisterRoom(r, whiteID, blackID)
}
