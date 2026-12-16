/**
 * Renderer: owns all DOM mutations for the app.
 * Strict rules:
 * - No innerHTML anywhere.
 * - 64 board squares created once and reused.
 * - Pieces reconciled by data-piece-id.
 * - patchClock only mutates textContent.
 */

import {
  state,
  BUFFS,
  CAPTURE_RULE_LABELS,
  MODE_DESCRIPTIONS,
  CAPTURE_DESCRIPTIONS,
  WIN_REASONS,
  ERROR_MESSAGES,
  getOrientation,
  toDisplayPos,
  toLogicalPos,
  algebraic,
  displayAlgebraic,
  formatClock,
  formatClockTenths,
} from './state.js';

const el = {};
let boardInitialized = false;
const squareEls = new Map(); // key: "r,c" -> DOM
const pieceEls = new Map();  // key: piece.id -> DOM
const highlightEls = [];
let coordinateEls = [];

function $(id) {
  return document.getElementById(id);
}

function clearChildren(node) {
  while (node.firstChild) {
    node.removeChild(node.firstChild);
  }
}

function create(tag, className, attrs = {}) {
  const node = document.createElement(tag);
  if (className) {
    if (Array.isArray(className)) {
      node.classList.add(...className.filter(Boolean));
    } else {
      node.classList.add(className);
    }
  }
  Object.entries(attrs).forEach(([k, v]) => {
    if (v === undefined || v === null) return;
    if (k === 'textContent') {
      node.textContent = String(v);
    } else if (k === 'dataset') {
      Object.entries(v).forEach(([dk, dv]) => {
        node.dataset[dk] = String(dv);
      });
    } else {
      node.setAttribute(k, String(v));
    }
  });
  return node;
}

export function initDomRefs() {
  Object.assign(el, {
    app: $('app'),
    board: $('board'),
    barSelf: $('bar-self'),
    barOpponent: $('bar-opponent'),
    squaresLayer: $('squares-layer'),
    piecesLayer: $('pieces-layer'),
    highlightsLayer: $('highlights-layer'),
    filesTop: $('files-top'),
    filesBottom: $('files-bottom'),
    ranksLeft: $('ranks-left'),
    ranksRight: $('ranks-right'),
    waitingCode: $('waiting-code'),
    modeDesc: $('mode-desc'),
    captureDesc: $('capture-desc'),
    toast: $('toast'),
    toastMessage: $('toast-message'),
    draftCards: $('draft-cards'),
    draftTimer: $('draft-timer'),
    draftSub: $('draft-sub'),
    matchMode: $('match-mode'),
    matchCode: $('match-code'),
    turnIndicator: $('turn-indicator'),
    captureNotice: $('capture-notice'),
    opponentName: $('opponent-name'),
    selfName: $('self-name'),
    opponentConnection: $('opponent-connection'),
    selfConnection: $('self-connection'),
    clockOpponent: $('clock-opponent'),
    clockSelf: $('clock-self'),
    momentumOpponent: $('momentum-opponent'),
    momentumSelf: $('momentum-self'),
    buffsOpponent: $('buffs-opponent'),
    buffsSelf: $('buffs-self'),
    resultTitle: $('result-title'),
    resultReason: $('result-reason'),
    resultClockSelf: $('result-clock-self'),
    resultClockOpponent: $('result-clock-opponent'),
    resultMoveCount: $('result-move-count'),
    queueModeLabel: $('queue-mode-label'),
  });
}

export function initBoard() {
  if (boardInitialized) return;
  clearChildren(el.squaresLayer);
  for (let row = 0; row < 8; row++) {
    for (let col = 0; col < 8; col++) {
      const sq = create('div', 'square', {
        role: 'gridcell',
        'data-row': row,
        'data-col': col,
        'data-square': algebraic(row, col),
        'data-playable': (row + col) % 2 === 1,
      });
      el.squaresLayer.appendChild(sq);
      squareEls.set(`${row},${col}`, sq);
    }
  }
  boardInitialized = true;
  updateBoardOrientation();
}

export function updateBoardOrientation() {
  const files = ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'];
  const ranks = ['8', '7', '6', '5', '4', '3', '2', '1'];
  const orient = getOrientation();
  const displayFiles = orient === 'black' ? [...files].reverse() : files;
  const displayRanks = orient === 'black' ? [...ranks].reverse() : ranks;

  // Position the 64 fixed squares according to orientation
  for (let row = 0; row < 8; row++) {
    for (let col = 0; col < 8; col++) {
      const sq = squareEls.get(`${row},${col}`);
      if (!sq) continue;
      const { row: dRow, col: dCol } = toDisplayPos(row, col);
      sq.style.gridRow = String(dRow + 1);
      sq.style.gridColumn = String(dCol + 1);
    }
  }

  [el.filesTop, el.filesBottom].forEach((container) => {
    clearChildren(container);
    displayFiles.forEach((f) => {
      container.appendChild(create('span', ['coord-label', 'font-mono-tabular'], { textContent: f }));
    });
  });
  [el.ranksLeft, el.ranksRight].forEach((container) => {
    clearChildren(container);
    displayRanks.forEach((r) => {
      container.appendChild(create('span', ['coord-label', 'font-mono-tabular'], { textContent: r }));
    });
  });
}

export function setScreen(name) {
  el.app.dataset.screen = name;
}

export function setOverlay(name) {
  el.app.dataset.overlay = name;
}

export function setLobbyView(view) {
  el.app.dataset.lobbyView = view;
}

export function setDraftMode(mode) {
  el.app.dataset.draftMode = mode;
}

export function updateModeButtons(mode) {
  document.querySelectorAll('.mode-btn').forEach((btn) => {
    btn.setAttribute('aria-pressed', btn.dataset.mode === mode ? 'true' : 'false');
  });
  if (el.modeDesc) {
    el.modeDesc.textContent = MODE_DESCRIPTIONS[mode] || MODE_DESCRIPTIONS.classic;
  }
}

export function updateRulesetButtons(ruleset) {
  document.querySelectorAll('.rules-btn').forEach((btn) => {
    btn.setAttribute('aria-pressed', btn.dataset.ruleset === ruleset ? 'true' : 'false');
  });
}

export function updateCaptureRuleButtons(rule) {
  const normalized = CAPTURE_DESCRIPTIONS[rule] ? rule : 'official';
  document.querySelectorAll('.capture-btn').forEach((btn) => {
    btn.setAttribute('aria-pressed', btn.dataset.captureRule === normalized ? 'true' : 'false');
  });
  if (el.captureDesc) {
    el.captureDesc.textContent = CAPTURE_DESCRIPTIONS[normalized];
  }
}

export function showWaitingRoom(code) {
  el.waitingCode.textContent = code;
  setLobbyView('waiting');
}

export function showQueue(modeLabel) {
  el.queueModeLabel.textContent = modeLabel === 'dynamic' ? 'Dinâmico' : 'Clássico';
  setLobbyView('queue');
}

export function renderRoom() {
  const room = state.room;
  if (!room) return;
  const modeLabel = room.mode === 'dynamic' ? 'Dinâmico' : 'Clássico';
  const captureRule = room.capture_rule || state.game?.capture_rule || (room.allow_huffing ? 'huffing' : 'official');
  const captureLabel = CAPTURE_RULE_LABELS[captureRule] || CAPTURE_RULE_LABELS.official;
  el.matchMode.textContent = `${modeLabel} · ${captureLabel}`;
  el.matchCode.textContent = room.code;

  const opponent = room.players.find((p) => p.color !== room.your_color);
  const self = room.players.find((p) => p.color === room.your_color);

  el.opponentName.textContent = opponent?.name || 'Oponente';
  el.selfName.textContent = self?.name || 'Você';

  el.opponentConnection.dataset.connected = opponent?.connected !== false ? 'true' : 'false';
  el.opponentConnection.textContent = opponent?.connected !== false ? '●' : '○';
  el.selfConnection.dataset.connected = self?.connected !== false ? 'true' : 'false';
  el.selfConnection.textContent = self?.connected !== false ? '●' : '○';
}

export function renderGame() {
  const snap = state.game;
  if (!snap) return;
  updateBoardOrientation();
  renderPieces();
  renderSealedCells();
  renderHighlights();
  renderMomentum();
  renderActiveBuffs();
  renderTurnIndicator();
}

let captureNudgeTimer = 0;

export function getMandatoryCaptureInfo(snap, room) {
  if (!snap || !room || room.status !== 'playing' || snap.turn !== room.your_color) {
    return { active: false, maxCaptures: 0 };
  }
  const captureRule = snap.capture_rule || room.capture_rule || (room.allow_huffing ? 'huffing' : 'official');
  if (captureRule !== 'official') {
    return { active: false, maxCaptures: 0 };
  }
  const legalMoves = snap.legal_moves || [];
  if (legalMoves.length === 0) {
    return { active: false, maxCaptures: 0 };
  }
  const allCaptures = legalMoves.every(
    (m) => Array.isArray(m.captured) && m.captured.length > 0,
  );
  if (!allCaptures) {
    return { active: false, maxCaptures: 0 };
  }
  let maxCaptures = 0;
  for (const m of legalMoves) {
    if (m.captured.length > maxCaptures) {
      maxCaptures = m.captured.length;
    }
  }
  return { active: true, maxCaptures };
}

export function nudgeCaptureNotice() {
  const targets = [el.captureNotice, el.turnIndicator].filter(Boolean);
  if (targets.length === 0) return;
  if (captureNudgeTimer) {
    window.clearTimeout(captureNudgeTimer);
    captureNudgeTimer = 0;
  }
  for (const node of targets) {
    node.dataset.nudge = 'false';
    // Force reflow so rapid clicks re-trigger the CSS animation
    void node.offsetWidth;
    node.dataset.nudge = 'true';
  }
  captureNudgeTimer = window.setTimeout(() => {
    for (const node of targets) {
      node.dataset.nudge = 'false';
    }
    captureNudgeTimer = 0;
  }, 460);
}

const SVG_NS = 'http://www.w3.org/2000/svg';

function createSvgEl(tag, attrs = {}) {
  const node = document.createElementNS(SVG_NS, tag);
  Object.entries(attrs).forEach(([k, v]) => {
    if (v === undefined || v === null) return;
    node.setAttribute(k, String(v));
  });
  return node;
}

function createPieceSvg() {
  const svg = createSvgEl('svg', {
    class: 'piece-svg',
    viewBox: '0 0 100 100',
    'aria-hidden': 'true',
    focusable: 'false',
  });

  svg.appendChild(createSvgEl('ellipse', {
    class: 'piece-shadow',
    cx: 50,
    cy: 56,
    rx: 40,
    ry: 37,
  }));

  svg.appendChild(createSvgEl('circle', {
    class: 'piece-rim',
    cx: 50,
    cy: 52,
    r: 40,
  }));

  svg.appendChild(createSvgEl('circle', {
    class: 'piece-disc',
    cx: 50,
    cy: 48,
    r: 40,
  }));

  svg.appendChild(createSvgEl('circle', {
    class: 'piece-ring-outer',
    cx: 50,
    cy: 48,
    r: 31,
  }));

  svg.appendChild(createSvgEl('circle', {
    class: 'piece-ring-inner',
    cx: 50,
    cy: 48,
    r: 22,
  }));

  svg.appendChild(createSvgEl('ellipse', {
    class: 'piece-specular',
    cx: 39,
    cy: 34,
    rx: 15,
    ry: 9,
    transform: 'rotate(-24 39 34)',
  }));

  svg.appendChild(createSvgEl('circle', {
    class: 'piece-shield-ring',
    cx: 50,
    cy: 48,
    r: 44,
  }));

  const crownGroup = createSvgEl('g', { class: 'piece-crown' });
  crownGroup.appendChild(createSvgEl('circle', {
    class: 'piece-crown-plate',
    cx: 50,
    cy: 48,
    r: 19,
  }));
  crownGroup.appendChild(createSvgEl('path', {
    class: 'piece-crown-icon',
    d: 'M36 55.5h28v3.5H36v-3.5zm0-2.5l3-13 6.5 6L50 38.5l4.5 7.5 6.5-6 3 13H36z',
  }));
  svg.appendChild(crownGroup);

  return svg;
}

function renderPieces() {
  const snap = state.game;
  const room = state.room;
  if (!snap) return;
  const currentIds = new Set();

  const isYourTurn = Boolean(room && room.status === 'playing' && snap.turn === room.your_color);
  const captureInfo = getMandatoryCaptureInfo(snap, room);
  const movableCoords = new Set();
  if (isYourTurn) {
    for (const m of snap.legal_moves || []) {
      movableCoords.add(`${m.from.row},${m.from.col}`);
    }
  }

  for (const piece of snap.pieces) {
    currentIds.add(String(piece.id));
    let node = pieceEls.get(String(piece.id));
    const { row: dRow, col: dCol } = toDisplayPos(piece.pos.row, piece.pos.col);
    const wasNonKing = node ? node.dataset.king === 'false' : false;

    if (!node) {
      node = create('div', 'piece', {
        'data-piece-id': piece.id,
        'aria-label': `${piece.color} ${piece.king ? 'dama' : 'pedra'} ${algebraic(piece.pos.row, piece.pos.col)}`,
      });
      const svg = createPieceSvg();
      const shield = create('span', 'shield-badge');
      node.appendChild(svg);
      node.appendChild(shield);
      el.piecesLayer.appendChild(node);
      pieceEls.set(String(piece.id), node);
    }

    node.dataset.color = piece.color;
    node.dataset.king = String(piece.king);
    node.dataset.shieldTurns = String(piece.shield_turns || 0);
    node.dataset.buff = (piece.shield_turns || 0) > 0 ? 'anchor' : 'none';
    node.dataset.selected = state.selectedPieceId === piece.id ? 'true' : 'false';
    const isMovable = isYourTurn && piece.color === room.your_color && movableCoords.has(`${piece.pos.row},${piece.pos.col}`);
    node.dataset.movable = isMovable ? 'true' : 'false';
    node.dataset.mustCapture = (captureInfo.active && isMovable) ? 'true' : 'false';
    node.setAttribute('aria-label', `${piece.color} ${piece.king ? 'dama' : 'pedra'} ${algebraic(piece.pos.row, piece.pos.col)}`);

    if (wasNonKing && piece.king) {
      node.dataset.justPromoted = 'true';
      const promotedNode = node;
      window.setTimeout(() => {
        if (promotedNode.dataset.justPromoted === 'true') {
          delete promotedNode.dataset.justPromoted;
        }
      }, 900);
    }

    const badge = node.querySelector('.shield-badge');
    if (badge) {
      badge.textContent = (piece.shield_turns || 0) > 0 ? String(piece.shield_turns) : '';
      badge.style.display = (piece.shield_turns || 0) > 0 ? 'block' : 'none';
    }

    node.style.transform = `translate(${dCol * 100}%, ${dRow * 100}%)`;
  }

  for (const [id, node] of pieceEls.entries()) {
    if (!currentIds.has(id)) {
      node.remove();
      pieceEls.delete(id);
    }
  }
}

function renderSealedCells() {
  const snap = state.game;
  const sealed = snap?.sealed_cells || [];

  // Reset all squares first
  for (const sq of squareEls.values()) {
    sq.dataset.sealed = 'false';
    const oldCounter = sq.querySelector('.sealed-counter');
    if (oldCounter) oldCounter.remove();
  }

  for (const cell of sealed) {
    const { row, col } = cell.pos;
    const sq = squareEls.get(`${row},${col}`);
    if (!sq) continue;
    sq.dataset.sealed = 'true';
    sq.dataset.sealedPlies = String(cell.remaining_plies || 0);
    const counter = create('span', ['sealed-counter', 'font-mono-tabular'], {
      textContent: String(cell.remaining_plies || 0),
    });
    sq.appendChild(counter);
  }
}

function clearHighlights() {
  clearChildren(el.highlightsLayer);
  highlightEls.length = 0;
  document.querySelectorAll('.draft-target-candidate').forEach((n) => n.classList.remove('draft-target-candidate'));
}

function addHighlight(kind, displayRow, displayCol, extraClass = '') {
  const classes = ['highlight', kind];
  if (extraClass) classes.push(extraClass);
  const h = create('div', classes, {
    'data-kind': extraClass || kind,
    style: `transform: translate(${displayCol * 100}%, ${displayRow * 100}%);`,
  });
  el.highlightsLayer.appendChild(h);
  highlightEls.push(h);
}

export function triggerCaptureFlash(positions) {
  if (!el.board || !Array.isArray(positions) || positions.length === 0) return;
  for (const pos of positions) {
    const dp = toDisplayPos(pos.row, pos.col);
    const flash = create('div', 'capture-flash', {
      style: `transform: translate(${dp.col * 100}%, ${dp.row * 100}%);`,
    });
    el.board.appendChild(flash);
    window.setTimeout(() => {
      flash.remove();
    }, 450);
  }
}

export function renderHighlights() {
  clearHighlights();

  // Keep piece selection attribute in sync immediately on click
  for (const [id, node] of pieceEls.entries()) {
    node.dataset.selected = String(state.selectedPieceId) === id ? 'true' : 'false';
  }

  const snap = state.game;
  if (!snap) return;

  // Last move
  if (state.lastMove?.from && state.lastMove?.to) {
    const from = toDisplayPos(state.lastMove.from.row, state.lastMove.from.col);
    const to = toDisplayPos(state.lastMove.to.row, state.lastMove.to.col);
    addHighlight('last-move', from.row, from.col, 'last-move-from');
    addHighlight('last-move', to.row, to.col, 'last-move-to');
    for (const p of state.lastMove.path || []) {
      if (p.row === state.lastMove.to.row && p.col === state.lastMove.to.col) continue;
      if (p.row === state.lastMove.from.row && p.col === state.lastMove.from.col) continue;
      const dp = toDisplayPos(p.row, p.col);
      addHighlight('path', dp.row, dp.col);
    }
  }

  // Huff flash
  if (state.huffedPiece) {
    const dp = toDisplayPos(state.huffedPiece.row, state.huffedPiece.col);
    addHighlight('capture', dp.row, dp.col);
  }

  // Selection and legal targets
  if (state.selectedPieceId != null) {
    const piece = snap.pieces.find((p) => p.id === state.selectedPieceId);
    if (piece) {
      const dp = toDisplayPos(piece.pos.row, piece.pos.col);
      addHighlight('selected', dp.row, dp.col);

      const moves = (snap.legal_moves || []).filter(
        (m) => m.from.row === piece.pos.row && m.from.col === piece.pos.col,
      );
      for (const move of moves) {
        const isCapture = (move.captured?.length || 0) > 0;
        const path = Array.isArray(move.path) && move.path.length > 0 ? move.path : [move.to];
        const lastPath = path[path.length - 1];
        const dpTarget = toDisplayPos(lastPath.row, lastPath.col);
        addHighlight(isCapture ? 'capture' : 'target', dpTarget.row, dpTarget.col);

        // Intermediate path points (excluding from and final destination)
        for (let i = 0; i < path.length - 1; i++) {
          const p = path[i];
          if (p.row === piece.pos.row && p.col === piece.pos.col) continue;
          const ip = toDisplayPos(p.row, p.col);
          addHighlight('path', ip.row, ip.col);
        }
      }
    }
  }
}

export function renderMomentum() {
  const snap = state.game;
  const white = snap?.momentum?.white || 0;
  const black = snap?.momentum?.black || 0;
  const isDynamic = snap?.mode === 'dynamic';
  const yourColor = state.room?.your_color || 'white';
  const oppColor = yourColor === 'white' ? 'black' : 'white';

  function setTrack(track, value) {
    const dots = track.querySelectorAll('.momentum-dot');
    dots.forEach((dot, idx) => {
      dot.dataset.active = idx < value ? 'true' : 'false';
    });
    track.style.visibility = isDynamic ? 'visible' : 'hidden';
  }

  setTrack(el.momentumSelf, yourColor === 'white' ? white : black);
  setTrack(el.momentumOpponent, oppColor === 'white' ? white : black);
}

function buffShortName(buffId) {
  return BUFFS[buffId]?.name.split(' ').map((w) => w[0]).join('') || buffId;
}

export function renderActiveBuffs() {
  const snap = state.game;
  const yourColor = state.room?.your_color || 'white';
  const oppColor = yourColor === 'white' ? 'black' : 'white';

  function fill(container, color) {
    clearChildren(container);
    const list = snap?.active_buffs?.[color] || [];
    for (const b of list) {
      container.appendChild(create('span', 'buff-badge', { textContent: buffShortName(b.buff_id) }));
    }
  }

  fill(el.buffsSelf, yourColor);
  fill(el.buffsOpponent, oppColor);
}

export function renderTurnIndicator() {
  const room = state.room;
  const snap = state.game;
  if (!room || !snap) return;

  const isDrafting = room.status === 'drafting';
  const isYourDraft = isDrafting && state.draftOffer?.player === room.your_color;
  const isYourTurn = room.status === 'playing' && snap.turn === room.your_color;
  const captureInfo = getMandatoryCaptureInfo(snap, room);
  const captureLabel = captureInfo.maxCaptures > 1
    ? `Captura obrigatória · ${captureInfo.maxCaptures} peças`
    : 'Captura obrigatória';

  if (el.board) {
    el.board.dataset.yourTurn = isYourTurn ? 'true' : 'false';
  }
  if (el.turnIndicator) {
    el.turnIndicator.dataset.yourTurn = isYourTurn ? 'true' : 'false';
    el.turnIndicator.dataset.mustCapture = captureInfo.active ? 'true' : 'false';
  }
  if (el.captureNotice) {
    el.captureNotice.dataset.active = captureInfo.active ? 'true' : 'false';
    el.captureNotice.textContent = captureInfo.active ? captureLabel : '';
  }
  if (el.barSelf) {
    el.barSelf.dataset.activeTurn = (isYourTurn || isYourDraft) ? 'true' : 'false';
  }
  if (el.barOpponent) {
    el.barOpponent.dataset.activeTurn = (!isYourTurn && !isYourDraft && room.status !== 'finished') ? 'true' : 'false';
  }

  if (isDrafting && !isYourDraft) {
    el.turnIndicator.textContent = 'Oponente escolhendo buff…';
    return;
  }
  if (isYourDraft) {
    el.turnIndicator.textContent = 'Escolha seu buff';
    return;
  }

  if (captureInfo.active) {
    el.turnIndicator.textContent = captureLabel;
    return;
  }

  el.turnIndicator.textContent = isYourTurn ? 'Sua vez' : 'Vez do oponente';
}

/**
 * patchClock — only mutates textContent.
 */
export function patchClock(whiteMs, blackMs, draftMs, opts = {}) {
  const yourColor = state.room?.your_color || 'white';
  const selfMs = yourColor === 'white' ? whiteMs : blackMs;
  const oppMs = yourColor === 'white' ? blackMs : whiteMs;

  el.clockSelf.textContent = formatClock(selfMs);
  el.clockOpponent.textContent = formatClock(oppMs);

  if (draftMs != null && el.draftTimer) {
    el.draftTimer.textContent = formatClockTenths(draftMs);
  }
}

export function syncClockStatus(whiteMs, blackMs) {
  const yourColor = state.room?.your_color || 'white';
  const selfMs = yourColor === 'white' ? whiteMs : blackMs;
  const oppMs = yourColor === 'white' ? blackMs : whiteMs;

  const lowSelf = selfMs <= 10000 && selfMs > 0;
  const lowOpp = oppMs <= 10000 && oppMs > 0;
  el.clockSelf.dataset.lowTime = lowSelf ? 'true' : 'false';
  el.clockOpponent.dataset.lowTime = lowOpp ? 'true' : 'false';
}

export function renderDraft() {
  const offer = state.draftOffer;
  if (!offer) return;
  const isYourDraft = offer.player === (state.room?.your_color);
  el.draftSub.textContent = isYourDraft ? 'Sua vez de escolher' : 'Oponente escolhendo…';

  clearChildren(el.draftCards);
  for (const buffId of offer.options || []) {
    const buff = BUFFS[buffId];
    if (!buff) continue;
    const card = create('div', 'draft-card', {
      'data-buff-id': buffId,
      'aria-label': buff.name,
      role: 'button',
      tabindex: 0,
    });
    card.appendChild(create('h4', ['draft-card-name', 'font-serif-editorial'], { textContent: buff.name }));
    card.appendChild(create('span', ['draft-card-tag', 'font-condensed'], { textContent: buff.tag }));
    card.appendChild(create('p', ['draft-card-desc', 'font-condensed'], { textContent: buff.description }));
    el.draftCards.appendChild(card);
  }
}

export function renderDraftTargets(buffId) {
  const targets = state.draftValidTargets[buffId] || [];
  document.querySelectorAll('.draft-target-candidate').forEach((n) => n.classList.remove('draft-target-candidate'));

  for (const t of targets) {
    const { row: dRow, col: dCol } = toDisplayPos(t.row, t.col);
    // Candidate may be a square or a piece
    const sq = squareEls.get(`${t.row},${t.col}`);
    if (sq) sq.classList.add('draft-target-candidate');

    const piece = state.game?.pieces.find((p) => p.pos.row === t.row && p.pos.col === t.col);
    if (piece) {
      const node = pieceEls.get(String(piece.id));
      if (node) node.classList.add('draft-target-candidate');
    }
  }
}

export function renderResult() {
  const r = state.result;
  const room = state.room;
  if (!r || !room) return;

  const isWin = r.winner === room.your_color;
  const isDraw = !r.winner;
  el.resultTitle.textContent = isDraw ? 'Empate' : (isWin ? 'Vitória' : 'Derrota');
  el.resultReason.textContent = WIN_REASONS[r.reason] || r.reason;

  const yourColor = room.your_color;
  el.resultClockSelf.textContent = formatClock(yourColor === 'white' ? r.white_clock_ms : r.black_clock_ms);
  el.resultClockOpponent.textContent = formatClock(yourColor === 'white' ? r.black_clock_ms : r.white_clock_ms);
  el.resultMoveCount.textContent = String(r.move_count || 0);
}

let toastTimer = 0;

export function showToast(message, code) {
  const friendly = ERROR_MESSAGES[code] || message;
  if (!friendly) return;
  if (toastTimer) {
    window.clearTimeout(toastTimer);
    toastTimer = 0;
  }
  el.toastMessage.textContent = friendly;
  el.toast.dataset.visible = 'true';
  toastTimer = window.setTimeout(() => {
    el.toast.dataset.visible = 'false';
    toastTimer = 0;
  }, 3500);
}

export function getSquareElement(row, col) {
  return squareEls.get(`${row},${col}`);
}

export function getPieceElement(pieceId) {
  return pieceEls.get(String(pieceId));
}

export function getBoardNode() {
  return {
    squaresLayer: el.squaresLayer,
    piecesLayer: el.piecesLayer,
    highlightsLayer: el.highlightsLayer,
  };
}

export { create };
