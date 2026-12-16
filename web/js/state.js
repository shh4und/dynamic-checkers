/**
 * Central state store and local buff catalog.
 * No DOM manipulation here — pure data + helpers.
 */

export const BUFFS = {
  phantom_step: {
    id: 'phantom_step',
    name: 'Passo Fantasma',
    requiresTarget: false,
    tag: 'Imediato',
    description: 'Na próxima jogada, salte sobre 1 peça aliada adjacente e ignore casas seladas.',
  },
  anchor_shield: {
    id: 'anchor_shield',
    name: 'Escudo de Âncora',
    requiresTarget: true,
    tag: 'Alvo no tabuleiro',
    description: 'Protege uma peça aliada contra capturas por 2 jogadas.',
  },
  tactical_retreat: {
    id: 'tactical_retreat',
    name: 'Recuo Tático',
    requiresTarget: false,
    tag: 'Imediato',
    description: 'Na próxima jogada, pedras comuns podem mover 1 casa diagonal para trás.',
  },
  sealed_cell: {
    id: 'sealed_cell',
    name: 'Casa Selada',
    requiresTarget: true,
    tag: 'Alvo no tabuleiro',
    description: 'Bloqueia uma casa vazia do tabuleiro por 4 jogadas.',
  },
  shockwave: {
    id: 'shockwave',
    name: 'Onda de Choque',
    requiresTarget: true,
    tag: 'Alvo no tabuleiro',
    description: 'Empurra peças inimigas adjacentes à peça escolhida 1 casa para trás.',
  },
  flash_promotion: {
    id: 'flash_promotion',
    name: 'Promoção Relâmpago',
    requiresTarget: true,
    tag: 'Alvo no tabuleiro',
    description: 'Promove instantaneamente uma pedra aliada a Dama.',
  },
  overcharge: {
    id: 'overcharge',
    name: 'Sobrecarga',
    requiresTarget: false,
    tag: 'Imediato',
    description: 'Concede imediatamente um turno extra seguido.',
  },
};

export const CAPTURE_RULE_LABELS = {
  official: 'Obrigatória',
  huffing: 'Sopro',
  free: 'Livre',
};

export const MODE_DESCRIPTIONS = {
  classic: 'Tabuleiro 8×8 tradicional · 4 min por jogador (8 min totais), sem buffs.',
  dynamic: 'Partida rápida · 3 min por jogador, Medidor de Ímpeto (0/3) e draft de 3 buffs.',
};

export const CAPTURE_DESCRIPTIONS = {
  official: 'Captura obrigatória pelo caminho que toma mais peças (lei da maioria).',
  huffing: 'Pode ignorar a captura, mas a peça que deixou de capturar é removida.',
  free: 'Capturar é opcional; todas as jogadas válidas ficam liberadas.',
};

export const WIN_REASONS = {
  no_pieces: 'Todas as peças capturadas',
  no_moves: 'Sem lances legais',
  draw_moves: 'Empate por 80 lances sem progresso',
  resign: 'Desistência',
  timeout: 'Tempo esgotado',
  disconnect: 'Desconexão',
};

export const ERROR_MESSAGES = {
  unknown_type: 'Tipo de mensagem desconhecido',
  not_authenticated: 'Não autenticado',
  not_in_room: 'Você não está em uma sala',
  room_not_found: 'Sala não encontrada',
  room_full: 'Sala cheia',
  invalid_room_code: 'Código de sala inválido',
  game_not_started: 'Partida não iniciada',
  not_your_turn: 'Não é sua vez',
  invalid_move: 'Lance inválido',
  mandatory_capture: 'Captura obrigatória',
  invalid_buff_target: 'Alvo de buff inválido',
  draft_expired: 'Tempo de escolha esgotado',
  draft_not_found: 'Escolha de buff não encontrada',
  not_in_draft: 'Não há buff para escolher',
};

export const createState = () => ({
  // Auth / connection
  telegramReady: false,
  initData: '',
  startParam: '',
  devUser: 0,
  devName: '',

  // Room
  room: null, // { code, status, mode, ruleset, allow_huffing, players, your_color, startapp_param }
  game: null, // snapshot from GAME_STATE
  lastGameState: null,
  lastMove: null,
  huffedPiece: null,

  // Draft
  pendingDraft: null,
  draftOffer: null,
  draftValidTargets: {},
  draftExpiresAt: 0,
  draftDuration: 10000,

  // Clocks
  clocks: {
    white_clock_ms: 0,
    black_clock_ms: 0,
    active_color: 'white',
    paused: true,
    draft_remaining_ms: 0,
    server_time_unix_ms: 0,
    local_received_at: 0,
  },

  // Selection
  selectedPieceId: null,
  selectedMove: null,
  draftSelectedBuffId: null,

  // Result
  result: null,

  // Connection
  connected: false,
  reconnecting: false,
  bootDone: false,
});

export const state = createState();

export function resetGameState() {
  state.room = null;
  state.game = null;
  state.lastGameState = null;
  state.lastMove = null;
  state.huffedPiece = null;
  state.pendingDraft = null;
  state.draftOffer = null;
  state.draftValidTargets = {};
  state.draftExpiresAt = 0;
  state.draftSelectedBuffId = null;
  state.selectedPieceId = null;
  state.selectedMove = null;
  state.result = null;
  state.clocks = {
    white_clock_ms: 0,
    black_clock_ms: 0,
    active_color: 'white',
    paused: true,
    draft_remaining_ms: 0,
    server_time_unix_ms: 0,
    local_received_at: 0,
  };
}

export function getOrientation() {
  return state.room?.your_color || 'white';
}

export function toDisplayPos(row, col) {
  if (getOrientation() === 'black') {
    return { row: 7 - row, col: 7 - col };
  }
  return { row, col };
}

export function toLogicalPos(displayRow, displayCol) {
  if (getOrientation() === 'black') {
    return { row: 7 - displayRow, col: 7 - displayCol };
  }
  return { row: displayRow, col: displayCol };
}

export function algebraic(row, col) {
  const file = 'abcdefgh'[col];
  const rank = String(8 - row);
  return `${file}${rank}`;
}

export function displayAlgebraic(row, col) {
  const { row: dr, col: dc } = toDisplayPos(row, col);
  return algebraic(dr, dc);
}

export function formatClock(ms) {
  if (ms <= 0) return '00:00';
  const totalSeconds = Math.ceil(ms / 1000);
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`;
}

export function formatClockTenths(ms) {
  if (ms <= 0) return '0.0';
  const seconds = ms / 1000;
  return seconds.toFixed(1);
}
