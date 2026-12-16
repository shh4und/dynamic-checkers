package checkers

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

func TestPRNGDeterminismAndConcurrency(t *testing.T) {
	runSequence := func(seed int64) [][]BuffID {
		e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: seed}, ColorWhite, []Piece{
			{ID: 1, Color: ColorWhite, Pos: Position{6, 1}},
			{ID: 2, Color: ColorBlack, Pos: Position{0, 1}},
			{ID: 3, Color: ColorBlack, Pos: Position{0, 3}},
		})
		var offers [][]BuffID
		for i := 0; i < 5; i++ {
			offer := e.createDraft(ColorWhite)
			if len(offer.Options) != DraftOptionCount {
				t.Fatalf("esperava %d opções no draft, obteve %d", DraftOptionCount, len(offer.Options))
			}
			// Garante opções distintas.
			if offer.Options[0] == offer.Options[1] || offer.Options[0] == offer.Options[2] || offer.Options[1] == offer.Options[2] {
				t.Fatalf("opções duplicadas no draft: %+v", offer.Options)
			}
			offers = append(offers, offer.Options)
		}
		return offers
	}

	seqA := runSequence(123456789)
	seqB := runSequence(123456789)
	for i := range seqA {
		if !slices.Equal(seqA[i], seqB[i]) {
			t.Fatalf("mesma seed produziu drafts diferentes na rodada %d: %v vs %v", i, seqA[i], seqB[i])
		}
	}

	seqDifferent := runSequence(987654321)
	sameAll := true
	for i := range seqA {
		if !slices.Equal(seqA[i], seqDifferent[i]) {
			sameAll = false
			break
		}
	}
	if sameAll {
		t.Fatalf("seeds distintas produziram exatamente os mesmos 5 drafts consecutivos")
	}

	// Executa várias instâncias concorrentes para validar ausência de estado global com -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			eng, err := New(Config{Mode: ModeDynamic, Seed: 1000 + id})
			if err != nil {
				t.Errorf("New erro: %v", err)
				return
			}
			for step := 0; step < 10; step++ {
				snap := eng.Snapshot()
				if snap.GameOver {
					break
				}
				if snap.PendingDraft != nil {
					if _, err := eng.AutoSelectBuff(snap.PendingDraft.Player); err != nil {
						t.Errorf("AutoSelectBuff erro: %v", err)
						return
					}
					continue
				}
				moves := eng.LegalMoves(snap.Turn)
				if len(moves) == 0 {
					break
				}
				if _, err := eng.ApplyMove(snap.Turn, moves[0]); err != nil {
					t.Errorf("ApplyMove erro: %v", err)
					return
				}
			}
		}(int64(g))
	}
	wg.Wait()
}

func TestMomentumDraftTriggerAndErrors(t *testing.T) {
	// Pedra branca em (4,1) faz captura dupla sobre (3,2) e (1,4), pousando em (0,5) e coroando!
	// Ganha +2 (capturas) +1 (coroação) = 3 cargas -> zera ímpeto e abre PendingDraft.
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 77}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{4, 1}},
		{ID: 2, Color: ColorBlack, Pos: Position{3, 2}},
		{ID: 3, Color: ColorBlack, Pos: Position{1, 4}},
		{ID: 4, Color: ColorBlack, Pos: Position{0, 1}}, // mantém peça preta com lance legal
	})

	if _, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffOvercharge}); !errors.Is(err, ErrNoPendingDraft) {
		t.Fatalf("esperava ErrNoPendingDraft, obteve %v", err)
	}
	if _, err := e.AutoSelectBuff(ColorWhite); !errors.Is(err, ErrNoPendingDraft) {
		t.Fatalf("esperava ErrNoPendingDraft em AutoSelectBuff, obteve %v", err)
	}

	res, err := e.ApplyMove(ColorWhite, Move{From: Position{4, 1}, To: Position{0, 5}})
	if err != nil {
		t.Fatalf("ApplyMove falhou: %v", err)
	}
	if !res.Promoted || res.DraftTriggered == nil || res.Snapshot.PendingDraft == nil {
		t.Fatalf("esperava coroação e DraftTriggered, obteve %+v", res)
	}
	if res.Snapshot.Momentum[ColorWhite] != 0 {
		t.Fatalf("ímpeto deveria zerar ao acionar draft, obteve %d", res.Snapshot.Momentum[ColorWhite])
	}
	if res.DraftTriggered.Player != ColorWhite || res.DraftTriggered.DraftID != "draft-1" {
		t.Fatalf("DraftOffer inesperado: %+v", res.DraftTriggered)
	}

	// Enquanto draft está pendente, ApplyMove retorna ErrDraftPending e LegalMoves retorna nil.
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{0, 1}, To: Position{1, 0}}); !errors.Is(err, ErrDraftPending) {
		t.Fatalf("esperava ErrDraftPending, obteve %v", err)
	}
	if lm := e.LegalMoves(ColorWhite); lm != nil {
		t.Fatalf("esperava LegalMoves == nil durante draft pendente, obteve %+v", lm)
	}

	// Validações de SelectBuff: jogador errado, DraftID inválido, buff fora das opções.
	if _, err := e.SelectBuff(ColorBlack, BuffSelection{BuffID: res.DraftTriggered.Options[0]}); !errors.Is(err, ErrNotYourTurn) {
		t.Fatalf("esperava ErrNotYourTurn no draft, obteve %v", err)
	}
	if _, err := e.SelectBuff(ColorWhite, BuffSelection{DraftID: "draft-999", BuffID: res.DraftTriggered.Options[0]}); !errors.Is(err, ErrInvalidDraftID) {
		t.Fatalf("esperava ErrInvalidDraftID, obteve %v", err)
	}

	var unavailable BuffID
	for _, b := range AllBuffs {
		if !slices.Contains(res.DraftTriggered.Options, b) {
			unavailable = b
			break
		}
	}
	if _, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: unavailable}); !errors.Is(err, ErrInvalidBuff) {
		t.Fatalf("esperava ErrInvalidBuff para buff não ofertado, obteve %v", err)
	}

	// AutoSelectBuff escolhe Options[0] com AutoSelected == true.
	firstOpt := res.DraftTriggered.Options[0]
	dRes, err := e.AutoSelectBuff(ColorWhite)
	if err != nil {
		t.Fatalf("AutoSelectBuff falhou: %v", err)
	}
	if !dRes.AutoSelected || dRes.Selected != firstOpt || dRes.Snapshot.PendingDraft != nil {
		t.Fatalf("resultado inesperado de AutoSelectBuff: %+v", dRes)
	}

	// Verifica também que atingir 3 cargas num lance que vence a partida NÃO abre draft.
	eWin := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 77}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{4, 1}},
		{ID: 2, Color: ColorBlack, Pos: Position{3, 2}},
		{ID: 3, Color: ColorBlack, Pos: Position{1, 4}},
	})
	winRes, err := eWin.ApplyMove(ColorWhite, Move{From: Position{4, 1}, To: Position{0, 5}})
	if err != nil {
		t.Fatalf("captura vencedora falhou: %v", err)
	}
	if !winRes.GameOver || winRes.DraftTriggered != nil || winRes.Snapshot.PendingDraft != nil {
		t.Fatalf("não deveria abrir draft após partida encerrada: %+v", winRes)
	}
}

func TestBuffPhantomStepAndSealedCellInteraction(t *testing.T) {
	// Brancas ganham draft e escolhem BuffPhantomStep.
	// Casa (3,4) está selada; peça branca em (5,2) tem aliada em (4,3) e casa selada (3,4) logo atrás!
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 1}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 2}},
		{ID: 2, Color: ColorWhite, Pos: Position{4, 3}},
		{ID: 3, Color: ColorBlack, Pos: Position{0, 1}},
	})
	e.sealedCells = []SealedCell{{Pos: Position{3, 4}, Owner: ColorBlack, RemainingPlies: 4}}
	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffPhantomStep, BuffTacticalRetreat, BuffOvercharge},
	}

	if targets := e.ValidBuffTargets(ColorWhite, BuffPhantomStep); targets != nil {
		t.Fatalf("BuffPhantomStep não deve ter alvos, obteve %+v", targets)
	}
	badPos := Position{5, 2}
	if _, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffPhantomStep, Target: &badPos}); !errors.Is(err, ErrInvalidBuffTarget) {
		t.Fatalf("esperava ErrInvalidBuffTarget ao enviar Target para buff sem alvo, obteve %v", err)
	}

	dRes, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffPhantomStep})
	if err != nil {
		t.Fatalf("SelectBuff(BuffPhantomStep) falhou: %v", err)
	}
	if dRes.ExtraTurn || dRes.Snapshot.Turn != ColorBlack {
		t.Fatalf("BuffPhantomStep deveria passar a vez às pretas: %+v", dRes)
	}
	if len(dRes.Snapshot.ActiveBuffs[ColorWhite]) != 1 || dRes.Snapshot.ActiveBuffs[ColorWhite][0].RemainingTurns != 1 {
		t.Fatalf("BuffPhantomStep deveria ficar ativo com RemainingTurns=1: %+v", dRes.Snapshot.ActiveBuffs)
	}

	// Pretas jogam; BuffPhantomStep das brancas NÃO deve expirar no turno das pretas.
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{0, 1}, To: Position{1, 0}}); err != nil {
		t.Fatalf("lance preto falhou: %v", err)
	}
	if !e.hasActiveBuff(ColorWhite, BuffPhantomStep) {
		t.Fatalf("BuffPhantomStep expirou indevidamente na jogada do oponente")
	}

	// Agora é a vez das brancas: (5,2) salta sobre a aliada (4,3) e pousa na casa selada (3,4) sem capturar!
	wRes, err := e.ApplyMove(ColorWhite, Move{From: Position{5, 2}, To: Position{3, 4}})
	if err != nil {
		t.Fatalf("salto com Passo Fantasma sobre aliada pousando em casa selada falhou: %v", err)
	}
	if len(wRes.Captured) != 0 || e.board[4][3] == nil || e.board[3][4] == nil {
		t.Fatalf("peça aliada não deve ser capturada no Passo Fantasma")
	}
	if len(wRes.Snapshot.ActiveBuffs[ColorWhite]) != 0 {
		t.Fatalf("BuffPhantomStep deveria expirar após a jogada das brancas: %+v", wRes.Snapshot.ActiveBuffs)
	}
}

func TestBuffAnchorShield(t *testing.T) {
	// Brancas possuem peças em (1,0) já com escudo, (3,4) e (7,0) sem escudo.
	// Alvo padrão (Target == nil) deve escolher (3,4): mais avançada sem escudo.
	// Preta em (1,2) apoia a preta em (2,3) para que (3,4) não possa saltar (2,3), enquanto (2,3) pode saltar (3,4)->(4,5).
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 2}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{1, 0}, ShieldTurns: 1},
		{ID: 2, Color: ColorWhite, Pos: Position{3, 4}},
		{ID: 3, Color: ColorWhite, Pos: Position{7, 0}},
		{ID: 4, Color: ColorBlack, Pos: Position{2, 3}},
		{ID: 5, Color: ColorBlack, Pos: Position{1, 2}},
		{ID: 6, Color: ColorBlack, Pos: Position{0, 7}},
	})
	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffAnchorShield},
	}

	dRes, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffAnchorShield})
	if err != nil {
		t.Fatalf("SelectBuff(BuffAnchorShield) falhou: %v", err)
	}
	if dRes.Target == nil || *dRes.Target != (Position{3, 4}) {
		t.Fatalf("esperava alvo padrão (3,4), obteve %+v", dRes.Target)
	}
	if e.board[3][4].ShieldTurns != 2 {
		t.Fatalf("esperava ShieldTurns=2 após aplicar escudo, obteve %d", e.board[3][4].ShieldTurns)
	}

	// Vez das pretas: preta em (2,3) estaria adjacente a (3,4) com (4,5) vazia, mas (3,4) tem ShieldTurns=2!
	// Logo preta NÃO pode capturar (3,4) e pode fazer movimento simples!
	for _, mv := range e.LegalMoves(ColorBlack) {
		if len(mv.Captured) > 0 {
			t.Fatalf("peça com ShieldTurns > 0 não deveria poder ser capturada: %+v", mv)
		}
	}

	// Meia-jogada 1 (pretas): ShieldTurns de (3,4) cai de 2 para 1.
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{0, 7}, To: Position{1, 6}}); err != nil {
		t.Fatalf("lance preto 1 falhou: %v", err)
	}
	if e.board[3][4].ShieldTurns != 1 {
		t.Fatalf("esperava ShieldTurns=1 após 1ª meia-jogada, obteve %d", e.board[3][4].ShieldTurns)
	}

	// Meia-jogada 2 (brancas): ShieldTurns de (3,4) cai de 1 para 0.
	if _, err := e.ApplyMove(ColorWhite, Move{From: Position{7, 0}, To: Position{6, 1}}); err != nil {
		t.Fatalf("lance branco 2 falhou: %v", err)
	}
	if e.board[3][4].ShieldTurns != 0 {
		t.Fatalf("esperava ShieldTurns=0 após 2ª meia-jogada, obteve %d", e.board[3][4].ShieldTurns)
	}

	// Agora (3,4) está vulnerável e preta em (2,3) é obrigada a capturá-la para (4,5)!
	capRes, err := e.ApplyMove(ColorBlack, Move{From: Position{2, 3}, To: Position{4, 5}})
	if err != nil {
		t.Fatalf("captura após expiração do escudo falhou: %v", err)
	}
	if len(capRes.Captured) != 1 || capRes.Captured[0] != (Position{3, 4}) {
		t.Fatalf("esperava captura de (3,4), obteve %+v", capRes.Captured)
	}
}

func TestBuffTacticalRetreat(t *testing.T) {
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 3}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{4, 3}},
		{ID: 2, Color: ColorBlack, Pos: Position{0, 1}},
	})
	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffTacticalRetreat},
	}

	if _, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffTacticalRetreat}); err != nil {
		t.Fatalf("SelectBuff(BuffTacticalRetreat) falhou: %v", err)
	}
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{0, 1}, To: Position{1, 0}}); err != nil {
		t.Fatalf("lance preto falhou: %v", err)
	}

	// Pedra branca em (4,3) recua 1 casa diagonal para (5,4).
	if _, err := e.ApplyMove(ColorWhite, Move{From: Position{4, 3}, To: Position{5, 4}}); err != nil {
		t.Fatalf("recuo com BuffTacticalRetreat falhou: %v", err)
	}

	// Após expirar, novo recuo na jogada seguinte deve falhar com ErrInvalidMove.
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{1, 0}, To: Position{2, 1}}); err != nil {
		t.Fatalf("lance preto 2 falhou: %v", err)
	}
	if _, err := e.ApplyMove(ColorWhite, Move{From: Position{5, 4}, To: Position{6, 5}}); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("recuo após expirar BuffTacticalRetreat deveria retornar ErrInvalidMove, obteve %v", err)
	}
}

func TestBuffSealedCellBlockingAndExpiration(t *testing.T) {
	// Dama preta em (1,6) quer deslizar pela diagonal até (5,2), passando por (3,4).
	// Alvo padrão de BuffSealedCell (centro mais próximo de (3.5,3.5)) com (3,4) e (4,3) vazias deve ser (3,4)!
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 4}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: true, Pos: Position{7, 0}},
		{ID: 2, Color: ColorBlack, King: true, Pos: Position{1, 6}},
	})
	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffSealedCell},
	}

	dRes, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffSealedCell})
	if err != nil {
		t.Fatalf("SelectBuff(BuffSealedCell) falhou: %v", err)
	}
	if dRes.Target == nil || *dRes.Target != (Position{3, 4}) {
		t.Fatalf("esperava alvo central padrão (3,4), obteve %+v", dRes.Target)
	}
	if len(dRes.Snapshot.SealedCells) != 1 || dRes.Snapshot.SealedCells[0].RemainingPlies != 4 {
		t.Fatalf("SealedCells inesperado: %+v", dRes.Snapshot.SealedCells)
	}

	// Casa já selada não aparece em ValidBuffTargets.
	if slices.Contains(e.ValidBuffTargets(ColorWhite, BuffSealedCell), Position{3, 4}) {
		t.Fatalf("casa já selada (3,4) não pode ser alvo válido de novo selo")
	}

	// Dama preta em (1,6) não pode pousar em (3,4) nem atravessá-la para (4,3).
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{1, 6}, To: Position{3, 4}}); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("esperava ErrInvalidMove ao pousar em casa selada, obteve %v", err)
	}
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{1, 6}, To: Position{4, 3}}); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("esperava ErrInvalidMove ao atravessar casa selada, obteve %v", err)
	}

	// Executa 4 meias-jogadas e confirma que o selo desaparece ao final da 4ª.
	seq := []struct {
		color Color
		mv    Move
		rem   int
	}{
		{ColorBlack, Move{From: Position{1, 6}, To: Position{2, 5}}, 3},
		{ColorWhite, Move{From: Position{7, 0}, To: Position{6, 1}}, 2},
		{ColorBlack, Move{From: Position{2, 5}, To: Position{1, 6}}, 1},
		{ColorWhite, Move{From: Position{6, 1}, To: Position{7, 0}}, 0},
	}
	for i, step := range seq {
		r, err := e.ApplyMove(step.color, step.mv)
		if err != nil {
			t.Fatalf("passo %d falhou: %v", i, err)
		}
		if step.rem == 0 {
			if len(r.Snapshot.SealedCells) != 0 {
				t.Fatalf("selo deveria sumir após 4 meias-jogadas, obteve %+v", r.Snapshot.SealedCells)
			}
		} else if len(r.Snapshot.SealedCells) != 1 || r.Snapshot.SealedCells[0].RemainingPlies != step.rem {
			t.Fatalf("passo %d esperava RemainingPlies=%d, obteve %+v", i, step.rem, r.Snapshot.SealedCells)
		}
	}

	// Agora dama preta em (1,6) pode atravessar (3,4) até (4,3)!
	if _, err := e.ApplyMove(ColorBlack, Move{From: Position{1, 6}, To: Position{4, 3}}); err != nil {
		t.Fatalf("travessia após expirar selo falhou: %v", err)
	}
}

func TestBuffShockwave(t *testing.T) {
	// Branca A em (5,4) tem 1 inimigo adjacente.
	// Branca B em (4,3) tem 3 inimigos adjacentes:
	// - (3,2) -> destino (2,1) vazio -> DEVE ser empurrado para (2,1)
	// - (3,4) -> destino (2,5) selado -> NÃO deve mover
	// - (5,2) -> destino (6,1) ocupado -> NÃO deve mover
	// (e se houvesse peça na borda como (3,0), fora do tabuleiro também não move).
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 5}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 4}},
		{ID: 2, Color: ColorWhite, Pos: Position{4, 3}},
		{ID: 3, Color: ColorBlack, Pos: Position{3, 2}},
		{ID: 4, Color: ColorBlack, Pos: Position{3, 4}},
		{ID: 5, Color: ColorBlack, Pos: Position{5, 2}},
		{ID: 6, Color: ColorWhite, Pos: Position{6, 1}}, // bloqueia empurrão de (5,2)
	})
	e.sealedCells = []SealedCell{{Pos: Position{2, 5}, Owner: ColorBlack, RemainingPlies: 2}}
	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffShockwave},
	}

	dRes, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffShockwave})
	if err != nil {
		t.Fatalf("SelectBuff(BuffShockwave) falhou: %v", err)
	}
	if dRes.Target == nil || *dRes.Target != (Position{4, 3}) {
		t.Fatalf("esperava alvo padrão (4,3) com mais inimigos adjacentes, obteve %+v", dRes.Target)
	}
	if e.board[3][2] != nil || e.board[2][1] == nil || e.board[2][1].Color != ColorBlack {
		t.Fatalf("inimigo em (3,2) deveria ter sido empurrado para (2,1)")
	}
	if e.board[3][4] == nil {
		t.Fatalf("inimigo em (3,4) não deveria entrar na casa selada (2,5)")
	}
	if e.board[5][2] == nil {
		t.Fatalf("inimigo em (5,2) não deveria entrar na casa ocupada (6,1)")
	}
}

func TestBuffFlashPromotionAndEligibility(t *testing.T) {
	// Brancas têm damas e duas pedras comuns em (3,2) e (3,6): alvo padrão deve promover (3,2) (mais avançada, menor col).
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 6}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: true, Pos: Position{1, 2}},
		{ID: 2, Color: ColorWhite, King: false, Pos: Position{3, 2}},
		{ID: 3, Color: ColorWhite, King: false, Pos: Position{3, 6}},
		{ID: 4, Color: ColorBlack, Pos: Position{0, 1}},
	})

	valid := e.ValidBuffTargets(ColorWhite, BuffFlashPromotion)
	expectedTargets := []Position{{3, 2}, {3, 6}}
	if !slices.Equal(valid, expectedTargets) {
		t.Fatalf("alvos válidos de BuffFlashPromotion incorretos: %v vs %v", valid, expectedTargets)
	}

	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffFlashPromotion},
	}
	// Tentar promover peça que já é dama -> ErrInvalidBuffTarget.
	kingPos := Position{1, 2}
	if _, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffFlashPromotion, Target: &kingPos}); !errors.Is(err, ErrInvalidBuffTarget) {
		t.Fatalf("esperava ErrInvalidBuffTarget ao promover dama, obteve %v", err)
	}

	dRes, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffFlashPromotion})
	if err != nil {
		t.Fatalf("SelectBuff(BuffFlashPromotion) falhou: %v", err)
	}
	if dRes.Target == nil || *dRes.Target != (Position{3, 2}) || !e.board[3][2].King {
		t.Fatalf("pedra em (3,2) deveria ter sido promovida: %+v", dRes)
	}
	if dRes.Snapshot.Momentum[ColorWhite] != 0 {
		t.Fatalf("Promoção Relâmpago não deve conceder carga extra de ímpeto")
	}

	// Se o jogador possuir apenas Damas, BuffFlashPromotion NUNCA pode ser oferecido no draft.
	eAllKings := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 99}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, King: true, Pos: Position{4, 3}},
		{ID: 2, Color: ColorBlack, Pos: Position{0, 1}},
	})
	for i := 0; i < 30; i++ {
		offer := eAllKings.createDraft(ColorWhite)
		if slices.Contains(offer.Options, BuffFlashPromotion) {
			t.Fatalf("BuffFlashPromotion oferecido quando jogador não possui pedras comuns: %+v", offer)
		}
	}
}

func TestBuffOverchargeAndPostDraftNoMoves(t *testing.T) {
	// 1) BuffOvercharge mantém a vez com o jogador do draft (ExtraTurn = true).
	e := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 7}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 2}},
		{ID: 2, Color: ColorBlack, Pos: Position{0, 1}},
	})
	e.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffOvercharge},
	}

	dRes, err := e.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffOvercharge})
	if err != nil {
		t.Fatalf("SelectBuff(BuffOvercharge) falhou: %v", err)
	}
	if !dRes.ExtraTurn || dRes.Snapshot.Turn != ColorWhite {
		t.Fatalf("BuffOvercharge deveria manter turno branco com ExtraTurn=true: %+v", dRes)
	}
	if _, err := e.ApplyMove(ColorWhite, Move{From: Position{5, 2}, To: Position{4, 3}}); err != nil {
		t.Fatalf("jogada extra após BuffOvercharge falhou: %v", err)
	}

	// 2) Outros buffs passam a vez ao oponente e verificam WinReasonNoMoves!
	// Preta tem apenas uma pedra em (0,7), cuja única jogada seria (1,6). Branca sela (1,6) no draft!
	eTrap := setupCustomBoard(t, Config{Mode: ModeDynamic, Seed: 8}, ColorWhite, []Piece{
		{ID: 1, Color: ColorWhite, Pos: Position{5, 2}},
		{ID: 2, Color: ColorBlack, Pos: Position{0, 7}},
	})
	eTrap.pendingDraft = &DraftOffer{
		DraftID: "draft-1",
		Player:  ColorWhite,
		Options: []BuffID{BuffSealedCell},
	}
	sealPos := Position{1, 6}
	trapRes, err := eTrap.SelectBuff(ColorWhite, BuffSelection{BuffID: BuffSealedCell, Target: &sealPos})
	if err != nil {
		t.Fatalf("SelectBuff(BuffSealedCell) de bloqueio falhou: %v", err)
	}
	if !trapRes.GameOver || trapRes.Winner != ColorWhite || trapRes.WinReason != WinReasonNoMoves {
		t.Fatalf("esperava vitória imediata por WinReasonNoMoves após selar único lance inimigo, obteve %+v", trapRes)
	}
}

func TestFullDeterministicMatchSimulation(t *testing.T) {
	playGame := func(cfg Config) Snapshot {
		eng, err := New(cfg)
		if err != nil {
			t.Fatalf("New(%+v) falhou: %v", cfg, err)
		}
		for step := 0; step < 500; step++ {
			snap := eng.Snapshot()
			if snap.GameOver {
				return snap
			}
			if snap.PendingDraft != nil {
				opt := snap.PendingDraft.Options[step%len(snap.PendingDraft.Options)]
				targets := eng.ValidBuffTargets(snap.PendingDraft.Player, opt)
				var selTarget *Position
				if len(targets) > 0 && step%2 == 0 {
					chosen := targets[step%len(targets)]
					selTarget = &chosen
				}
				if _, err := eng.SelectBuff(snap.PendingDraft.Player, BuffSelection{
					DraftID: snap.PendingDraft.DraftID,
					BuffID:  opt,
					Target:  selTarget,
				}); err != nil {
					t.Fatalf("SelectBuff passo %d falhou: %v", step, err)
				}
				continue
			}
			moves := eng.LegalMoves(snap.Turn)
			if len(moves) == 0 {
				t.Fatalf("partida não encerrada mas sem lances legais no passo %d", step)
			}
			chosen := moves[step%len(moves)]
			if _, err := eng.ApplyMove(snap.Turn, Move{From: chosen.From, To: chosen.To}); err != nil {
				t.Fatalf("ApplyMove passo %d falhou: %v", step, err)
			}
		}
		t.Fatalf("partida não terminou em 500 passos para cfg=%+v", cfg)
		return Snapshot{}
	}

	configs := []Config{
		{Mode: ModeClassic, Ruleset: RulesetBrazilian, Seed: 2026},
		{Mode: ModeClassic, Ruleset: RulesetInternational, AllowHuffing: true, Seed: 2027},
		{Mode: ModeDynamic, Ruleset: RulesetBrazilian, Seed: 4242},
		{Mode: ModeDynamic, Ruleset: RulesetInternational, AllowHuffing: true, Seed: 8484},
	}

	for _, cfg := range configs {
		endA := playGame(cfg)
		endB := playGame(cfg)
		if endA.MoveCount != endB.MoveCount || endA.Winner != endB.Winner || endA.WinReason != endB.WinReason || !slices.Equal(endA.Pieces, endB.Pieces) {
			t.Fatalf("replay não determinístico para cfg=%+v: %+v vs %+v", cfg, endA, endB)
		}
	}
}

