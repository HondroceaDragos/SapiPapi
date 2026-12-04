// Header-authenticated SSE. Credentials never enter the URL.
const names = new Set(['tick', 'auction', 'zone-stats', 'market', 'contracts']);
export function connect(apiKey, onEvent, onStatus) {
  return connectWithHeaders({ 'X-Api-Key': apiKey }, onEvent, onStatus);
}
export function connectWithHeaders(headers, onEvent, onStatus, options = {}) {
  const fetchStream = options.fetch ?? globalThis.fetch;
  const retryMs = options.reconnectMs ?? 1000, idleMs = options.idleTimeoutMs ?? 45000;
  let stopped = false, abort = null, retryTimer = null, delay = retryMs;
  function dispatch(frame) {
    let type = 'message'; const data = [];
    for (const line of frame.replace(/\r\n/g, '\n').split('\n')) {
      if (line.startsWith('event:')) type = line.slice(6).trim();
      if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''));
    }
    if (!names.has(type) || stopped) return;
    let parsed = null;
    try { parsed = data.length ? JSON.parse(data.join('\n')) : null; } catch {}
    onEvent({ type, data: parsed });
  }
  async function open() {
    if (stopped) return;
    abort = new AbortController();
    let idleTimer;
    const resetIdle = () => { clearTimeout(idleTimer); idleTimer = setTimeout(() => abort?.abort(), idleMs); };
    resetIdle();
    try {
      const response = await fetchStream('/stream', { headers: { ...headers, Accept: 'text/event-stream' },
        signal: abort.signal, cache: 'no-store', credentials: 'same-origin' });
      if ([400, 401, 403].includes(response.status)) { stopped = true; onStatus?.('disconnected'); return; }
      if (!response.ok || !response.body) {
        const seconds = Number(response.headers?.get('Retry-After'));
        if (seconds > 0) delay = Math.min(60000, seconds * 1000);
        throw new Error('Stream unavailable');
      }
      if (stopped) return;
      onStatus?.('connected'); delay = retryMs;
      const reader = response.body.getReader(), decoder = new TextDecoder(); let buffer = '';
      try {
        while (!stopped) {
          const { value, done } = await reader.read(); if (done) break;
          resetIdle(); buffer += decoder.decode(value, { stream: true });
          let separator;
          while ((separator = /\r?\n\r?\n/.exec(buffer))) {
            dispatch(buffer.slice(0, separator.index)); buffer = buffer.slice(separator.index + separator[0].length);
          }
          if (buffer.length > 1048576) throw new Error('Stream event exceeds the size limit');
        }
      } finally { await reader.cancel().catch(() => {}); reader.releaseLock(); }
    } catch { /* Transient transport errors reconnect below. */ }
    finally { clearTimeout(idleTimer); }
    if (!stopped) {
      onStatus?.('reconnecting'); retryTimer = setTimeout(open, delay); delay = Math.min(10000, delay * 2);
    }
  }
  void open();
  return () => { stopped = true; clearTimeout(retryTimer); abort?.abort(); };
}
