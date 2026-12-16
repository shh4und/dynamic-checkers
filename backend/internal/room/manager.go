// Package room gerencia salas de jogo, fila rápida (matchmaking), relógios,
// drafts de buffs e janelas de reconexão usando uma goroutine actor por sala.
package room

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"time"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
	"damas-tma/internal/httpapi"
	"damas-tma/internal/storage"
)

type domainError struct {
	code string
	msg  string
}

func (e domainError) Error() string     { return e.msg }
func (e domainError) ErrorCode() string { return e.code }

// Erros de domínio do gerenciador de salas.
var (
	ErrManagerClosed       error = domainError{code: "manager_closed", msg: "gerenciador de salas encerrado"}
	ErrInvalidRoomCode     error = domainError{code: "invalid_room_code", msg: "código de sala inválido"}
	ErrRoomNotFound        error = domainError{code: "room_not_found", msg: "sala não encontrada"}
	ErrRoomFull            error = domainError{code: "room_full", msg: "sala já está cheia"}
	ErrRoomFinished        error = domainError{code: "room_finished", msg: "partida já encerrada"}
	ErrGameNotStarted      error = domainError{code: "game_not_started", msg: "partida ainda não iniciou"}
	ErrNotInRoom           error = domainError{code: "not_in_room", msg: "jogador não está em nenhuma sala"}
	ErrAlreadyInActiveRoom error = domainError{code: "already_in_active_room", msg: "jogador já participa de uma partida ativa"}
)

const (
	defaultClassicClockDuration = 4 * time.Minute
	defaultDynamicClockDuration = 3 * time.Minute
	defaultDraftDuration        = 10 * time.Second
	defaultReconnectWindow      = 30 * time.Second
	defaultTickInterval         = 1 * time.Second
	roomCodeAlphabet            = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	roomCodeLength              = 6
)

// MatchStore define a interface mínima de persistência utilizada pelo gerenciador de salas.
type MatchStore interface {
	UpsertUser(ctx context.Context, user auth.User) error
	RecordMatch(ctx context.Context, m storage.MatchRecord) error
}

var (
	_ MatchStore          = (*storage.Store)(nil)
	_ httpapi.RoomManager = (*Manager)(nil)
)

// Options configura temporizadores, variante padrão e dependências do Manager.
type Options struct {
	ClockDuration        time.Duration
	ClassicClockDuration time.Duration
	DynamicClockDuration time.Duration
	DraftDuration        time.Duration
	ReconnectWindow      time.Duration
	TickInterval         time.Duration
	DefaultRuleset       checkers.Ruleset
	Logger               *slog.Logger
	Now                  func() time.Time
}

func normalizeOptions(opts Options) Options {
	if opts.ClassicClockDuration <= 0 {
		opts.ClassicClockDuration = defaultClassicClockDuration
	}
	if opts.DynamicClockDuration <= 0 {
		opts.DynamicClockDuration = defaultDynamicClockDuration
	}
	if opts.DraftDuration <= 0 {
		opts.DraftDuration = defaultDraftDuration
	}
	if opts.ReconnectWindow <= 0 {
		opts.ReconnectWindow = defaultReconnectWindow
	}
	if opts.TickInterval <= 0 {
		opts.TickInterval = defaultTickInterval
	}
	if opts.DefaultRuleset == "" {
		opts.DefaultRuleset = checkers.RulesetBrazilian
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return opts
}

func (m *Manager) clockDurationForMode(mode checkers.Mode) time.Duration {
	if m.opts.ClockDuration > 0 {
		return m.opts.ClockDuration
	}
	if mode == checkers.ModeDynamic {
		return m.opts.DynamicClockDuration
	}
	return m.opts.ClassicClockDuration
}

type queueEntry struct {
	user auth.User
	sink httpapi.ClientSink
	cfg  checkers.Config
}

// Manager implementa httpapi.RoomManager coordenando salas ativas e a fila rápida.
type Manager struct {
	engineFactory httpapi.EngineFactory
	store         MatchStore
	opts          Options

	mu        sync.Mutex
	closed    bool
	rooms     map[string]*roomActor
	userRooms map[int64]*roomActor
	queue     []queueEntry
	wg        sync.WaitGroup
}

// NewManager instancia um novo gerenciador de salas.
func NewManager(engineFactory httpapi.EngineFactory, store MatchStore, opts Options) *Manager {
	if isNilStore(store) {
		store = nil
	}
	return &Manager{
		engineFactory: engineFactory,
		store:         store,
		opts:          normalizeOptions(opts),
		rooms:         make(map[string]*roomActor),
		userRooms:     make(map[int64]*roomActor),
	}
}

func isNilStore(s MatchStore) bool {
	if s == nil {
		return true
	}
	v := reflect.ValueOf(s)
	return v.Kind() == reflect.Ptr && v.IsNil()
}

// NormalizeRoomCode aceita tanto "AB12CD"/"ab12cd" quanto "room_AB12CD".
func NormalizeRoomCode(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if code, ok := auth.ParseRoomStartParam(trimmed); ok {
		return code, nil
	}
	upper := strings.ToUpper(trimmed)
	if len(upper) != roomCodeLength {
		return "", ErrInvalidRoomCode
	}
	for _, r := range upper {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return "", ErrInvalidRoomCode
		}
	}
	return upper, nil
}

func (m *Manager) normalizeMatchConfig(mode checkers.Mode, ruleset checkers.Ruleset, captureRule checkers.CaptureRule, allowHuffing bool) (checkers.Config, error) {
	if ruleset == "" {
		ruleset = m.opts.DefaultRuleset
	}
	cfg, err := checkers.NormalizeConfig(checkers.Config{
		Mode:         mode,
		Ruleset:      ruleset,
		CaptureRule:  captureRule,
		AllowHuffing: allowHuffing,
		Seed:         randomSeed(),
	})
	if err != nil {
		return checkers.Config{}, err
	}
	return cfg, nil
}

func randomSeed() int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		v := int64(binary.LittleEndian.Uint64(b[:]) & 0x7fffffffffffffff)
		if v != 0 {
			return v
		}
	}
	return time.Now().UnixNano()
}

func generateCodeLocked(existing map[string]*roomActor) (string, error) {
	maxIdx := big.NewInt(int64(len(roomCodeAlphabet)))
	for attempt := 0; attempt < 64; attempt++ {
		var sb strings.Builder
		sb.Grow(roomCodeLength)
		for i := 0; i < roomCodeLength; i++ {
			n, err := rand.Int(rand.Reader, maxIdx)
			if err != nil {
				return "", fmt.Errorf("gerar código aleatório: %w", err)
			}
			sb.WriteByte(roomCodeAlphabet[n.Int64()])
		}
		code := sb.String()
		if _, collision := existing[code]; !collision {
			return code, nil
		}
	}
	return "", errors.New("falha ao gerar código único de sala")
}

func (m *Manager) upsertUserBestEffort(ctx context.Context, user auth.User) {
	if m.store == nil || user.ID == 0 {
		return
	}
	if err := m.store.UpsertUser(ctx, user); err != nil {
		m.opts.Logger.Warn("falha ao salvar usuário no SQLite", "user_id", user.ID, "err", err)
	}
}

func (m *Manager) removeFromQueueLocked(userID int64, matchSink httpapi.ClientSink) {
	for i := 0; i < len(m.queue); i++ {
		if m.queue[i].user.ID != userID {
			continue
		}
		if matchSink != nil && m.queue[i].sink != matchSink {
			continue
		}
		m.queue = append(m.queue[:i], m.queue[i+1:]...)
		i--
	}
}

// prepareUserForNewRoom garante que o usuário não está preso em uma partida ativa,
// remove-o da fila rápida e encerra eventual sala "waiting" anterior criada por ele.
func (m *Manager) prepareUserForNewRoom(userID int64) error {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return ErrManagerClosed
		}
		m.removeFromQueueLocked(userID, nil)
		existing := m.userRooms[userID]
		m.mu.Unlock()

		if existing == nil {
			return nil
		}

		// Consulta/encerra se for apenas uma sala waiting solitária.
		cancelled, active := existing.cancelIfWaiting(userID)
		if active {
			return ErrAlreadyInActiveRoom
		}
		if cancelled {
			<-existing.done
			return nil
		}
		// A sala terminou entre a leitura e o comando; limpa se ainda apontar para ela.
		m.mu.Lock()
		if m.userRooms[userID] == existing {
			delete(m.userRooms, userID)
		}
		m.mu.Unlock()
	}
}

// CreateRoom cria uma nova sala privada com código de 6 caracteres e coloca o criador como Brancas.
func (m *Manager) CreateRoom(ctx context.Context, user auth.User, sink httpapi.ClientSink, req httpapi.CreateRoomPayload) (string, error) {
	if m.engineFactory == nil {
		return "", errors.New("engineFactory não configurada")
	}
	cfg, err := m.normalizeMatchConfig(req.Mode, req.Ruleset, req.CaptureRule, req.AllowHuffing)
	if err != nil {
		return "", err
	}
	if err := m.prepareUserForNewRoom(user.ID); err != nil {
		return "", err
	}
	m.upsertUserBestEffort(ctx, user)

	eng, err := m.engineFactory(cfg)
	if err != nil {
		return "", err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return "", ErrManagerClosed
	}
	if prev := m.userRooms[user.ID]; prev != nil {
		m.mu.Unlock()
		return "", ErrAlreadyInActiveRoom
	}
	code, err := generateCodeLocked(m.rooms)
	if err != nil {
		m.mu.Unlock()
		return "", err
	}

	r := newRoomActor(m, code, cfg, eng, playerSlot{
		user:      user,
		color:     checkers.ColorWhite,
		sink:      sink,
		connected: true,
	}, nil)
	m.rooms[code] = r
	m.userRooms[user.ID] = r
	m.wg.Add(1)
	m.mu.Unlock()

	go r.run()
	return code, nil
}

// JoinRoom entra em uma sala existente (ou reconecta se o jogador já pertencer a ela).
func (m *Manager) JoinRoom(ctx context.Context, user auth.User, sink httpapi.ClientSink, rawCode string) error {
	code, err := NormalizeRoomCode(rawCode)
	if err != nil {
		return err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrManagerClosed
	}
	target := m.rooms[code]
	existing := m.userRooms[user.ID]
	if target != nil && existing == target {
		m.removeFromQueueLocked(user.ID, nil)
		m.mu.Unlock()
		m.upsertUserBestEffort(ctx, user)
		ok, recErr := target.reconnect(ctx, user, sink)
		if recErr != nil {
			return recErr
		}
		if !ok {
			return ErrRoomFinished
		}
		return nil
	}
	m.mu.Unlock()

	if target == nil {
		return ErrRoomNotFound
	}
	if err := m.prepareUserForNewRoom(user.ID); err != nil {
		return err
	}
	m.upsertUserBestEffort(ctx, user)

	return target.join(ctx, user, sink)
}

// QuickMatch coloca o jogador na fila rápida ou pareia imediatamente com outro jogador compatível (FIFO).
func (m *Manager) QuickMatch(ctx context.Context, user auth.User, sink httpapi.ClientSink, req httpapi.QuickMatchPayload) error {
	if m.engineFactory == nil {
		return errors.New("engineFactory não configurada")
	}
	captureRule := req.CaptureRule
	if captureRule == "" && !req.AllowHuffing {
		captureRule = checkers.CaptureRuleOfficial
	}
	cfg, err := m.normalizeMatchConfig(req.Mode, req.Ruleset, captureRule, req.AllowHuffing)
	if err != nil {
		return err
	}
	if err := m.prepareUserForNewRoom(user.ID); err != nil {
		return err
	}
	m.upsertUserBestEffort(ctx, user)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrManagerClosed
	}
	if prev := m.userRooms[user.ID]; prev != nil {
		m.mu.Unlock()
		return ErrAlreadyInActiveRoom
	}

	// Remove entrada anterior do mesmo usuário (caso tenha chamado QuickMatch duas vezes).
	m.removeFromQueueLocked(user.ID, nil)

	matchIdx := -1
	for i, entry := range m.queue {
		if entry.user.ID == user.ID {
			continue
		}
		if entry.cfg.Mode == cfg.Mode &&
			entry.cfg.Ruleset == cfg.Ruleset &&
			entry.cfg.CaptureRule == cfg.CaptureRule {
			matchIdx = i
			break
		}
	}

	if matchIdx == -1 {
		m.queue = append(m.queue, queueEntry{
			user: user,
			sink: sink,
			cfg:  cfg,
		})
		m.mu.Unlock()
		return nil
	}

	opponent := m.queue[matchIdx]
	m.queue = append(m.queue[:matchIdx], m.queue[matchIdx+1:]...)

	code, err := generateCodeLocked(m.rooms)
	if err != nil {
		// Devolve oponente para o início da fila em caso improvável de erro.
		m.queue = append([]queueEntry{opponent}, m.queue...)
		m.mu.Unlock()
		return err
	}

	eng, err := m.engineFactory(cfg)
	if err != nil {
		m.queue = append([]queueEntry{opponent}, m.queue...)
		m.mu.Unlock()
		return err
	}

	blackSlot := &playerSlot{
		user:      user,
		color:     checkers.ColorBlack,
		sink:      sink,
		connected: true,
	}
	r := newRoomActor(m, code, cfg, eng, playerSlot{
		user:      opponent.user,
		color:     checkers.ColorWhite,
		sink:      opponent.sink,
		connected: true,
	}, blackSlot)

	m.rooms[code] = r
	m.userRooms[opponent.user.ID] = r
	m.userRooms[user.ID] = r
	m.wg.Add(1)
	m.mu.Unlock()

	go r.run()
	return nil
}

// Reconnect tenta reanexar a conexão de um usuário a uma sala existente dentro da janela de reconexão.
func (m *Manager) Reconnect(ctx context.Context, user auth.User, sink httpapi.ClientSink) (bool, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false, ErrManagerClosed
	}
	r := m.userRooms[user.ID]
	m.mu.Unlock()

	if r == nil {
		return false, nil
	}
	m.upsertUserBestEffort(ctx, user)
	return r.reconnect(ctx, user, sink)
}

// HandleMove encaminha um lance ao actor da sala do jogador.
func (m *Manager) HandleMove(ctx context.Context, userID int64, req httpapi.MakeMovePayload) error {
	r, err := m.roomForUser(userID)
	if err != nil {
		return err
	}
	return r.applyMove(ctx, userID, req)
}

// HandleSelectBuff encaminha a escolha de buff ao actor da sala do jogador.
func (m *Manager) HandleSelectBuff(ctx context.Context, userID int64, req httpapi.SelectBuffPayload) error {
	r, err := m.roomForUser(userID)
	if err != nil {
		return err
	}
	return r.selectBuff(ctx, userID, req)
}

// HandleResign processa a desistência do jogador na partida em andamento.
func (m *Manager) HandleResign(ctx context.Context, userID int64) error {
	r, err := m.roomForUser(userID)
	if err != nil {
		return err
	}
	return r.resign(ctx, userID)
}

// HandleDisconnect remove o jogador da fila rápida (se aplicável) e notifica a sala caso sink seja a sessão atual.
func (m *Manager) HandleDisconnect(userID int64, sink httpapi.ClientSink) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.removeFromQueueLocked(userID, sink)
	r := m.userRooms[userID]
	m.mu.Unlock()

	if r != nil {
		r.disconnect(userID, sink, m.opts.Now())
	}
}

// Close encerra todas as salas e aguarda o término limpo de todas as goroutines actor.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.wg.Wait()
		return
	}
	m.closed = true
	m.queue = nil
	active := make([]*roomActor, 0, len(m.rooms))
	for _, r := range m.rooms {
		active = append(active, r)
	}
	m.mu.Unlock()

	for _, r := range active {
		r.stop()
	}
	m.wg.Wait()
}

func (m *Manager) roomForUser(userID int64) (*roomActor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrManagerClosed
	}
	r := m.userRooms[userID]
	if r == nil {
		return nil, ErrNotInRoom
	}
	return r, nil
}

func (m *Manager) bindUserToRoom(userID int64, r *roomActor) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	if cur := m.userRooms[userID]; cur != nil && cur != r {
		return ErrAlreadyInActiveRoom
	}
	if m.rooms[r.code] != r {
		return ErrRoomFinished
	}
	m.userRooms[userID] = r
	return nil
}

func (m *Manager) unregisterRoom(r *roomActor, userIDs ...int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rooms[r.code] == r {
		delete(m.rooms, r.code)
	}
	for _, id := range userIDs {
		if id != 0 && m.userRooms[id] == r {
			delete(m.userRooms, id)
		}
	}
}
