/**
 * Main entry point — wires Telegram WebApp, WebSocket, renderer and user input.
 */

import {
  state,
  resetGameState,
  toLogicalPos,
  BUFFS,
} from './state.js';
import {
  initWsClient,
  send,
  reconnectNow,
  buildAuthUrl,
} from './ws-client.js';
import {
  initDomRefs,
  initBoard,
  setScreen,
  setOverlay,
  setLobbyView,
  setDraftMode,
  updateModeButtons,
  updateRulesetButtons,
  updateCaptureRuleButtons,
  showWaitingRoom,
  showQueue,
  renderRoom,
  renderGame,
  renderHighlights,
  renderDraft,
  renderDraftTargets,
  renderResult,
  patchClock,
  syncClockStatus,
  showToast,
  updateBoardOrientation,
  triggerCaptureFlash,
  getMandatoryCaptureInfo,
  nudgeCaptureNotice,
} from './renderer.js';

let lobbyMode = 'classic';
let lobbyRuleset = 'brazilian';
let lobbyCaptureRule = 'official';
let clockRaf = 0;
let resignPending = false;

function initTelegram() {
  const tg = window.Telegram?.WebApp;
  if (!tg) return;
  try {
    tg.ready?.();
    tg.expand?.();
    tg.setHeaderColor?.('#0C0D0F');
    tg.setBackgroundColor?.('#0C0D0F');
    state.telegramReady = true;
    state.initData = tg.initData || '';
    state.startParam = tg.initDataUnsafe?.start_param || '';
  } catch (err) {
    console.warn('Telegram init failed', err);
  }
}

function hapticImpact(style) {
  try {
    window.Telegram?.WebApp?.HapticFeedback?.impactOccurred?.(style);
  } catch (_) {}
}

function updateLobbyPreferences() {
  updateModeButtons(lobbyMode);
  updateRulesetButtons(lobbyRuleset);
  updateCaptureRuleButtons(lobbyCaptureRule);
}

function extractStartParam() {
  const urlParams = new URLSearchParams(window.location.search);
  const fromUrl = urlParams.get('startapp') || urlParams.get('start_param') || urlParams.get('room') || '';
  const tgStart = window.Telegram?.WebApp?.initDataUnsafe?.start_param || '';
  return tgStart || fromUrl;
}

function parseRoomCode(input) {
  const clean = (input || '').trim().toUpperCase().replace(/^ROOM_?/i, '');
  if (/^[A-Z0-9]{6}$/.test(clean)) return clean;
  return null;
}

function setLobby() {
  resetGameState();
  setOverlay('none');
  setScreen('lobby');
  setLobbyView('menu');
  updateLobbyPreferences();
}

function onWsMessage(msg) {
  if (msg.type === '_OPEN') {
    if (state.bootDone) {
      setOverlay('none');
    } else {
      state.bootDone = true;
    }
    return;
  }

  if (msg.type === '_CLOSE') {
    if (state.bootDone) {
      setOverlay('reconnecting');
    }
    return;
  }

  const { type, payload } = msg;

  switch (type) {
    case 'ROOM_STATE':
      handleRoomState(payload);
      break;
    case 'GAME_STATE':
      handleGameState(payload);
      break;
    case 'CLOCK_TICK':
      handleClockTick(payload);
      break;
    case 'DRAFT_OFFER':
      handleDraftOffer(payload);
      break;
    case 'GAME_OVER':
      handleGameOver(payload);
      break;
    case 'ERROR':
      handleError(payload);
      break;
    default:
      console.log('Unhandled message', type, payload);
  }
}

function handleRoomState(payload) {
  state.room = payload;
  updateBoardOrientation();
  renderRoom();

  if (payload.status !== 'drafting') {
    state.draftOffer = null;
    state.draftSelectedBuffId = null;
    setOverlay('none');
    setDraftMode('pick');
  }

  if (payload.status === 'waiting') {
    showWaitingRoom(payload.code);
    setScreen('lobby');
  } else if (payload.status === 'playing' || payload.status === 'drafting') {
    setScreen('match');
  } else if (payload.status === 'finished') {
    setScreen('result');
  }
}

function handleGameState(payload) {
  state.lastGameState = state.game;
  state.game = payload.snapshot;
  state.lastMove = payload.last_move || null;
  state.huffedPiece = payload.huffed_piece || null;
  state.selectedPieceId = null;
  state.selectedMove = null;

  if (state.huffedPiece) {
    showToast('Peça soprada! Captura ignorada.');
    triggerCaptureFlash([state.huffedPiece]);
  }
  if ((state.lastMove?.captured?.length || 0) > 0) {
    hapticImpact('medium');
    triggerCaptureFlash(state.lastMove.captured);
  }

  state.clocks.white_clock_ms = payload.white_clock_ms ?? state.clocks.white_clock_ms;
  state.clocks.black_clock_ms = payload.black_clock_ms ?? state.clocks.black_clock_ms;
  state.clocks.active_color = payload.snapshot?.turn || state.clocks.active_color;
  state.clocks.paused = Boolean(payload.clock_paused);
  state.clocks.local_received_at = Date.now();

  // Reconcile pending draft from snapshot if present
  if (payload.snapshot?.pending_draft) {
    state.pendingDraft = payload.snapshot.pending_draft;
  } else {
    state.pendingDraft = null;
  }

  renderRoom();
  renderGame();
  syncClockStatus(state.clocks.white_clock_ms, state.clocks.black_clock_ms);

  if (state.room?.status === 'drafting' && state.draftOffer) {
    const isYourDraft = state.draftOffer.player === state.room.your_color;
    setOverlay(isYourDraft ? 'draft' : 'none');
  } else {
    setOverlay('none');
    setDraftMode('pick');
    state.draftSelectedBuffId = null;
  }
}

function handleClockTick(payload) {
  state.clocks.white_clock_ms = payload.white_clock_ms;
  state.clocks.black_clock_ms = payload.black_clock_ms;
  state.clocks.active_color = payload.active_color;
  state.clocks.paused = payload.paused;
  state.clocks.draft_remaining_ms = payload.draft_remaining_ms;
  state.clocks.server_time_unix_ms = payload.server_time_unix_ms;
  state.clocks.local_received_at = Date.now();

  patchClock(
    state.clocks.white_clock_ms,
    state.clocks.black_clock_ms,
    state.clocks.draft_remaining_ms,
  );
  syncClockStatus(state.clocks.white_clock_ms, state.clocks.black_clock_ms);
}

function handleDraftOffer(payload) {
  state.draftOffer = payload.offer;
  state.draftValidTargets = payload.valid_targets || {};
  state.draftExpiresAt = payload.expires_at_unix_ms;
  state.draftDuration = payload.duration_ms || 10000;
  state.pendingDraft = payload.offer;

  hapticImpact('heavy');
  renderDraft();
  renderTurnAndOverlay();
}

function renderTurnAndOverlay() {
  if (!state.room || !state.game) return;
  const isDraft = state.room.status === 'drafting';
  const isYourDraft = state.draftOffer?.player === state.room.your_color;
  if (isDraft && isYourDraft) {
    setOverlay('draft');
  } else {
    setOverlay('none');
  }
}

function handleGameOver(payload) {
  state.result = payload;
  setOverlay('none');
  renderResult();
  setScreen('result');
}

function handleError(payload) {
  showToast(payload.message, payload.code);
}

function getInterpolatedClocks() {
  const now = Date.now();
  const elapsed = now - state.clocks.local_received_at;
  let white = state.clocks.white_clock_ms;
  let black = state.clocks.black_clock_ms;
  let draft = state.clocks.draft_remaining_ms;

  if (!state.clocks.paused) {
    if (state.clocks.active_color === 'white') {
      white = Math.max(0, white - elapsed);
    } else {
      black = Math.max(0, black - elapsed);
    }
  }

  if (state.draftOffer && state.draftExpiresAt) {
    draft = Math.max(0, state.draftExpiresAt - now);
  }

  return { white, black, draft };
}

function startClockLoop() {
  const tick = () => {
    const { white, black, draft } = getInterpolatedClocks();
    patchClock(white, black, draft);
    clockRaf = requestAnimationFrame(tick);
  };
  clockRaf = requestAnimationFrame(tick);
}

function getMoveDestination(move) {
  if (Array.isArray(move.path) && move.path.length > 0) {
    return move.path[move.path.length - 1];
  }
  return move.to;
}

function selectPieceIfMovable(snap, room, piece) {
  if (!piece || piece.color !== room.your_color) return false;
  const hasMoves = (snap.legal_moves || []).some(
    (m) => m.from.row === piece.pos.row && m.from.col === piece.pos.col,
  );
  if (!hasMoves) {
    if (getMandatoryCaptureInfo(snap, room).active) {
      hapticImpact('light');
      nudgeCaptureNotice();
    }
    return false;
  }
  hapticImpact('light');
  state.selectedPieceId = piece.id;
  state.selectedMove = null;
  renderHighlights();
  return true;
}

function onSquareClick(row, col) {
  const snap = state.game;
  const room = state.room;
  if (!snap || !room) return;

  // Draft target selection
  if (state.draftSelectedBuffId && state.draftOffer && room.status === 'drafting') {
    const buff = BUFFS[state.draftSelectedBuffId];
    if (buff?.requiresTarget) {
      const targets = state.draftValidTargets[state.draftSelectedBuffId] || [];
      const target = targets.find((t) => t.row === row && t.col === col);
      if (target) {
        hapticImpact('heavy');
        send('SELECT_BUFF', {
          draft_id: state.draftOffer.draft_id,
          buff_id: state.draftSelectedBuffId,
          target: { row, col },
        });
        state.draftSelectedBuffId = null;
        setDraftMode('pick');
      }
      return;
    }
  }

  if (room.status !== 'playing' || snap.turn !== room.your_color) {
    return;
  }

  const clickedPiece = snap.pieces.find((p) => p.pos.row === row && p.pos.col === col);

  // Move target selection
  if (state.selectedPieceId != null) {
    const piece = snap.pieces.find((p) => p.id === state.selectedPieceId);
    if (!piece) {
      state.selectedPieceId = null;
      state.selectedMove = null;
      renderHighlights();
      return;
    }

    // Clicking the already-selected piece deselects it
    if (clickedPiece && clickedPiece.id === piece.id) {
      state.selectedPieceId = null;
      state.selectedMove = null;
      renderHighlights();
      return;
    }

    const candidateMoves = (snap.legal_moves || []).filter(
      (m) => m.from.row === piece.pos.row && m.from.col === piece.pos.col,
    );

    // Try exact destination match first
    const exactMoves = candidateMoves.filter((m) => {
      const last = getMoveDestination(m);
      return last && last.row === row && last.col === col;
    });

    if (exactMoves.length === 1) {
      executeMove(exactMoves[0]);
      return;
    }

    if (exactMoves.length > 1) {
      // Multiple routes: need to disambiguate by intermediate step
      if (state.selectedMove && exactMoves.includes(state.selectedMove)) {
        executeMove(state.selectedMove);
        return;
      }
      // Store first ambiguous choice and wait for intermediate click
      state.selectedMove = exactMoves[0];
      renderHighlights();
      return;
    }

    // No exact destination — maybe clicked an intermediate path square
    const pathMoves = candidateMoves.filter((m) =>
      Array.isArray(m.path) &&
      m.path.some((p, idx) => idx < m.path.length - 1 && p.row === row && p.col === col),
    );

    if (pathMoves.length === 1) {
      state.selectedMove = pathMoves[0];
      executeMove(pathMoves[0]);
      return;
    }

    // Clicking another own movable piece switches selection immediately
    if (selectPieceIfMovable(snap, room, clickedPiece)) {
      return;
    }

    // Clicked somewhere else — deselect
    state.selectedPieceId = null;
    state.selectedMove = null;
    renderHighlights();
    return;
  }

  // Select own piece
  selectPieceIfMovable(snap, room, clickedPiece);
}

function executeMove(move) {
  send('MAKE_MOVE', {
    from: move.from,
    to: move.to,
    path: move.path,
  });
  state.selectedPieceId = null;
  state.selectedMove = null;
  renderHighlights();
}

function bindBoardEvents() {
  const board = document.getElementById('board');
  board.addEventListener('click', (e) => {
    // 1. Direct piece click (exact even during CSS transitions)
    const pieceEl = e.target.closest('.piece');
    if (pieceEl && state.game?.pieces) {
      const pieceId = Number(pieceEl.dataset.pieceId);
      const piece = state.game.pieces.find((p) => p.id === pieceId);
      if (piece) {
        onSquareClick(piece.pos.row, piece.pos.col);
        return;
      }
    }

    // 2. Direct square click (data-row/data-col are already logical coordinates)
    const sqEl = e.target.closest('.square');
    if (sqEl && sqEl.dataset.row != null && sqEl.dataset.col != null) {
      onSquareClick(Number(sqEl.dataset.row), Number(sqEl.dataset.col));
      return;
    }

    // 3. Fallback: geometry-based resolution
    const rect = board.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    const x = e.clientX - rect.left;
    const y = e.clientY - rect.top;
    const displayCol = Math.floor((x / rect.width) * 8);
    const displayRow = Math.floor((y / rect.height) * 8);
    if (displayCol < 0 || displayCol > 7 || displayRow < 0 || displayRow > 7) return;
    const logical = toLogicalPos(displayRow, displayCol);
    onSquareClick(logical.row, logical.col);
  });
}

function bindLobbyEvents() {
  document.querySelectorAll('.mode-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      lobbyMode = btn.dataset.mode;
      updateLobbyPreferences();
      hapticImpact('light');
    });
  });

  document.querySelectorAll('.rules-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      lobbyRuleset = btn.dataset.ruleset;
      updateLobbyPreferences();
      hapticImpact('light');
    });
  });

  document.querySelectorAll('.capture-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      lobbyCaptureRule = btn.dataset.captureRule || 'official';
      updateLobbyPreferences();
      hapticImpact('light');
    });
  });

  const infoBtn = document.getElementById('btn-info');
  const closeInfoBtn = document.getElementById('btn-close-info');
  const infoOverlay = document.getElementById('overlay-info');
  if (infoBtn) {
    infoBtn.addEventListener('click', () => {
      setOverlay('info');
      hapticImpact('light');
    });
  }
  if (closeInfoBtn) {
    closeInfoBtn.addEventListener('click', () => {
      setOverlay('none');
      hapticImpact('light');
    });
  }
  if (infoOverlay) {
    infoOverlay.addEventListener('click', (e) => {
      if (e.target === infoOverlay) {
        setOverlay('none');
      }
    });
  }
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && document.getElementById('app')?.dataset.overlay === 'info') {
      setOverlay('none');
    }
  });

  document.getElementById('btn-create').addEventListener('click', () => {
    hapticImpact('light');
    send('CREATE_ROOM', {
      mode: lobbyMode,
      ruleset: lobbyRuleset,
      capture_rule: lobbyCaptureRule,
    });
  });

  document.getElementById('btn-quick').addEventListener('click', () => {
    hapticImpact('light');
    send('QUICK_MATCH', {
      mode: lobbyMode,
      ruleset: lobbyRuleset,
      capture_rule: 'official',
    });
    showQueue(lobbyMode);
  });

  const joinInput = document.getElementById('join-code');
  document.getElementById('btn-join').addEventListener('click', () => {
    const code = parseRoomCode(joinInput.value);
    if (!code) {
      showToast('Código deve ter 6 caracteres alfanuméricos');
      return;
    }
    hapticImpact('light');
    send('JOIN_ROOM', { code });
  });

  joinInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      document.getElementById('btn-join').click();
    }
  });
  joinInput.addEventListener('input', () => {
    joinInput.value = joinInput.value.toUpperCase().replace(/[^A-Z0-9]/g, '').slice(0, 6);
  });

  document.getElementById('btn-cancel-waiting').addEventListener('click', () => {
    setLobbyView('menu');
  });

  document.getElementById('btn-cancel-queue').addEventListener('click', () => {
    setLobbyView('menu');
  });

  document.getElementById('btn-copy-code').addEventListener('click', async () => {
    const code = state.room?.code || document.getElementById('waiting-code').textContent;
    const shareUrl = buildShareUrl(code);
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(shareUrl);
        showToast('Link copiado');
      } else {
        showToast('Não foi possível copiar');
      }
    } catch (_) {
      showToast('Não foi possível copiar');
    }
  });

  document.getElementById('btn-share-telegram').addEventListener('click', () => {
    const code = state.room?.code || document.getElementById('waiting-code').textContent;
    const shareUrl = buildShareUrl(code);
    const text = encodeURIComponent(`Jogue damas comigo! Código: ${code}`);
    const tgUrl = `https://t.me/share/url?url=${encodeURIComponent(shareUrl)}&text=${text}`;
    try {
      window.Telegram?.WebApp?.openTelegramLink?.(tgUrl);
    } catch (_) {
      window.open(tgUrl, '_blank');
    }
  });
}

const TELEGRAM_APP_URL = 'https://t.me/dynamic_checkers_bot/dynamic_checkers';

function buildShareUrl(code) {
  const isLocal = window.location.hostname === 'localhost' || window.location.hostname === '127.0.0.1';
  if (isLocal && !window.Telegram?.WebApp?.initData) {
    const base = window.location.origin + window.location.pathname;
    return `${base}?startapp=room_${code}`;
  }
  return `${TELEGRAM_APP_URL}?startapp=room_${code}`;
}

function bindMatchEvents() {
  const resignBtn = document.getElementById('btn-resign');
  resignBtn.addEventListener('click', () => {
    if (!resignPending) {
      resignPending = true;
      resignBtn.textContent = 'Confirmar?';
      setTimeout(() => {
        resignPending = false;
        resignBtn.textContent = 'Desistir';
      }, 2500);
      return;
    }
    resignPending = false;
    resignBtn.textContent = 'Desistir';
    send('RESIGN', {});
  });
}

function bindResultEvents() {
  document.getElementById('btn-lobby').addEventListener('click', () => {
    hapticImpact('light');
    setLobby();
  });
  document.getElementById('btn-new-quick').addEventListener('click', () => {
    hapticImpact('light');
    setLobby();
    send('QUICK_MATCH', {
      mode: lobbyMode,
      ruleset: lobbyRuleset,
      capture_rule: 'official',
    });
    showQueue(lobbyMode);
  });
}

function bindDraftEvents() {
  const draftCards = document.getElementById('draft-cards');
  const draftSub = document.getElementById('draft-sub');

  draftCards.addEventListener('click', (e) => {
    const card = e.target.closest('.draft-card');
    if (!card) return;
    const buffId = card.dataset.buffId;
    const buff = BUFFS[buffId];
    if (!buff || !state.draftOffer) return;

    if (buff.requiresTarget) {
      hapticImpact('heavy');
      state.draftSelectedBuffId = buffId;
      setDraftMode('target');
      renderDraftTargets(buffId);
      draftSub.textContent = `Escolha um alvo para ${buff.name}`;
    } else {
      hapticImpact('heavy');
      send('SELECT_BUFF', { draft_id: state.draftOffer.draft_id, buff_id: buffId });
    }
  });

  document.getElementById('btn-draft-back').addEventListener('click', () => {
    state.draftSelectedBuffId = null;
    setDraftMode('pick');
    document.querySelectorAll('.draft-target-candidate').forEach((n) => n.classList.remove('draft-target-candidate'));
    if (state.draftOffer) {
      renderDraft();
    }
    hapticImpact('light');
  });

  document.getElementById('btn-draft-auto').addEventListener('click', () => {
    if (!state.draftSelectedBuffId || !state.draftOffer) return;
    hapticImpact('heavy');
    send('SELECT_BUFF', {
      draft_id: state.draftOffer.draft_id,
      buff_id: state.draftSelectedBuffId,
    });
    state.draftSelectedBuffId = null;
    setDraftMode('pick');
  });
}

function bindReconnectEvent() {
  document.getElementById('btn-reconnect-now').addEventListener('click', () => {
    reconnectNow();
  });
}

function boot() {
  initTelegram();
  initDomRefs();
  initBoard();
  updateLobbyPreferences();

  bindLobbyEvents();
  bindBoardEvents();
  bindMatchEvents();
  bindResultEvents();
  bindDraftEvents();
  bindReconnectEvent();

  setScreen('lobby');
  setLobbyView('menu');
  setOverlay('none');

  initWsClient(onWsMessage);
  startClockLoop();
}

boot();
