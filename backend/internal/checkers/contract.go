// Package checkers implementa o motor puro e determinístico de Damas 8x8
// para os modos classic e dynamic (medidor de ímpeto de 3 cargas e 7 buffs).
package checkers

import (
	"errors"
	"fmt"
)

const (
	// BoardSize define o tabuleiro 8x8. Casas jogáveis satisfazem (row+col)%2 == 1.
	// Brancas iniciam nas linhas 5, 6, 7 e avançam para a linha 0 (coroação em row == 0).
	// Pretas iniciam nas linhas 0, 1, 2 e avançam para a linha 7 (coroação em row == 7).
	BoardSize = 8

	// MomentumMax é o total de cargas necessárias no modo dynamic para acionar o draft de buffs.
	MomentumMax = 3

	// DraftOptionCount é a quantidade de buffs oferecidos por draft.
	DraftOptionCount = 3

	// MaxNoProgressPlies encerra em empate após 40 lances completos (80 meias-jogadas) sem captura ou movimento de pedra.
	MaxNoProgressPlies = 80
)

// Color identifica o lado de uma peça ou jogador.
type Color string

const (
	ColorNone  Color = ""
	ColorWhite Color = "white"
	ColorBlack Color = "black"
)

func (c Color) Valid() bool {
	return c == ColorWhite || c == ColorBlack
}

func (c Color) Opponent() Color {
	switch c {
	case ColorWhite:
		return ColorBlack
	case ColorBlack:
		return ColorWhite
	default:
		return ColorNone
	}
}

// Mode seleciona o modo de partida.
type Mode string

const (
	ModeClassic Mode = "classic"
	ModeDynamic Mode = "dynamic"
)

// Ruleset define a variante de regras das Damas 8x8.
//
//   - RulesetBrazilian ("brazilian"): Damas brasileiras 8x8 — captura obrigatória,
//     pedras capturam para frente e para trás, dama voadora (longo alcance),
//     lei da maioria (obrigatório capturar o maior número de peças), coroação apenas
//     quando a sequência termina na última fileira.
//   - RulesetInternational ("international"): Variante internacional adaptada a 8x8 —
//     captura obrigatória, pedras capturam para frente e para trás, dama voadora,
//     lei da maioria; em empate na maioria, quando configurado, prioriza captura com
//     mais damas ou mantém equivalência determinística.
//
// Quando Config.AllowHuffing == true ("sopro"): se o jogador tentar um lance sem captura
// (ou abaixo da maioria) havendo captura obrigatória disponível, o lance não é rejeitado:
// a peça infratora (ou a primeira peça apta a capturar em ordem linha/coluna) é removida
// do tabuleiro (HuffedPiece != nil), a jogada é anulada e a vez passa ao oponente.
// Quando Config.AllowHuffing == false (padrão), lances que violam captura obrigatória
// ou lei da maioria retornam ErrMandatoryCapture ou ErrMajorityCapture.
type Ruleset string

const (
	RulesetBrazilian     Ruleset = "brazilian"
	RulesetInternational Ruleset = "international"
)

// BuffID identifica cada um dos 7 buffs do modo dynamic.
type BuffID string

const (
	// BuffPhantomStep (Passo Fantasma): buff ativo para a próxima jogada do jogador.
	// Permite que uma peça avance saltando sobre 1 peça aliada adjacente (pousando na casa
	// vazia logo atrás na mesma diagonal, sem capturar) e ignore casas seladas durante essa jogada.
	BuffPhantomStep BuffID = "phantom_step"

	// BuffAnchorShield (Escudo de Âncora): protege imediatamente uma peça aliada (Target ou,
	// se omitido, a peça aliada mais avançada sem escudo) por 2 meias-jogadas (ShieldTurns=2),
	// impedindo que ela seja capturada pelo oponente enquanto o escudo estiver ativo.
	BuffAnchorShield BuffID = "anchor_shield"

	// BuffTacticalRetreat (Recuo Tático): buff ativo para a próxima jogada do jogador.
	// Permite que pedras comuns façam movimento simples (1 casa diagonal) para trás.
	BuffTacticalRetreat BuffID = "tactical_retreat"

	// BuffSealedCell (Casa Selada): sela imediatamente uma casa escura vazia (Target ou,
	// se omitido, a primeira casa escura vazia central determinística) por 4 meias-jogadas
	// (2 turnos completos). Nenhuma peça pode pousar ou atravessar a casa selada
	// (exceto com Passo Fantasma).
	BuffSealedCell BuffID = "sealed_cell"

	// BuffShockwave (Onda de Choque): efeito imediato em torno de uma peça aliada (Target ou,
	// se omitido, a peça aliada com mais inimigos adjacentes na diagonal). Empurra cada peça
	// inimiga diagonalmente adjacente (distância 1) em 1 casa na direção oposta à peça de origem,
	// desde que a casa de destino esteja dentro do tabuleiro, vazia e não selada.
	BuffShockwave BuffID = "shockwave"

	// BuffFlashPromotion (Promoção Relâmpago): efeito imediato que promove uma pedra aliada
	// (Target ou, se omitido, a pedra aliada mais avançada) instantaneamente para Dama.
	BuffFlashPromotion BuffID = "flash_promotion"

	// BuffOvercharge (Sobrecarga): concede imediatamente um turno consecutivo extra ao jogador
	// que escolheu o buff (a vez permanece com ele após o draft, podendo jogar novamente).
	BuffOvercharge BuffID = "overcharge"
)

// AllBuffs lista os 7 buffs em ordem canônica determinística.
var AllBuffs = []BuffID{
	BuffPhantomStep,
	BuffAnchorShield,
	BuffTacticalRetreat,
	BuffSealedCell,
	BuffShockwave,
	BuffFlashPromotion,
	BuffOvercharge,
}

// WinReason descreve o motivo de encerramento de uma partida.
type WinReason string

const (
	WinReasonNone       WinReason = ""
	WinReasonNoPieces   WinReason = "no_pieces"
	WinReasonNoMoves    WinReason = "no_moves"
	WinReasonDrawMoves  WinReason = "draw_moves"
	WinReasonResign     WinReason = "resign"
	WinReasonTimeout    WinReason = "timeout"
	WinReasonDisconnect WinReason = "disconnect"
)

// Erros sentinela do motor.
var (
	ErrInvalidConfig     = errors.New("configuração de partida inválida")
	ErrNotYourTurn       = errors.New("não é a sua vez")
	ErrGameOver          = errors.New("partida já encerrada")
	ErrDraftPending      = errors.New("há um draft de buff pendente")
	ErrNoPendingDraft    = errors.New("não há draft de buff pendente")
	ErrInvalidMove       = errors.New("lance inválido")
	ErrMandatoryCapture  = errors.New("captura obrigatória disponível")
	ErrMajorityCapture   = errors.New("lei da maioria: escolha a captura com mais peças")
	ErrInvalidBuff       = errors.New("buff não disponível neste draft")
	ErrInvalidBuffTarget = errors.New("alvo inválido para o buff selecionado")
	ErrInvalidDraftID    = errors.New("identificador de draft inválido")
)

// Position representa uma coordenada (Row, Col) no tabuleiro 8x8.
type Position struct {
	Row int `json:"row"`
	Col int `json:"col"`
}

func (p Position) InBounds() bool {
	return p.Row >= 0 && p.Row < BoardSize && p.Col >= 0 && p.Col < BoardSize
}

func (p Position) IsDark() bool {
	return p.InBounds() && (p.Row+p.Col)%2 == 1
}

// Piece representa uma peça no tabuleiro.
type Piece struct {
	ID          int      `json:"id"`
	Color       Color    `json:"color"`
	King        bool     `json:"king"`
	Pos         Position `json:"pos"`
	ShieldTurns int      `json:"shield_turns,omitempty"`
}

// Move representa um lance (simples ou captura simples/múltipla).
// Em capturas múltiplas, Path contém todas as casas de pouso intermediárias até To
// (ex.: [p1, To]); quando Path está vazio em um pedido do cliente, o motor aceita
// se existir uma única rota legal entre From e To.
type Move struct {
	From     Position   `json:"from"`
	To       Position   `json:"to"`
	Path     []Position `json:"path,omitempty"`
	Captured []Position `json:"captured,omitempty"`
}

// SealedCell representa uma casa bloqueada pelo buff Casa Selada.
type SealedCell struct {
	Pos            Position `json:"pos"`
	Owner          Color    `json:"owner"`
	RemainingPlies int      `json:"remaining_plies"`
}

// ActiveBuff representa um buff temporário ainda ativo para um jogador.
type ActiveBuff struct {
	BuffID         BuffID `json:"buff_id"`
	RemainingTurns int    `json:"remaining_turns"`
}

// DraftOffer representa uma oferta de draft no modo dynamic.
type DraftOffer struct {
	DraftID string   `json:"draft_id"`
	Player  Color    `json:"player"`
	Options []BuffID `json:"options"`
}

// BuffSelection representa a escolha de um buff durante o draft.
type BuffSelection struct {
	DraftID string    `json:"draft_id,omitempty"`
	BuffID  BuffID    `json:"buff_id"`
	Target  *Position `json:"target,omitempty"`
}

// CaptureRule define a política de captura da partida.
//
//   - CaptureRuleOfficial ("official"): captura obrigatória + lei da maioria.
//   - CaptureRuleHuffing ("huffing"): legal_moves libera capturas e lances simples;
//     ao ignorar uma captura disponível (ou escolher abaixo da maioria), aplica-se
//     o sopro removendo a peça infratora e sinalizando HuffedPiece.
//   - CaptureRuleFree ("free"): captura opcional; legal_moves libera todos os
//     movimentos simples e todas as capturas válidas sem obrigatoriedade, sem lei
//     da maioria e sem sopro.
type CaptureRule string

const (
	CaptureRuleOfficial CaptureRule = "official"
	CaptureRuleHuffing  CaptureRule = "huffing"
	CaptureRuleFree     CaptureRule = "free"
)

// Config parametriza a criação de uma instância do motor.
type Config struct {
	Mode         Mode        `json:"mode"`
	Ruleset      Ruleset     `json:"ruleset"`
	CaptureRule  CaptureRule `json:"capture_rule"`
	AllowHuffing bool        `json:"allow_huffing"`
	Seed         int64       `json:"seed"`
}

// NormalizeConfig preenche valores padrão e valida a configuração do motor.
func NormalizeConfig(cfg Config) (Config, error) {
	if cfg.Mode == "" {
		cfg.Mode = ModeClassic
	}
	if cfg.Mode != ModeClassic && cfg.Mode != ModeDynamic {
		return Config{}, fmt.Errorf("%w: modo %q", ErrInvalidConfig, cfg.Mode)
	}
	if cfg.Ruleset == "" {
		cfg.Ruleset = RulesetBrazilian
	}
	if cfg.Ruleset != RulesetBrazilian && cfg.Ruleset != RulesetInternational {
		return Config{}, fmt.Errorf("%w: ruleset %q", ErrInvalidConfig, cfg.Ruleset)
	}
	if cfg.CaptureRule == "" {
		if cfg.AllowHuffing {
			cfg.CaptureRule = CaptureRuleHuffing
		} else {
			cfg.CaptureRule = CaptureRuleOfficial
		}
	}
	switch cfg.CaptureRule {
	case CaptureRuleOfficial, CaptureRuleHuffing, CaptureRuleFree:
	default:
		return Config{}, fmt.Errorf("%w: capture_rule %q", ErrInvalidConfig, cfg.CaptureRule)
	}
	cfg.AllowHuffing = cfg.CaptureRule == CaptureRuleHuffing
	return cfg, nil
}

// Snapshot é a fotografia completa e serializável do estado do jogo.
type Snapshot struct {
	Mode            Mode                 `json:"mode"`
	Ruleset         Ruleset              `json:"ruleset"`
	CaptureRule     CaptureRule          `json:"capture_rule"`
	AllowHuffing    bool                 `json:"allow_huffing"`
	Turn            Color                `json:"turn"`
	Pieces          []Piece              `json:"pieces"`
	Momentum        map[Color]int        `json:"momentum"`
	ActiveBuffs     map[Color][]ActiveBuff `json:"active_buffs"`
	SealedCells     []SealedCell         `json:"sealed_cells,omitempty"`
	PendingDraft    *DraftOffer          `json:"pending_draft,omitempty"`
	LegalMoves      []Move               `json:"legal_moves,omitempty"`
	MoveCount       int                  `json:"move_count"`
	NoProgressPlies int                  `json:"no_progress_plies"`
	GameOver        bool                 `json:"game_over"`
	Winner          Color                `json:"winner,omitempty"`
	WinReason       WinReason            `json:"win_reason,omitempty"`
}

// MoveResult descreve o resultado determinístico da aplicação de um lance.
type MoveResult struct {
	Move           Move        `json:"move"`
	Captured       []Position  `json:"captured,omitempty"`
	Promoted       bool        `json:"promoted,omitempty"`
	HuffedPiece    *Position   `json:"huffed_piece,omitempty"`
	DraftTriggered *DraftOffer `json:"draft_triggered,omitempty"`
	ExtraTurn      bool        `json:"extra_turn,omitempty"`
	GameOver       bool        `json:"game_over"`
	Winner         Color       `json:"winner,omitempty"`
	WinReason      WinReason   `json:"win_reason,omitempty"`
	Snapshot       Snapshot    `json:"snapshot"`
}

// DraftResult descreve o resultado da escolha (ou auto-seleção) de um buff.
type DraftResult struct {
	DraftID      string    `json:"draft_id"`
	Player       Color     `json:"player"`
	Selected     BuffID    `json:"selected"`
	Target       *Position `json:"target,omitempty"`
	AutoSelected bool      `json:"auto_selected,omitempty"`
	ExtraTurn    bool      `json:"extra_turn,omitempty"`
	GameOver     bool      `json:"game_over"`
	Winner       Color     `json:"winner,omitempty"`
	WinReason    WinReason `json:"win_reason,omitempty"`
	Snapshot     Snapshot  `json:"snapshot"`
}

// Engine é o contrato puro e determinístico consumido pela camada room.
type Engine interface {
	Config() Config
	Snapshot() Snapshot
	LegalMoves(color Color) []Move
	ApplyMove(color Color, move Move) (MoveResult, error)
	SelectBuff(color Color, sel BuffSelection) (DraftResult, error)
	AutoSelectBuff(color Color) (DraftResult, error)
	ValidBuffTargets(color Color, buff BuffID) []Position
	GameOver() (over bool, winner Color, reason WinReason)
}
