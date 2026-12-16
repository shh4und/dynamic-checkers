package checkers

import "slices"

var diagDirs = [4][2]int{
	{-1, -1},
	{-1, +1},
	{+1, -1},
	{+1, +1},
}

func forwardDir(c Color) int {
	if c == ColorWhite {
		return -1
	}
	return +1
}

func promotionRow(c Color) int {
	if c == ColorWhite {
		return 0
	}
	return BoardSize - 1
}

func advanceRank(c Color, pos Position) int {
	if c == ColorWhite {
		return (BoardSize - 1) - pos.Row
	}
	return pos.Row
}

func cloneMove(m Move) Move {
	out := Move{
		From: m.From,
		To:   m.To,
	}
	if len(m.Path) > 0 {
		out.Path = slices.Clone(m.Path)
	}
	if len(m.Captured) > 0 {
		out.Captured = slices.Clone(m.Captured)
	}
	return out
}

func cloneMoves(ms []Move) []Move {
	if len(ms) == 0 {
		return nil
	}
	out := make([]Move, len(ms))
	for i, m := range ms {
		out[i] = cloneMove(m)
	}
	return out
}

// computeMoveSets calcula os lances de captura por maioria, capturas abaixo da maioria
// (incluindo completas menores e prefixos parciais) e movimentos simples válidos para color.
func (e *engine) computeMoveSets(color Color) (majorityCaptures []Move, completeCaptures []Move, subMajority []Move, simple []Move) {
	if !color.Valid() {
		return nil, nil, nil, nil
	}
	hasPhantom := e.hasActiveBuff(color, BuffPhantomStep)
	hasRetreat := e.hasActiveBuff(color, BuffTacticalRetreat)

	var partialCaptures []Move

	for r := 0; r < BoardSize; r++ {
		for c := 0; c < BoardSize; c++ {
			p := e.board[r][c]
			if p == nil || p.Color != color {
				continue
			}
			comp, part := e.generatePieceCaptures(p, hasPhantom)
			completeCaptures = append(completeCaptures, comp...)
			partialCaptures = append(partialCaptures, part...)
		}
	}

	maxCap := 0
	for _, m := range completeCaptures {
		if len(m.Captured) > maxCap {
			maxCap = len(m.Captured)
		}
	}

	simple = e.generateAllSimpleMoves(color, hasPhantom, hasRetreat)

	if maxCap > 0 {
		for _, m := range completeCaptures {
			if len(m.Captured) == maxCap {
				majorityCaptures = append(majorityCaptures, m)
			} else {
				subMajority = append(subMajority, m)
			}
		}
		for _, m := range partialCaptures {
			if len(m.Captured) < maxCap {
				subMajority = append(subMajority, m)
			}
		}
		return majorityCaptures, completeCaptures, subMajority, simple
	}

	return nil, nil, nil, simple
}

func (e *engine) computeLegalMoves(color Color) []Move {
	majorityCaptures, completeCaptures, _, simple := e.computeMoveSets(color)
	switch e.cfg.CaptureRule {
	case CaptureRuleFree, CaptureRuleHuffing:
		out := make([]Move, 0, len(completeCaptures)+len(simple))
		out = append(out, completeCaptures...)
		out = append(out, simple...)
		return out
	default:
		if len(majorityCaptures) > 0 {
			return majorityCaptures
		}
		return simple
	}
}

func (e *engine) generateAllSimpleMoves(color Color, hasPhantom, hasRetreat bool) []Move {
	var moves []Move
	fDir := forwardDir(color)

	for r := 0; r < BoardSize; r++ {
		for c := 0; c < BoardSize; c++ {
			p := e.board[r][c]
			if p == nil || p.Color != color {
				continue
			}
			from := p.Pos

			if !p.King {
				for _, d := range diagDirs {
					dr, dc := d[0], d[1]
					if dr != fDir && !hasRetreat {
						continue
					}
					adj := Position{Row: r + dr, Col: c + dc}
					if !adj.InBounds() {
						continue
					}
					adjPiece := e.board[adj.Row][adj.Col]
					if adjPiece == nil {
						if !hasPhantom && e.isSealed(adj) {
							continue
						}
						moves = append(moves, Move{
							From: from,
							To:   adj,
							Path: []Position{adj},
						})
					} else if hasPhantom && adjPiece.Color == color {
						// Passo Fantasma: salta sobre 1 peça aliada adjacente pousando na casa vazia logo atrás.
						behind := Position{Row: r + 2*dr, Col: c + 2*dc}
						if behind.InBounds() && e.board[behind.Row][behind.Col] == nil {
							moves = append(moves, Move{
								From: from,
								To:   behind,
								Path: []Position{behind},
							})
						}
					}
				}
				continue
			}

			// Dama voadora: movimento simples em longo alcance nas 4 diagonais.
			for _, d := range diagDirs {
				dr, dc := d[0], d[1]
				for dist := 1; dist < BoardSize; dist++ {
					target := Position{Row: r + dist*dr, Col: c + dist*dc}
					if !target.InBounds() {
						break
					}
					if !hasPhantom && e.isSealed(target) {
						break
					}
					occ := e.board[target.Row][target.Col]
					if occ != nil {
						if dist == 1 && hasPhantom && occ.Color == color {
							behind := Position{Row: r + 2*dr, Col: c + 2*dc}
							if behind.InBounds() && e.board[behind.Row][behind.Col] == nil {
								moves = append(moves, Move{
									From: from,
									To:   behind,
									Path: []Position{behind},
								})
							}
						}
						break
					}
					moves = append(moves, Move{
						From: from,
						To:   target,
						Path: []Position{target},
					})
				}
			}
		}
	}

	return moves
}

func (e *engine) generatePieceCaptures(p *Piece, hasPhantom bool) (complete []Move, partial []Move) {
	origin := p.Pos
	var path []Position
	var captured []Position
	var capturedPos [BoardSize][BoardSize]bool

	boardAt := func(pos Position) *Piece {
		if pos == origin {
			return nil
		}
		return e.board[pos.Row][pos.Col]
	}

	var dfsMan func(cur Position)
	dfsMan = func(cur Position) {
		foundContinuation := false
		for _, d := range diagDirs {
			dr, dc := d[0], d[1]
			enemyPos := Position{Row: cur.Row + dr, Col: cur.Col + dc}
			landPos := Position{Row: cur.Row + 2*dr, Col: cur.Col + 2*dc}
			if !landPos.InBounds() {
				continue
			}
			if !hasPhantom && (e.isSealed(enemyPos) || e.isSealed(landPos)) {
				continue
			}
			enemy := boardAt(enemyPos)
			if enemy == nil || enemy.Color == p.Color || enemy.ShieldTurns > 0 || capturedPos[enemyPos.Row][enemyPos.Col] {
				continue
			}
			if boardAt(landPos) != nil {
				continue
			}

			foundContinuation = true
			capturedPos[enemyPos.Row][enemyPos.Col] = true
			path = append(path, landPos)
			captured = append(captured, enemyPos)

			dfsMan(landPos)

			captured = captured[:len(captured)-1]
			path = path[:len(path)-1]
			capturedPos[enemyPos.Row][enemyPos.Col] = false
		}

		if len(captured) > 0 {
			mv := Move{
				From:     origin,
				To:       cur,
				Path:     slices.Clone(path),
				Captured: slices.Clone(captured),
			}
			if !foundContinuation {
				complete = append(complete, mv)
			} else {
				partial = append(partial, mv)
			}
		}
	}

	var dfsKing func(cur Position)
	dfsKing = func(cur Position) {
		foundContinuation := false
		for _, d := range diagDirs {
			dr, dc := d[0], d[1]
			for dist := 1; dist < BoardSize; dist++ {
				scanPos := Position{Row: cur.Row + dist*dr, Col: cur.Col + dist*dc}
				if !scanPos.InBounds() {
					break
				}
				if !hasPhantom && e.isSealed(scanPos) {
					break
				}
				occ := boardAt(scanPos)
				if occ == nil {
					continue
				}
				// Encontrou peça na diagonal: só pode saltar se for inimiga, sem escudo e ainda não capturada neste lance.
				if occ.Color == p.Color || occ.ShieldTurns > 0 || capturedPos[scanPos.Row][scanPos.Col] {
					break
				}
				enemyPos := scanPos

				// Explora todas as casas livres de pouso após a peça capturada.
				for landDist := 1; landDist < BoardSize; landDist++ {
					landPos := Position{Row: enemyPos.Row + landDist*dr, Col: enemyPos.Col + landDist*dc}
					if !landPos.InBounds() {
						break
					}
					if !hasPhantom && e.isSealed(landPos) {
						break
					}
					if boardAt(landPos) != nil {
						break
					}

					foundContinuation = true
					capturedPos[enemyPos.Row][enemyPos.Col] = true
					path = append(path, landPos)
					captured = append(captured, enemyPos)

					dfsKing(landPos)

					captured = captured[:len(captured)-1]
					path = path[:len(path)-1]
					capturedPos[enemyPos.Row][enemyPos.Col] = false
				}

				// Não é permitido saltar duas peças de uma vez sem pouso intermediário.
				break
			}
		}

		if len(captured) > 0 {
			mv := Move{
				From:     origin,
				To:       cur,
				Path:     slices.Clone(path),
				Captured: slices.Clone(captured),
			}
			if !foundContinuation {
				complete = append(complete, mv)
			} else {
				partial = append(partial, mv)
			}
		}
	}

	if p.King {
		dfsKing(origin)
	} else {
		dfsMan(origin)
	}

	return complete, partial
}

func matchClientMove(req Move, candidates []Move) (Move, bool) {
	if len(req.Path) == 0 {
		for _, cand := range candidates {
			if cand.From != req.From || cand.To != req.To {
				continue
			}
			if len(req.Captured) > 0 && !slices.Equal(cand.Captured, req.Captured) {
				continue
			}
			return cand, true
		}
		return Move{}, false
	}

	for _, cand := range candidates {
		if cand.From != req.From || cand.To != req.To {
			continue
		}
		if !slices.Equal(cand.Path, req.Path) {
			continue
		}
		if len(req.Captured) > 0 && !slices.Equal(cand.Captured, req.Captured) {
			continue
		}
		return cand, true
	}
	return Move{}, false
}
