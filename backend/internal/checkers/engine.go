package checkers

import (
	"math/rand/v2"
	"slices"
)

type engine struct {
	cfg             Config
	rng             *rand.Rand
	board           [BoardSize][BoardSize]*Piece
	turn            Color
	momentum        map[Color]int
	activeBuffs     map[Color][]ActiveBuff
	sealedCells     []SealedCell
	pendingDraft    *DraftOffer
	draftSeq        int
	moveCount       int
	noProgressPlies int
	gameOver        bool
	winner          Color
	winReason       WinReason
}

// New cria uma nova instância determinística do motor de Damas 8x8.
func New(cfg Config) (Engine, error) {
	normCfg, err := NormalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	s1, s2 := derivePCGSeed(normCfg.Seed)
	e := &engine{
		cfg:  normCfg,
		rng:  rand.New(rand.NewPCG(s1, s2)),
		turn: ColorWhite,
		momentum: map[Color]int{
			ColorWhite: 0,
			ColorBlack: 0,
		},
		activeBuffs: map[Color][]ActiveBuff{
			ColorWhite: {},
			ColorBlack: {},
		},
	}
	e.initStandardBoard()
	return e, nil
}

func derivePCGSeed(seed int64) (uint64, uint64) {
	x := uint64(seed)
	s1 := splitmix64(&x)
	s2 := splitmix64(&x)
	return s1, s2
}

func splitmix64(state *uint64) uint64 {
	*state += 0x9e3779b97f4a7c15
	z := *state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (e *engine) initStandardBoard() {
	nextID := 1
	// Pretas nas linhas 0, 1 e 2.
	for r := 0; r <= 2; r++ {
		for c := 0; c < BoardSize; c++ {
			pos := Position{Row: r, Col: c}
			if !pos.IsDark() {
				continue
			}
			e.board[r][c] = &Piece{
				ID:    nextID,
				Color: ColorBlack,
				King:  false,
				Pos:   pos,
			}
			nextID++
		}
	}
	// Brancas nas linhas 5, 6 e 7.
	for r := 5; r <= 7; r++ {
		for c := 0; c < BoardSize; c++ {
			pos := Position{Row: r, Col: c}
			if !pos.IsDark() {
				continue
			}
			e.board[r][c] = &Piece{
				ID:    nextID,
				Color: ColorWhite,
				King:  false,
				Pos:   pos,
			}
			nextID++
		}
	}
}

func (e *engine) Config() Config {
	return e.cfg
}

func (e *engine) GameOver() (bool, Color, WinReason) {
	return e.gameOver, e.winner, e.winReason
}

func (e *engine) LegalMoves(color Color) []Move {
	if e.gameOver || e.pendingDraft != nil || !color.Valid() {
		return nil
	}
	return cloneMoves(e.computeLegalMoves(color))
}

func (e *engine) Snapshot() Snapshot {
	pieces := make([]Piece, 0, 24)
	for r := 0; r < BoardSize; r++ {
		for c := 0; c < BoardSize; c++ {
			if p := e.board[r][c]; p != nil {
				pieces = append(pieces, *p)
			}
		}
	}

	momentumCopy := map[Color]int{
		ColorWhite: e.momentum[ColorWhite],
		ColorBlack: e.momentum[ColorBlack],
	}

	activeBuffsCopy := map[Color][]ActiveBuff{
		ColorWhite: cloneActiveBuffs(e.activeBuffs[ColorWhite]),
		ColorBlack: cloneActiveBuffs(e.activeBuffs[ColorBlack]),
	}

	var sealedCopy []SealedCell
	if len(e.sealedCells) > 0 {
		sealedCopy = slices.Clone(e.sealedCells)
	}

	var legalCopy []Move
	if !e.gameOver && e.pendingDraft == nil {
		legalCopy = cloneMoves(e.computeLegalMoves(e.turn))
	}

	return Snapshot{
		Mode:            e.cfg.Mode,
		Ruleset:         e.cfg.Ruleset,
		CaptureRule:     e.cfg.CaptureRule,
		AllowHuffing:    e.cfg.AllowHuffing,
		Turn:            e.turn,
		Pieces:          pieces,
		Momentum:        momentumCopy,
		ActiveBuffs:     activeBuffsCopy,
		SealedCells:     sealedCopy,
		PendingDraft:    cloneDraftOffer(e.pendingDraft),
		LegalMoves:      legalCopy,
		MoveCount:       e.moveCount,
		NoProgressPlies: e.noProgressPlies,
		GameOver:        e.gameOver,
		Winner:          e.winner,
		WinReason:       e.winReason,
	}
}

func cloneActiveBuffs(src []ActiveBuff) []ActiveBuff {
	if len(src) == 0 {
		return []ActiveBuff{}
	}
	out := make([]ActiveBuff, len(src))
	copy(out, src)
	return out
}

func cloneDraftOffer(src *DraftOffer) *DraftOffer {
	if src == nil {
		return nil
	}
	return &DraftOffer{
		DraftID: src.DraftID,
		Player:  src.Player,
		Options: slices.Clone(src.Options),
	}
}

func (e *engine) isSealed(pos Position) bool {
	for _, sc := range e.sealedCells {
		if sc.Pos == pos && sc.RemainingPlies > 0 {
			return true
		}
	}
	return false
}

func (e *engine) ApplyMove(color Color, move Move) (MoveResult, error) {
	if e.gameOver {
		return MoveResult{}, ErrGameOver
	}
	if e.pendingDraft != nil {
		return MoveResult{}, ErrDraftPending
	}
	if !color.Valid() || color != e.turn {
		return MoveResult{}, ErrNotYourTurn
	}
	if !move.From.IsDark() || !move.To.IsDark() {
		return MoveResult{}, ErrInvalidMove
	}
	piece := e.board[move.From.Row][move.From.Col]
	if piece == nil || piece.Color != color {
		return MoveResult{}, ErrInvalidMove
	}

	majorityCaptures, completeCaptures, subMajority, simple := e.computeMoveSets(color)
	capturesAvailable := len(majorityCaptures) > 0

	var matched Move
	var ok bool
	switch e.cfg.CaptureRule {
	case CaptureRuleFree:
		allowed := make([]Move, 0, len(completeCaptures)+len(simple))
		allowed = append(allowed, completeCaptures...)
		allowed = append(allowed, simple...)
		matched, ok = matchClientMove(move, allowed)
		if !ok {
			return MoveResult{}, ErrInvalidMove
		}
	default:
		primary := simple
		if capturesAvailable {
			primary = majorityCaptures
		}
		matched, ok = matchClientMove(move, primary)
		if !ok {
			if capturesAvailable {
				if _, subOK := matchClientMove(move, subMajority); subOK {
					if e.cfg.CaptureRule == CaptureRuleHuffing {
						return e.applyHuff(color, move, majorityCaptures), nil
					}
					return MoveResult{}, ErrMajorityCapture
				}
				if _, simpOK := matchClientMove(move, simple); simpOK {
					if e.cfg.CaptureRule == CaptureRuleHuffing {
						return e.applyHuff(color, move, majorityCaptures), nil
					}
					return MoveResult{}, ErrMandatoryCapture
				}
			}
			return MoveResult{}, ErrInvalidMove
		}
	}

	wasMan := !piece.King

	// Move a peça para a casa final.
	e.board[matched.From.Row][matched.From.Col] = nil
	piece.Pos = matched.To
	e.board[matched.To.Row][matched.To.Col] = piece

	// Remove ao final do lance todas as peças inimigas capturadas na sequência.
	for _, capPos := range matched.Captured {
		e.board[capPos.Row][capPos.Col] = nil
	}

	// Coroação ocorre apenas quando a pedra encerra o lance na fileira de coroação.
	promoted := false
	if wasMan && matched.To.Row == promotionRow(color) {
		piece.King = true
		promoted = true
	}

	e.moveCount++
	if wasMan || len(matched.Captured) > 0 {
		e.noProgressPlies = 0
	} else {
		e.noProgressPlies++
	}

	e.tickPlyCounters(color)

	if e.cfg.Mode == ModeDynamic {
		gained := len(matched.Captured)
		if promoted {
			gained++
		}
		if gained > 0 {
			e.momentum[color] = min(MomentumMax, e.momentum[color]+gained)
		}
	}

	e.evaluatePostMoveEnd(color)

	var draftTriggered *DraftOffer
	if !e.gameOver && e.cfg.Mode == ModeDynamic && e.momentum[color] >= MomentumMax {
		e.momentum[color] = 0
		offer := e.createDraft(color)
		e.pendingDraft = offer
		draftTriggered = cloneDraftOffer(offer)
	} else {
		e.turn = color.Opponent()
	}

	return MoveResult{
		Move:           cloneMove(matched),
		Captured:       slices.Clone(matched.Captured),
		Promoted:       promoted,
		DraftTriggered: draftTriggered,
		GameOver:       e.gameOver,
		Winner:         e.winner,
		WinReason:      e.winReason,
		Snapshot:       e.Snapshot(),
	}, nil
}

func (e *engine) applyHuff(color Color, attempted Move, legalCaptures []Move) MoveResult {
	hasLegalFrom := func(pos Position) bool {
		for _, m := range legalCaptures {
			if m.From == pos {
				return true
			}
		}
		return false
	}

	huffPos := attempted.From
	if !hasLegalFrom(huffPos) {
		found := false
		for r := 0; r < BoardSize && !found; r++ {
			for c := 0; c < BoardSize; c++ {
				pos := Position{Row: r, Col: c}
				if p := e.board[r][c]; p != nil && p.Color == color && hasLegalFrom(pos) {
					huffPos = pos
					found = true
					break
				}
			}
		}
	}

	e.board[huffPos.Row][huffPos.Col] = nil
	e.moveCount++
	e.noProgressPlies = 0
	e.tickPlyCounters(color)

	e.turn = color.Opponent()
	e.evaluatePostTurnEnd()

	hp := huffPos
	return MoveResult{
		Move:        cloneMove(attempted),
		HuffedPiece: &hp,
		GameOver:    e.gameOver,
		Winner:      e.winner,
		WinReason:   e.winReason,
		Snapshot:    e.Snapshot(),
	}
}

func (e *engine) tickPlyCounters(actingColor Color) {
	// Decrementa buffs temporários ativos do jogador que acabou de agir.
	if list := e.activeBuffs[actingColor]; len(list) > 0 {
		next := list[:0]
		for _, ab := range list {
			ab.RemainingTurns--
			if ab.RemainingTurns > 0 {
				next = append(next, ab)
			}
		}
		e.activeBuffs[actingColor] = next
	}

	// ShieldTurns decrementa em 1 ao final de cada meia-jogada.
	for r := 0; r < BoardSize; r++ {
		for c := 0; c < BoardSize; c++ {
			if p := e.board[r][c]; p != nil && p.ShieldTurns > 0 {
				p.ShieldTurns--
			}
		}
	}

	// SealedCells decrementam em 1 a cada meia-jogada e somem ao chegar a 0.
	if len(e.sealedCells) > 0 {
		next := e.sealedCells[:0]
		for _, sc := range e.sealedCells {
			sc.RemainingPlies--
			if sc.RemainingPlies > 0 {
				next = append(next, sc)
			}
		}
		e.sealedCells = next
	}
}

func (e *engine) countPieces(color Color) int {
	total := 0
	for r := 0; r < BoardSize; r++ {
		for c := 0; c < BoardSize; c++ {
			if p := e.board[r][c]; p != nil && p.Color == color {
				total++
			}
		}
	}
	return total
}

func (e *engine) setGameOver(winner Color, reason WinReason) {
	e.gameOver = true
	e.winner = winner
	e.winReason = reason
}

func (e *engine) evaluatePostMoveEnd(mover Color) {
	if e.gameOver {
		return
	}
	opp := mover.Opponent()
	if e.countPieces(opp) == 0 {
		e.setGameOver(mover, WinReasonNoPieces)
		return
	}
	if e.countPieces(mover) == 0 {
		e.setGameOver(opp, WinReasonNoPieces)
		return
	}
	if len(e.computeLegalMoves(opp)) == 0 {
		e.setGameOver(mover, WinReasonNoMoves)
		return
	}
	if e.noProgressPlies >= MaxNoProgressPlies {
		e.setGameOver(ColorNone, WinReasonDrawMoves)
	}
}

func (e *engine) evaluatePostTurnEnd() {
	if e.gameOver {
		return
	}
	opp := e.turn.Opponent()
	if e.countPieces(e.turn) == 0 {
		e.setGameOver(opp, WinReasonNoPieces)
		return
	}
	if e.countPieces(opp) == 0 {
		e.setGameOver(e.turn, WinReasonNoPieces)
		return
	}
	if len(e.computeLegalMoves(e.turn)) == 0 {
		e.setGameOver(opp, WinReasonNoMoves)
		return
	}
	if e.noProgressPlies >= MaxNoProgressPlies {
		e.setGameOver(ColorNone, WinReasonDrawMoves)
	}
}
