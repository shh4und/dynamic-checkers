/**
 * WebSocket client with exponential backoff and backend contract.
 */

import { state } from './state.js';

const WS_BASE = (() => {
  const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${protocol}//${window.location.host}`;
})();

let ws = null;
let messageHandler = null;
let reconnectTimer = null;
let currentUrl = '';
let intentionalClose = false;
let attempt = 0;
const pendingQueue = [];

export function initWsClient(onMessage) {
  messageHandler = onMessage;
  currentUrl = buildAuthUrl();
  connect();
}

export function buildAuthUrl() {
  const params = new URLSearchParams();
  const urlParams = new URLSearchParams(window.location.search);

  const initData = window.Telegram?.WebApp?.initData || '';
  let startParam = window.Telegram?.WebApp?.initDataUnsafe?.start_param || '';

  // Fallbacks for local testing
  if (!startParam) {
    startParam = urlParams.get('startapp') || urlParams.get('start_param') || '';
    const roomParam = urlParams.get('room');
    if (!startParam && roomParam) {
      const clean = roomParam.trim().toUpperCase().replace(/^ROOM_?/i, '');
      if (/^[A-Z0-9]{6}$/.test(clean)) {
        startParam = `room_${clean}`;
      }
    }
  }

  if (initData) {
    params.append('initData', initData);
    if (startParam) params.append('start_param', startParam);
  } else {
    let devUser = urlParams.get('dev_user');
    let devName = urlParams.get('dev_name');
    if (!devUser) {
      const saved = sessionStorage.getItem('damas_dev_user');
      if (saved) {
        devUser = saved;
      } else {
        devUser = String(100000 + Math.floor(Math.random() * 899999));
        sessionStorage.setItem('damas_dev_user', devUser);
      }
    }
    if (!devName) {
      devName = urlParams.get('dev_name') || sessionStorage.getItem('damas_dev_name') || 'Jogador';
      sessionStorage.setItem('damas_dev_name', devName);
    }
    params.append('dev_user', devUser);
    params.append('dev_name', devName);
    if (startParam) params.append('start_param', startParam);
  }

  return `${WS_BASE}/ws?${params.toString()}`;
}

function connect() {
  if (ws) {
    try { ws.close(); } catch (_) {}
  }

  try {
    ws = new WebSocket(currentUrl);

    ws.onopen = () => {
      state.connected = true;
      state.reconnecting = false;
      attempt = 0;
      while (pendingQueue.length > 0 && ws && ws.readyState === WebSocket.OPEN) {
        ws.send(pendingQueue.shift());
      }
      if (messageHandler) messageHandler({ type: '_OPEN' });
    };

    ws.onmessage = (event) => {
      try {
        const msg = JSON.parse(event.data);
        if (messageHandler) messageHandler(msg);
      } catch (err) {
        console.warn('Invalid WS message', event.data, err);
      }
    };

    ws.onclose = () => {
      state.connected = false;
      ws = null;
      if (messageHandler) messageHandler({ type: '_CLOSE' });
      if (!intentionalClose) scheduleReconnect();
    };

    ws.onerror = (err) => {
      console.warn('WS error', err);
    };
  } catch (err) {
    console.error('Failed to create WebSocket', err);
    scheduleReconnect();
  }
}

function scheduleReconnect() {
  if (reconnectTimer) return;
  state.reconnecting = true;
  const delay = Math.min(1000 * 2 ** attempt, 10000);
  attempt += 1;
  reconnectTimer = window.setTimeout(() => {
    reconnectTimer = null;
    connect();
  }, delay);
}

export function reconnectNow() {
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  connect();
}

export function send(type, payload = {}) {
  const serialized = JSON.stringify({ type, payload });
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    if (ws && ws.readyState === WebSocket.CONNECTING) {
      pendingQueue.push(serialized);
      return true;
    }
    console.warn('Cannot send, WS not open', type);
    return false;
  }
  ws.send(serialized);
  return true;
}

export function close() {
  intentionalClose = true;
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  if (ws) {
    ws.close();
    ws = null;
  }
}
