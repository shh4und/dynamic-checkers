package checkers

import (
	"errors"
	"slices"
	"testing"
)

// setupCustomBoard limpa o tabuleiro interno para cenários determinísticos de teste de regras.
func setupCustomBoard(t *testing.T, cfg Config, turn Color, pieces []Piece) *engine {
	t.Helper()
	engIface, err := New(cfg)
	if err != nil {
		t.Fatalf("New(%+v) erro inesperado: %v", cfg, err)
	}
	e := engIface.(*engine)
	e.board = [BoardSize][BoardSize]*Piece{}
	e.turn = turn
	for i := range pieces {
		p := pieces[i]
		if !p.Pos.IsDark() {
			t.Fatalf("peça de teste em casa clara inválida: %+v", p.Pos)
		}
		if p.ID == 0 {
			p.ID = i + 1
		}
		cp := p
		e.board[p.Pos.Row][p.Pos.Col] = &cp
	}
	return e
}

func TestNewAndNormalizeConfig(t *testing.T) {
	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New(Config{}) falhou: %v", err)
	}
	gotCfg := eng.Config()
	if gotCfg.Mode != ModeClassic || gotCfg.Ruleset != RulesetBrazilian {
		t.Fatalf("config padrão inesperada: %+v", gotCfg)
	}

	if _, err := New(Config{Mode: "invalid"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("esperava ErrInvalidConfig para modo inválido, obteve %v", err)
	}
	if _, err := New(Config{Ruleset: "english"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("esperava ErrInvalidConfig para ruleset inválido, obteve %v", err)
	}

	snap := eng.Snapshot()
	if snap.Turn != ColorWhite {
		t.Fatalf("esperava vez inicial de %q, obteve %q", ColorWhite, snap.Turn)
	}
	if len(snap.Pieces) != 24 {
		t.Fatalf("esperava 24 peças iniciais, obteve %d", len(snap.Pieces))
	}

	whiteCount, blackCount := 0, 0
	for _, p := range snap.Pieces {
		if !p.Pos.IsDark() {
			t.Fatalf("peça inicial fora de casa escura: %+v", p)
		}
		switch p.Color {
		case ColorBlack:
			blackCount++
			if p.Pos.Row < 0 || p.Pos.Row > 2 {
				t.Fatalf("peça preta em linha inicial inválida: %+v", p)
			}
		case ColorWhite:
			whiteCount++
			if p.Pos.Row < 5 || p.Pos.Row > 7 {
				t.Fatalf("peça branca em linha inicial inválida: %+v", p)
			}
		default:
			t.Fatalf("cor inválida: %+v", p)
		}
	}
	if whiteCount != 12 || blackCount != 12 {
		t.Fatalf("contagem de peças incorreta: brancas=%d pretas=%d", whiteCount, blackCount)
	}

	whiteMoves := eng.LegalMoves(ColorWhite)
	blackMoves := eng.LegalMoves(ColorBlack)
	if len(whiteMoves) != 7 || len(blackMoves) != 7 {
		t.Fatalf("esperava 7 lances iniciais para cada lado, obteve brancas=%d pretas=%d", len(whiteMoves), len(blackMoves))
	}
}

func TestSnapshotDeepCopy(t *testing.T) {
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 42}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{Row: 5, Col: 2}, ShieldTurns: 1},
		{ID: 2, Color: ColorBlack, Pos: Position{Row: 2, Col: 3}},
	})
	e.addActiveBuff(ColorWhite, BuffPhantomStep, 1)
	e.sealedCells = append(e.sealedCells, SealedCell{Pos: Position{Row: 3, Col: 4}, Owner: ColorBlack, RemainingPlies: 3})
	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffOvercharge, BuffAnchorShield, BuffSealedCell},
	}

	snap1 := e.Snapshot()
	// Em ordem linha/coluna: Pieces[0] é a preta em (2,3), Pieces[1] é a branca em (5,2).
	snap1.Pieces[1].King = true
	snap1.Pieces[1].Pos = Position{Row: 0, Col: 1}
	snap1.Momentum[ColorWhite] = 99
	snap1.ActiveBuffs[ColorWhite][0].RemainingTurns = 99
	snap1.SealedCells[0].RemainingPlies = 99
	snap1.PendingDraft.Options[0] = BuffShockwave

	snap2 := e.Snapshot()
	if snap2.Pieces[1].King || snap2.Pieces[1].Pos != (Position{Row: 5, Col: 2}) {
		t.Fatalf("mutação em Snapshot.Pieces vazou para estado interno: %+v", snap2.Pieces[1])
	}
	if snap2.Momentum[ColorWhite] != 0 {
		t.Fatalf("mutação em Snapshot.Momentum vazou: %v", snap2.Momentum)
	}
	if snap2.ActiveBuffs[ColorWhite][0].RemainingTurns != 1 {
		t.Fatalf("mutação em Snapshot.ActiveBuffs vazou: %+v", snap2.ActiveBuffs)
	}
	if snap2.SealedCells[0].RemainingPlies != 3 {
		t.Fatalf("mutação em Snapshot.SealedCells vazou: %+v", snap2.SealedCells)
	}
	if snap2.PendingDraft.Options[0] != BuffOvercharge {
		t.Fatalf("mutação em Snapshot.PendingDraft vazou: %+v", snap2.PendingDraft)
	}

	e.pendingDraft = nil
	snap3 := e.Snapshot()
	origTo := snap3.LegalMoves[0].Path[0]
	snap3.LegalMoves[0].Path[0] = Position{Row: 0, Col: 0}
	snap4 := e.Snapshot()
	if snap4.LegalMoves[0].Path[0] != origTo {
		t.Fatalf("mutação em Snapshot.LegalMoves.Path vazou")
	}
}

func TestSimpleMovesAndBasicErrors(t *testing.T) {
	eng, _ := New(Config{})

	// Vez errada.
	if _, err := eng.ApplyMove(ColorBlack, Move{From: Position{2, 1}, To: Position{3, 0}}); !errors.Is(err, ErrNotYourTurn) {
		t.Fatalf("esperava ErrNotYourTurn, obteve %v", err)
	}
	// Casa clara / fora do tabuleiro / casa vazia / peça adversária / recuo ilegal.
	invalidMoves := []Move{
		{From: Position{5, 0}, To: Position{4, 0}},  // destino casa clara
		{From: Position{5, 0}, To: Position{4, -1}}, // fora do tabuleiro
		{From: Position{4, 1}, To: Position{3, 2}},  // casa origem vazia
		{From: Position{2, 1}, To: Position{3, 2}},  // peça do oponente
	}
	for _, mv := range invalidMoves {
		if _, err := eng.ApplyMove(ColorWhite, mv); !errors.Is(err, ErrInvalidMove) {
			t.Fatalf("lance %+v deveria retornar ErrInvalidMove, obteve %v", mv, err)
		}
	}

	res, err := eng.ApplyMove(ColorWhite, Move{From: Position{5, 0}, To: Position{4, 1}})
	if err != nil {
		t.Fatalf("lance inicial válido falhou: %v", err)
	}
	if res.Snapshot.Turn != ColorBlack || res.Snapshot.MoveCount != 1 {
		t.Fatalf("snapshot inesperado após 1º lance: turn=%s count=%d", res.Snapshot.Turn, res.Snapshot.MoveCount)
	}

	// Pretas avançam; depois brancas tentam recuar pedra comum sem buff -> ErrInvalidMove.
	if _, err := eng.ApplyMove(ColorBlack, Move{From: Position{2, 1}, To: Position{3, 0}}); err != nil {
		t.Fatalf("lance preto falhou: %v", err)
	}
	if _, err := eng.ApplyMove(ColorWhite, Move{From: Position{4, 1}, To: Position{5, 0}}); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("recuo de pedra sem buff deveria retornar ErrInvalidMove, obteve %v", err)
	}
}

func TestManBackwardCaptureMultiCaptureAndDiamondPaths(t *testing.T) {
	// Losango completo de 4 capturas (incluindo capturas para frente e para trás)
	// com duas rotas distintas compartilhando o mesmo From=(5,2) e To=(5,2):
	// Horária:      (5,2) -> (3,0) -> (1,2) -> (3,4) -> (5,2)
	// Anti-horária: (5,2) -> (3,4) -> (1,2) -> (3,0) -> (5,2)
	pieces := []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 2}},
		{ID: 2, Color: ColorBlack, Pos: Position{4, 1}},
		{ID: 3, Color: ColorBlack, Pos: Position{2, 1}},
		{ID: 4, Color: ColorBlack, Pos: Position{4, 3}},
		{ID: 5, Color: ColorBlack, Pos: Position{2, 3}},
		{ID: 6, Color: ColorBlack, Pos: Position{0, 7}},
	}

	// 1) Path vazio escolhe deterministicamente a primeira rota canônica (horária).
	e1 := setupCustomBoard(t, Config{}, ColorWhite, pieces)
	res1, err := e1.ApplyMove(ColorWhite, Move{From: Position{5, 2}, To: Position{5, 2}})
	if err != nil {
		t.Fatalf("ApplyMove com Path vazio em rotas múltiplas falhou: %v", err)
	}
	expectedClockwise := []Position{{3, 0}, {1, 2}, {3, 4}, {5, 2}}
	if !slices.Equal(res1.Move.Path, expectedClockwise) || len(res1.Captured) != 4 {
		t.Fatalf("esperava rota canônica %v (4 capturas), obteve %+v", expectedClockwise, res1.Move)
	}

	// 2) Path explícito seleciona exatamente a rota anti-horária.
	e2 := setupCustomBoard(t, Config{}, ColorWhite, pieces)
	counterClockwise := []Position{{3, 4}, {1, 2}, {3, 0}, {5, 2}}
	res2, err := e2.ApplyMove(ColorWhite, Move{From: Position{5, 2}, To: Position{5, 2}, Path: counterClockwise})
	if err != nil {
		t.Fatalf("ApplyMove com Path explícito falhou: %v", err)
	}
	if !slices.Equal(res2.Move.Path, counterClockwise) || len(res2.Captured) != 4 {
		t.Fatalf("resultado inesperado na rota anti-horária: %+v", res2)
	}

	// 3) Path explícito inválido deve retornar ErrInvalidMove.
	e3 := setupCustomBoard(t, Config{}, ColorWhite, pieces)
	if _, err := e3.ApplyMove(ColorWhite, Move{
		From: Position{5, 2},
		To:   Position{5, 2},
		Path: []Position{{3, 2}, {1, 2}, {3, 0}, {5, 2}},
	}); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("esperava ErrInvalidMove para Path inválido, obteve %v", err)
	}
}

func TestTurkishStrikeNoDuplicateJumpAndPiecesRemainDuringSequence(t *testing.T) {
	// Golpe Turco: dama branca em (4,1), peças pretas formando um circuito onde tentar
	// saltar novamente ou pousar sobre peça já capturada seria ilegal.
	// Dama em (5,0): captura (4,1)->pousa (2,3), vira para (3,4)->pousa (4,5),
	// vira para (5,4)->pousa (6,3), vira para (5,2)->NÃO pode saltar (4,1) de novo!
	e := setupCustomBoard(t, Config{}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: true, Pos: Position{5, 0}},
		{ID: 2, Color: ColorBlack, Pos: Position{4, 1}},
		{ID: 3, Color: ColorBlack, Pos: Position{3, 4}},
		{ID: 4, Color: ColorBlack, Pos: Position{5, 4}},
		{ID: 5, Color: ColorBlack, Pos: Position{5, 2}},
	})

	moves := e.LegalMoves(ColorWhite)
	if len(moves) == 0 {
		t.Fatalf("esperava capturas legais")
	}
	for _, mv := range moves {
		if len(mv.Captured) > 4 {
			t.Fatalf("saltou a mesma peça duas vezes! lance: %+v", mv)
		}
		// Verifica unicidade de todas as posições capturadas.
		seen := map[Position]bool{}
		for _, cp := range mv.Captured {
			if seen[cp] {
				t.Fatalf("peça em %+v capturada duas vezes no mesmo lance: %+v", cp, mv)
			}
			seen[cp] = true
		}
		// Se capturou as 4 peças terminando após (5,2), a única casa livre antes de (4,1) bloqueada é inexistente!
		// De (6,3) saltando (5,2), a casa logo após (5,2) é (4,1), que AINDA está ocupada pela peça capturada no 1º salto!
		// Portanto, não é possível capturar as 4 peças nessa ordem — o máximo legal deve ser 3!
		if len(mv.Captured) != 3 {
			t.Fatalf("peça capturada em (4,1) deveria permanecer bloqueando o pouso até o fim do lance; obteve %d capturas: %+v", len(mv.Captured), mv)
		}
	}
}

func TestCrowningOnlyAtEndOfSequence(t *testing.T) {
	// Pedra branca em (2,1) salta (1,2) pousando na fileira de coroação (0,3),
	// mas tem captura obrigatória para trás sobre (1,4) terminando em (2,5): NÃO deve coroar!
	e := setupCustomBoard(t, Config{}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: false, Pos: Position{2, 1}},
		{ID: 2, Color: ColorBlack, Pos: Position{1, 2}},
		{ID: 3, Color: ColorBlack, Pos: Position{1, 4}},
		{ID: 4, Color: ColorBlack, Pos: Position{0, 7}},
	})

	res, err := e.ApplyMove(ColorWhite, Move{From: Position{2, 1}, To: Position{2, 5}})
	if err != nil {
		t.Fatalf("captura passando pela fileira de coroação falhou: %v", err)
	}
	if res.Promoted {
		t.Fatalf("pedra não deve coroar apenas por passar na última fileira durante captura múltipla")
	}
	for _, p := range res.Snapshot.Pieces {
		if p.Color == ColorWhite && p.King {
			t.Fatalf("peça branca virou dama indevidamente: %+v", p)
		}
	}

	// Agora pedra branca encerrando captura múltipla em row == 0 DEVE coroar.
	e2 := setupCustomBoard(t, Config{}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: false, Pos: Position{4, 1}},
		{ID: 2, Color: ColorBlack, Pos: Position{3, 2}},
		{ID: 3, Color: ColorBlack, Pos: Position{1, 4}},
		{ID: 4, Color: ColorBlack, Pos: Position{0, 7}},
	})
	res2, err := e2.ApplyMove(ColorWhite, Move{From: Position{4, 1}, To: Position{0, 5}})
	if err != nil {
		t.Fatalf("captura terminando na fileira de coroação falhou: %v", err)
	}
	if !res2.Promoted {
		t.Fatalf("pedra terminando na fileira de coroação deveria promover")
	}
}

func TestFlyingKingCaptureContinuationRestriction(t *testing.T) {
	// Dama branca em (7,0), preta em (5,2), casas livres após ela: (4,3), (3,4), (2,5), (1,6), (0,7).
	// Outra preta em (2,3) com (1,2) livre: somente pousando em (3,4) existe a 2ª captura para (1,2)!
	e := setupCustomBoard(t, Config{}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: true, Pos: Position{7, 0}},
		{ID: 2, Color: ColorBlack, Pos: Position{5, 2}},
		{ID: 3, Color: ColorBlack, Pos: Position{2, 3}},
		{ID: 4, Color: ColorBlack, Pos: Position{0, 1}},
	})

	legal := e.LegalMoves(ColorWhite)
	// De (3,4) saltando (2,3) pode pousar em (1,2) (já que (0,1) está ocupada). Logo existe apenas 1 lance legal!
	if len(legal) != 1 {
		t.Fatalf("esperava exatamente 1 lance legal de dama voadora com continuação, obteve %d: %+v", len(legal), legal)
	}
	if legal[0].To != (Position{1, 2}) || !slices.Equal(legal[0].Path, []Position{{3, 4}, {1, 2}}) {
		t.Fatalf("lance legal inesperado: %+v", legal[0])
	}

	// Tentar pousar em (4,3) (apenas 1 captura) viola a Lei da Maioria -> ErrMajorityCapture.
	if _, err := e.ApplyMove(ColorWhite, Move{From: Position{7, 0}, To: Position{4, 3}}); !errors.Is(err, ErrMajorityCapture) {
		t.Fatalf("esperava ErrMajorityCapture ao pousar fora da continuação, obteve %v", err)
	}
}

func TestMandatoryAndMajorityCaptureAcrossRulesets(t *testing.T) {
	for _, ruleset := range []Ruleset{RulesetBrazilian, RulesetInternational} {
		t.Run(string(ruleset), func(t *testing.T) {
			// Peça branca A em (5,0) pode capturar 1 peça ((4,1)->(3,2)) ou mover simples? Não, tem captura.
			// Peça branca B em (5,4) pode capturar 2 peças ((4,5)->(3,6) e (2,5)->(1,4)).
			// Peça branca C em (7,0) só tem lance simples para (6,1).
			e := setupCustomBoard(t, Config{Mode: ModeClassic, Ruleset: ruleset}, ColorWhite, []Piece{
				{ID: 1, Color: ColorWhite, Pos: Position{5, 0}},
				{ID: 2, Color: ColorWhite, Pos: Position{5, 4}},
				{ID: 3, Color: ColorWhite, Pos: Position{7, 0}},
				{ID: 4, Color: ColorBlack, Pos: Position{4, 1}},
				{ID: 5, Color: ColorBlack, Pos: Position{4, 5}},
				{ID: 6, Color: ColorBlack, Pos: Position{2, 5}},
			})

			// Lance simples com captura disponível -> ErrMandatoryCapture.
			if _, err := e.ApplyMove(ColorWhite, Move{From: Position{7, 0}, To: Position{6, 1}}); !errors.Is(err, ErrMandatoryCapture) {
				t.Fatalf("esperava ErrMandatoryCapture, obteve %v", err)
			}

			// Captura de 1 peça quando há captura de 2 peças -> ErrMajorityCapture.
			if _, err := e.ApplyMove(ColorWhite, Move{From: Position{5, 0}, To: Position{3, 2}}); !errors.Is(err, ErrMajorityCapture) {
				t.Fatalf("esperava ErrMajorityCapture para 1 captura vs 2, obteve %v", err)
			}

			// Parar no meio da captura dupla ((5,4)->(3,6)) -> ErrMajorityCapture.
			if _, err := e.ApplyMove(ColorWhite, Move{From: Position{5, 4}, To: Position{3, 6}}); !errors.Is(err, ErrMajorityCapture) {
				t.Fatalf("esperava ErrMajorityCapture ao parar captura dupla pela metade, obteve %v", err)
			}

			// Executar a captura majoritária de 2 peças funciona.
			res, err := e.ApplyMove(ColorWhite, Move{From: Position{5, 4}, To: Position{1, 4}})
			if err != nil {
				t.Fatalf("captura majoritária falhou: %v", err)
			}
			if len(res.Captured) != 2 {
				t.Fatalf("esperava 2 peças capturadas, obteve %d", len(res.Captured))
			}
		})
	}
}

func TestAllowHuffingSopro(t *testing.T) {
	cfg := Config{Mode: ModeClassic, Ruleset: RulesetBrazilian, AllowHuffing: true}

	// Caso 1: move.From tinha captura legal própria, mas tentou lance simples -> sopra move.From.
	e1 := setupCustomBoard(t, cfg, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 2}},
		{ID: 2, Color: ColorWhite, Pos: Position{5, 6}},
		{ID: 3, Color: ColorBlack, Pos: Position{4, 1}},
		{ID: 4, Color: ColorBlack, Pos: Position{4, 5}},
	})
	res1, err := e1.ApplyMove(ColorWhite, Move{From: Position{5, 6}, To: Position{4, 7}})
	if err != nil {
		t.Fatalf("sopro não deveria retornar erro, obteve %v", err)
	}
	if res1.HuffedPiece == nil || *res1.HuffedPiece != (Position{5, 6}) {
		t.Fatalf("esperava sopro na própria peça infratora (5,6), obteve %+v", res1.HuffedPiece)
	}
	if res1.Snapshot.Turn != ColorBlack {
		t.Fatalf("vez deveria passar às pretas após sopro, obteve %s", res1.Snapshot.Turn)
	}
	if e1.board[5][6] != nil || e1.board[4][7] != nil {
		t.Fatalf("peça soprada deveria ter sido removida e lance anulado")
	}

	// Caso 2: move.From NÃO tinha captura legal -> sopra a primeira peça aliada em ordem linha/coluna com captura legal.
	e2 := setupCustomBoard(t, cfg, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 4}}, // 1ª em ordem linha/coluna com captura legal
		{ID: 2, Color: ColorWhite, Pos: Position{6, 1}}, // 2ª em ordem linha/coluna com captura legal
		{ID: 3, Color: ColorWhite, Pos: Position{7, 6}}, // sem captura
		{ID: 4, Color: ColorBlack, Pos: Position{4, 3}},
		{ID: 5, Color: ColorBlack, Pos: Position{5, 2}},
	})
	// Lance totalmente inválido mesmo com AllowHuffing continua retornando ErrInvalidMove!
	if _, err := e2.ApplyMove(ColorWhite, Move{From: Position{7, 6}, To: Position{7, 7}}); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("lance inválido deveria retornar ErrInvalidMove mesmo com sopro ativo, obteve %v", err)
	}
	res2, err := e2.ApplyMove(ColorWhite, Move{From: Position{7, 6}, To: Position{6, 7}})
	if err != nil {
		t.Fatalf("sopro falhou: %v", err)
	}
	if res2.HuffedPiece == nil || *res2.HuffedPiece != (Position{5, 4}) {
		t.Fatalf("esperava sopro na primeira peça com captura obrigatória (5,4), obteve %+v", res2.HuffedPiece)
	}

	// Caso 3: tentativa de captura abaixo da maioria (1 peça vs 2 peças) -> sopra a peça que tinha a captura majoritária!
	e3 := setupCustomBoard(t, cfg, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 0}}, // só captura 1
		{ID: 2, Color: ColorWhite, Pos: Position{5, 4}}, // captura 2 (legal)
		{ID: 3, Color: ColorBlack, Pos: Position{4, 1}},
		{ID: 4, Color: ColorBlack, Pos: Position{4, 5}},
		{ID: 5, Color: ColorBlack, Pos: Position{2, 5}},
	})
	res3, err := e3.ApplyMove(ColorWhite, Move{From: Position{5, 0}, To: Position{3, 2}})
	if err != nil {
		t.Fatalf("sopro em captura abaixo da maioria falhou: %v", err)
	}
	if res3.HuffedPiece == nil || *res3.HuffedPiece != (Position{5, 4}) {
		t.Fatalf("esperava sopro em (5,4), obteve %+v", res3.HuffedPiece)
	}
	// A peça em (5,0) permanece na origem (lance anulado) e a peça inimiga em (4,1) não foi capturada.
	if e3.board[5][0] == nil || e3.board[4][1] == nil || e3.board[5][4] != nil {
		t.Fatalf("estado do tabuleiro incorreto após sopro por maioria")
	}

	// Caso 4: soprar a última peça restante do jogador encerra a partida por WinReasonNoPieces.
	e4 := setupCustomBoard(t, cfg, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 2}},
		{ID: 2, Color: ColorBlack, Pos: Position{4, 1}},
	})
	res4, err := e4.ApplyMove(ColorWhite, Move{From: Position{5, 2}, To: Position{4, 3}})
	if err != nil {
		t.Fatalf("sopro da última peça falhou: %v", err)
	}
	if !res4.GameOver || res4.Winner != ColorBlack || res4.WinReason != WinReasonNoPieces {
		t.Fatalf("esperava fim de jogo por WinReasonNoPieces para pretas, obteve %+v", res4)
	}
}

func TestWinAndDrawConditions(t *testing.T) {
	// 1) WinReasonNoPieces + ErrGameOver subsequente.
	e1 := setupCustomBoard(t, Config{}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{4, 3}},
		{ID: 2, Color: ColorBlack, Pos: Position{3, 4}},
	})
	res1, err := e1.ApplyMove(ColorWhite, Move{From: Position{4, 3}, To: Position{2, 5}})
	if err != nil {
		t.Fatalf("captura final falhou: %v", err)
	}
	if !res1.GameOver || res1.Winner != ColorWhite || res1.WinReason != WinReasonNoPieces {
		t.Fatalf("esperava vitória branca por WinReasonNoPieces, obteve %+v", res1)
	}
	if _, err := e1.ApplyMove(ColorBlack, Move{From: Position{2, 5}, To: Position{3, 4}}); !errors.Is(err, ErrGameOver) {
		t.Fatalf("esperava ErrGameOver após término da partida, obteve %v", err)
	}

	// 2) WinReasonNoMoves: única pedra preta em (0,7); branca já ocupa (2,5) e outra branca avança de (2,7) para (1,6),
	// bloqueando tanto o avanço para (1,6) quanto o salto sobre (1,6) para (2,5)!
	e2 := setupCustomBoard(t, Config{}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{2, 5}},
		{ID: 2, Color: ColorWhite, Pos: Position{2, 7}},
		{ID: 3, Color: ColorBlack, Pos: Position{0, 7}},
	})
	res2, err := e2.ApplyMove(ColorWhite, Move{From: Position{2, 7}, To: Position{1, 6}})
	if err != nil {
		t.Fatalf("lance de bloqueio falhou: %v", err)
	}
	if !res2.GameOver || res2.Winner != ColorWhite || res2.WinReason != WinReasonNoMoves {
		t.Fatalf("esperava vitória branca por WinReasonNoMoves, obteve %+v", res2)
	}
	over, winner, reason := e2.GameOver()
	if !over || winner != ColorWhite || reason != WinReasonNoMoves {
		t.Fatalf("GameOver() inconsistente: over=%v winner=%s reason=%s", over, winner, reason)
	}

	// 3) WinReasonDrawMoves após 80 meias-jogadas sem captura ou movimento de pedra.
	// Diagonais disjuntas: branca oscila entre (7,6)<->(6,7) e preta oscila entre (0,1)<->(1,0).
	e3 := setupCustomBoard(t, Config{}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: true, Pos: Position{7, 6}},
		{ID: 2, Color: ColorBlack, King: true, Pos: Position{0, 1}},
	})
	whitePos := [2]Position{{7, 6}, {6, 7}}
	blackPos := [2]Position{{0, 1}, {1, 0}}
	wIdx, bIdx := 0, 0
	for ply := 1; ply <= MaxNoProgressPlies; ply++ {
		var r MoveResult
		if ply%2 == 1 {
			next := 1 - wIdx
			r, err = e3.ApplyMove(ColorWhite, Move{From: whitePos[wIdx], To: whitePos[next]})
			wIdx = next
		} else {
			next := 1 - bIdx
			r, err = e3.ApplyMove(ColorBlack, Move{From: blackPos[bIdx], To: blackPos[next]})
			bIdx = next
		}
		if err != nil {
			t.Fatalf("ply %d falhou: %v", ply, err)
		}
		if ply < MaxNoProgressPlies && r.GameOver {
			t.Fatalf("empatou cedo demais no ply %d", ply)
		}
		if ply == MaxNoProgressPlies {
			if !r.GameOver || r.Winner != ColorNone || r.WinReason != WinReasonDrawMoves {
				t.Fatalf("esperava empate por WinReasonDrawMoves no ply %d, obteve %+v", ply, r)
			}
		}
	}
}

func TestCaptureRulesOfficialHuffingAndFree(t *testing.T) {
	// Cenário com:
	// - Peça branca A em (5,2) capaz de capturar 2 pretas: (4,3)->(3,4) e (2,5)->(1,6)
	// - Peça branca B em (6,5) capaz de capturar 1 preta: (5,6)->(4,7)
	// - Peça branca C em (6,1) com movimento simples para (5,0)
	setupScenario := func(rule CaptureRule) *engine {
		return setupCustomBoard(t, Config{CaptureRule: rule}, ColorWhite, []Piece{
			{ID: 1, Color: ColorWhite, Pos: Position{5, 2}},
			{ID: 2, Color: ColorWhite, Pos: Position{6, 5}},
			{ID: 3, Color: ColorWhite, Pos: Position{6, 1}},
			{ID: 4, Color: ColorBlack, Pos: Position{4, 3}},
			{ID: 5, Color: ColorBlack, Pos: Position{2, 5}},
			{ID: 6, Color: ColorBlack, Pos: Position{5, 6}},
			{ID: 7, Color: ColorBlack, Pos: Position{0, 1}},
		})
	}

	// Normalização e validação de CaptureRule
	if cfg, err := NormalizeConfig(Config{}); err != nil || cfg.CaptureRule != CaptureRuleOfficial || cfg.AllowHuffing {
		t.Fatalf("NormalizeConfig padrão inesperado: cfg=%+v err=%v", cfg, err)
	}
	if cfg, err := NormalizeConfig(Config{AllowHuffing: true}); err != nil || cfg.CaptureRule != CaptureRuleHuffing || !cfg.AllowHuffing {
		t.Fatalf("NormalizeConfig legacy AllowHuffing inesperado: cfg=%+v err=%v", cfg, err)
	}
	if cfg, err := NormalizeConfig(Config{CaptureRule: CaptureRuleFree}); err != nil || cfg.CaptureRule != CaptureRuleFree || cfg.AllowHuffing {
		t.Fatalf("NormalizeConfig free inesperado: cfg=%+v err=%v", cfg, err)
	}
	if _, err := NormalizeConfig(Config{CaptureRule: "unknown"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("esperava ErrInvalidConfig para capture_rule inválido, obteve %v", err)
	}

	// 1) Official: apenas captura da maioria (2 peças) em LegalMoves; recusa simples e sub-maioria.
	eOff := setupScenario(CaptureRuleOfficial)
	offMoves := eOff.LegalMoves(ColorWhite)
	if len(offMoves) != 1 || len(offMoves[0].Captured) != 2 || offMoves[0].From != (Position{5, 2}) {
		t.Fatalf("official: esperava apenas a captura de 2 peças, obteve %+v", offMoves)
	}
	if _, err := eOff.ApplyMove(ColorWhite, Move{From: Position{6, 1}, To: Position{5, 0}}); !errors.Is(err, ErrMandatoryCapture) {
		t.Fatalf("official: esperava ErrMandatoryCapture para lance simples, obteve %v", err)
	}
	if _, err := eOff.ApplyMove(ColorWhite, Move{From: Position{6, 5}, To: Position{4, 7}}); !errors.Is(err, ErrMajorityCapture) {
		t.Fatalf("official: esperava ErrMajorityCapture para captura menor, obteve %v", err)
	}

	// 2) Huffing: LegalMoves inclui capturas e lances simples; ignorar captura aplica sopro.
	eHuff := setupScenario(CaptureRuleHuffing)
	huffMoves := eHuff.LegalMoves(ColorWhite)
	hasSimple := false
	hasCap := false
	for _, m := range huffMoves {
		if len(m.Captured) == 0 {
			hasSimple = true
		} else {
			hasCap = true
		}
	}
	if !hasSimple || !hasCap {
		t.Fatalf("huffing: esperava capturas e lances simples em LegalMoves, obteve %+v", huffMoves)
	}
	huffRes, err := eHuff.ApplyMove(ColorWhite, Move{From: Position{6, 1}, To: Position{5, 0}})
	if err != nil {
		t.Fatalf("huffing: lance simples que dispara sopro não deveria retornar erro: %v", err)
	}
	if huffRes.HuffedPiece == nil || *huffRes.HuffedPiece != (Position{5, 2}) {
		t.Fatalf("huffing: esperava sopro na peça (5,2), obteve %+v", huffRes.HuffedPiece)
	}
	if huffRes.Snapshot.Turn != ColorBlack || huffRes.Snapshot.CaptureRule != CaptureRuleHuffing {
		t.Fatalf("huffing: snapshot inesperado após sopro: turn=%s rule=%s", huffRes.Snapshot.Turn, huffRes.Snapshot.CaptureRule)
	}

	// 3) Free: LegalMoves libera simples e todas as capturas; ApplyMove aceita simples ou sub-maioria sem sopro.
	eFree1 := setupScenario(CaptureRuleFree)
	freeMoves := eFree1.LegalMoves(ColorWhite)
	var freeSimple, freeCap1, freeCap2 bool
	for _, m := range freeMoves {
		switch len(m.Captured) {
		case 0:
			freeSimple = true
		case 1:
			freeCap1 = true
		case 2:
			freeCap2 = true
		}
	}
	if !freeSimple || !freeCap1 || !freeCap2 {
		t.Fatalf("free: esperava simples, captura de 1 e captura de 2 em LegalMoves, obteve %+v", freeMoves)
	}
	resSimple, err := eFree1.ApplyMove(ColorWhite, Move{From: Position{6, 1}, To: Position{5, 0}})
	if err != nil {
		t.Fatalf("free: esperava aceitar lance simples mesmo havendo captura, obteve %v", err)
	}
	if resSimple.HuffedPiece != nil || resSimple.Snapshot.Turn != ColorBlack || resSimple.Snapshot.CaptureRule != CaptureRuleFree {
		t.Fatalf("free: resultado inesperado para lance simples: %+v", resSimple)
	}

	eFree2 := setupScenario(CaptureRuleFree)
	resSubCap, err := eFree2.ApplyMove(ColorWhite, Move{From: Position{6, 5}, To: Position{4, 7}})
	if err != nil {
		t.Fatalf("free: esperava aceitar captura menor (1 peça) sem lei da maioria, obteve %v", err)
	}
	if resSubCap.HuffedPiece != nil || len(resSubCap.Captured) != 1 {
		t.Fatalf("free: resultado inesperado para captura de 1 peça: %+v", resSubCap)
	}
}
