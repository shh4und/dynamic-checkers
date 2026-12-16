package checkers

import (
	"fmt"
	"slices"
)

const (
	anchorShieldDuration = 2
	sealedCellDuration   = 4
	activeBuffDuration   = 1
)

func isTargetedBuff(buff BuffID) bool {
	switch buff {
	case BuffAnchorShield, BuffSealedCell, BuffShockwave, BuffFlashPromotion:
		return true
	default:
		return false
	}
}

// ValidBuffTargets retorna os alvos válidos em ordem determinística (linha, depois coluna)
// para buffs com alvo e nil para buffs sem alvo.
func (e *engine) ValidBuffTargets(color Color, buff BuffID) []Position {
	if !color.Valid() {
		return nil
	}

	switch buff {
	case BuffPhantomStep, BuffTacticalRetreat, BuffOvercharge:
		return nil

	case BuffAnchorShield, BuffShockwave:
		var targets []Position
		for r := 0; r < BoardSize; r++ {
			for c := 0; c < BoardSize; c++ {
				p := e.board[r][c]
				if p != nil && p.Color == color {
					targets = append(targets, p.Pos)
				}
			}
		}
		return targets

	case BuffSealedCell:
		var targets []Position
		for r := 0; r < BoardSize; r++ {
			for c := 0; c < BoardSize; c++ {
				pos := Position{Row: r, Col: c}
				if !pos.IsDark() {
					continue
				}
				if e.board[r][c] == nil && !e.isSealed(pos) {
					targets = append(targets, pos)
				}
			}
		}
		return targets

	case BuffFlashPromotion:
		var targets []Position
		for r := 0; r < BoardSize; r++ {
			for c := 0; c < BoardSize; c++ {
				p := e.board[r][c]
				if p != nil && p.Color == color && !p.King {
					targets = append(targets, p.Pos)
				}
			}
		}
		return targets

	default:
		return nil
	}
}

func (e *engine) eligibleDraftBuffs(color Color) []BuffID {
	var eligible []BuffID
	for _, b := range AllBuffs {
		if isTargetedBuff(b) {
			if len(e.ValidBuffTargets(color, b)) == 0 {
				continue
			}
		}
		eligible = append(eligible, b)
	}
	return eligible
}

func (e *engine) createDraft(color Color) *DraftOffer {
	e.draftSeq++
	eligible := e.eligibleDraftBuffs(color)
	pool := slices.Clone(eligible)

	// Embaralhamento parcial Fisher-Yates usando o PRNG determinístico da partida.
	count := min(DraftOptionCount, len(pool))
	for i := 0; i < count; i++ {
		j := i + e.rng.IntN(len(pool)-i)
		pool[i], pool[j] = pool[j], pool[i]
	}

	return &DraftOffer{
		DraftID: fmt.Sprintf("draft-%d", e.draftSeq),
		Player:  color,
		Options: slices.Clone(pool[:count]),
	}
}

func (e *engine) defaultBuffTarget(color Color, buff BuffID) (Position, bool) {
	switch buff {
	case BuffAnchorShield:
		// Peça aliada mais avançada sem escudo; se todas tiverem escudo, a peça aliada mais avançada.
		var best *Position
		bestRank := -1
		for _, onlyUnshielded := range []bool{true, false} {
			for r := 0; r < BoardSize; r++ {
				for c := 0; c < BoardSize; c++ {
					p := e.board[r][c]
					if p == nil || p.Color != color {
						continue
					}
					if onlyUnshielded && p.ShieldTurns > 0 {
						continue
					}
					rank := advanceRank(color, p.Pos)
					if best == nil || rank > bestRank {
						pos := p.Pos
						best = &pos
						bestRank = rank
					}
				}
			}
			if best != nil {
				return *best, true
			}
		}
		return Position{}, false

	case BuffSealedCell:
		// Casa escura vazia não selada mais próxima do centro (3.5, 3.5), desempate linha/coluna.
		targets := e.ValidBuffTargets(color, BuffSealedCell)
		if len(targets) == 0 {
			return Position{}, false
		}
		best := targets[0]
		bestDist := centerDistSq4(best)
		for _, pos := range targets[1:] {
			d := centerDistSq4(pos)
			if d < bestDist {
				best = pos
				bestDist = d
			}
		}
		return best, true

	case BuffShockwave:
		// Peça aliada com mais inimigos diagonalmente adjacentes, desempate mais avançada, depois linha/coluna.
		var best *Position
		bestAdj := -1
		bestRank := -1
		opp := color.Opponent()

		for r := 0; r < BoardSize; r++ {
			for c := 0; c < BoardSize; c++ {
				p := e.board[r][c]
				if p == nil || p.Color != color {
					continue
				}
				adj := e.countAdjacentColor(p.Pos, opp)
				rank := advanceRank(color, p.Pos)
				if best == nil || adj > bestAdj || (adj == bestAdj && rank > bestRank) {
					pos := p.Pos
					best = &pos
					bestAdj = adj
					bestRank = rank
				}
			}
		}
		if best == nil {
			return Position{}, false
		}
		return *best, true

	case BuffFlashPromotion:
		// Pedra aliada mais avançada, desempate linha/coluna.
		var best *Position
		bestRank := -1
		for r := 0; r < BoardSize; r++ {
			for c := 0; c < BoardSize; c++ {
				p := e.board[r][c]
				if p == nil || p.Color != color || p.King {
					continue
				}
				rank := advanceRank(color, p.Pos)
				if best == nil || rank > bestRank {
					pos := p.Pos
					best = &pos
					bestRank = rank
				}
			}
		}
		if best == nil {
			return Position{}, false
		}
		return *best, true

	default:
		return Position{}, false
	}
}

func centerDistSq4(pos Position) int {
	dr2 := 2*pos.Row - (BoardSize - 1)
	dc2 := 2*pos.Col - (BoardSize - 1)
	return dr2*dr2 + dc2*dc2
}

func (e *engine) countAdjacentColor(pos Position, targetColor Color) int {
	count := 0
	for _, d := range diagDirs {
		adj := Position{Row: pos.Row + d[0], Col: pos.Col + d[1]}
		if !adj.InBounds() {
			continue
		}
		occ := e.board[adj.Row][adj.Col]
		if occ != nil && occ.Color == targetColor {
			count++
		}
	}
	return count
}

func (e *engine) SelectBuff(color Color, sel BuffSelection) (DraftResult, error) {
	return e.resolveDraft(color, sel, false)
}

func (e *engine) AutoSelectBuff(color Color) (DraftResult, error) {
	if e.gameOver {
		return DraftResult{}, ErrGameOver
	}
	if e.pendingDraft == nil {
		return DraftResult{}, ErrNoPendingDraft
	}
	if !color.Valid() || color != e.pendingDraft.Player {
		return DraftResult{}, ErrNotYourTurn
	}
	if len(e.pendingDraft.Options) == 0 {
		return DraftResult{}, ErrInvalidBuff
	}
	sel := BuffSelection{
		DraftID: e.pendingDraft.DraftID,
		BuffID:  e.pendingDraft.Options[0],
		Target:  nil,
	}
	return e.resolveDraft(color, sel, true)
}

func (e *engine) resolveDraft(color Color, sel BuffSelection, autoSelected bool) (DraftResult, error) {
	if e.gameOver {
		return DraftResult{}, ErrGameOver
	}
	if e.pendingDraft == nil {
		return DraftResult{}, ErrNoPendingDraft
	}
	if !color.Valid() || color != e.pendingDraft.Player {
		return DraftResult{}, ErrNotYourTurn
	}
	if sel.DraftID != "" && sel.DraftID != e.pendingDraft.DraftID {
		return DraftResult{}, ErrInvalidDraftID
	}
	if !slices.Contains(e.pendingDraft.Options, sel.BuffID) {
		return DraftResult{}, ErrInvalidBuff
	}

	var resolvedTarget *Position
	if isTargetedBuff(sel.BuffID) {
		validTargets := e.ValidBuffTargets(color, sel.BuffID)
		if sel.Target != nil {
			if !slices.Contains(validTargets, *sel.Target) {
				return DraftResult{}, ErrInvalidBuffTarget
			}
			t := *sel.Target
			resolvedTarget = &t
		} else {
			def, ok := e.defaultBuffTarget(color, sel.BuffID)
			if !ok {
				return DraftResult{}, ErrInvalidBuffTarget
			}
			resolvedTarget = &def
		}
	} else if sel.Target != nil {
		return DraftResult{}, ErrInvalidBuffTarget
	}

	draftID := e.pendingDraft.DraftID
	e.applyBuffEffect(color, sel.BuffID, resolvedTarget)
	e.pendingDraft = nil

	extraTurn := false
	if sel.BuffID == BuffOvercharge {
		extraTurn = true
		e.turn = color
	} else {
		e.turn = color.Opponent()
	}

	e.evaluatePostTurnEnd()

	var outTarget *Position
	if resolvedTarget != nil {
		t := *resolvedTarget
		outTarget = &t
	}

	return DraftResult{
		DraftID:      draftID,
		Player:       color,
		Selected:     sel.BuffID,
		Target:       outTarget,
		AutoSelected: autoSelected,
		ExtraTurn:    extraTurn,
		GameOver:     e.gameOver,
		Winner:       e.winner,
		WinReason:    e.winReason,
		Snapshot:     e.Snapshot(),
	}, nil
}

func (e *engine) applyBuffEffect(color Color, buff BuffID, target *Position) {
	switch buff {
	case BuffPhantomStep, BuffTacticalRetreat:
		e.addActiveBuff(color, buff, activeBuffDuration)

	case BuffAnchorShield:
		if target != nil {
			if p := e.board[target.Row][target.Col]; p != nil && p.Color == color {
				p.ShieldTurns = anchorShieldDuration
			}
		}

	case BuffSealedCell:
		if target != nil && !e.isSealed(*target) {
			e.sealedCells = append(e.sealedCells, SealedCell{
				Pos:            *target,
				Owner:          color,
				RemainingPlies: sealedCellDuration,
			})
		}

	case BuffShockwave:
		if target != nil {
			opp := color.Opponent()
			for _, d := range diagDirs {
				dr, dc := d[0], d[1]
				adj := Position{Row: target.Row + dr, Col: target.Col + dc}
				if !adj.InBounds() {
					continue
				}
				enemy := e.board[adj.Row][adj.Col]
				if enemy == nil || enemy.Color != opp {
					continue
				}
				dest := Position{Row: target.Row + 2*dr, Col: target.Col + 2*dc}
				if !dest.InBounds() || e.board[dest.Row][dest.Col] != nil || e.isSealed(dest) {
					continue
				}
				e.board[adj.Row][adj.Col] = nil
				enemy.Pos = dest
				e.board[dest.Row][dest.Col] = enemy
			}
		}

	case BuffFlashPromotion:
		if target != nil {
			if p := e.board[target.Row][target.Col]; p != nil && p.Color == color {
				p.King = true
			}
		}

	case BuffOvercharge:
		// A vez permanece com o jogador; tratada na transição de turno de resolveDraft.
	}
}

func (e *engine) addActiveBuff(color Color, buff BuffID, turns int) {
	list := e.activeBuffs[color]
	for i := range list {
		if list[i].BuffID == buff {
			list[i].RemainingTurns = turns
			return
		}
	}
	e.activeBuffs[color] = append(list, ActiveBuff{
		BuffID:         buff,
		RemainingTurns: turns,
	})
}

func (e *engine) hasActiveBuff(color Color, buff BuffID) bool {
	for _, ab := range e.activeBuffs[color] {
		if ab.BuffID == buff && ab.RemainingTurns > 0 {
			return true
		}
	}
	return false
}
