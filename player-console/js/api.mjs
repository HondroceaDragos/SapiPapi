// player-console/js/api.mjs
import { addEntry } from './log.mjs';

export function buildRecord(method, path, headers, body) {
  const redacted = { ...headers };
  if (redacted['X-Api-Key']) redacted['X-Api-Key'] = '***';
  if (redacted['X-Admin-Secret']) redacted['X-Admin-Secret'] = '***';
  const rec = { method, path, headers: redacted, body: body == null ? null : JSON.stringify(body),
    status: null, ok: null, response: null };
  rec.withResult = (status, data) => Object.assign({}, rec, {
    status, ok: status >= 200 && status < 300,
    response: data == null ? '' : (typeof data === 'string' ? data : JSON.stringify(data)),
  });
  return rec;
}

export function makeApi(apiKey, base = '') {
  let readAdminSecret = '';
  async function call(method, path, body, log = true) {
    const headers = { 'X-Api-Key': apiKey };
    if (readAdminSecret && method === 'GET' && (path === '/game/state' || path === '/game/map' || path === '/suppliers' || path === '/admin/supplier-links' || /^\/stores\/\d+$/.test(path))) headers['X-Admin-Secret'] = readAdminSecret;
    if (body != null) headers['Content-Type'] = 'application/json';
    const rec = buildRecord(method, path, headers, body);
    if (log) addEntry(rec);                          // show as pending
    let status = 0, data = null;
    try {
      const res = await fetch(base + path, { method, headers, body: body == null ? undefined : JSON.stringify(body) });
      status = res.status;
      const text = await res.text();
      try { data = text ? JSON.parse(text) : ''; } catch { data = text; }
    } catch (e) { data = { error: String(e) }; }
    if (log) addEntry(rec.withResult(status, data)); // final entry (newest-first)
    if (status < 200 || status >= 300) throw Object.assign(new Error('HTTP ' + status), { status, data });
    return data;
  }
  async function adminCall(method, path, secret, log = true, body) {
    const headers = { 'X-Admin-Secret': secret };
    if (body != null) headers['Content-Type'] = 'application/json';
    const rec = buildRecord(method, path, headers, body);
    if (log) addEntry(rec);
    let status = 0, data = null;
    try {
      const res = await fetch(base + path, { method, headers, body: body == null ? undefined : JSON.stringify(body) });
      status = res.status;
      const text = await res.text();
      try { data = text ? JSON.parse(text) : ''; } catch { data = text; }
    } catch (e) { data = { error: String(e) }; }
    if (log) addEntry(rec.withResult(status, data));
    if (status < 200 || status >= 300) throw Object.assign(new Error('HTTP ' + status), { status, data });
    return data;
  }
  const api = {
    setReadAdminSecret: secret => { readAdminSecret = secret || ''; },
    me: () => call('GET', '/teams/me'),
    localMode: async () => ['localhost', '127.0.0.1', '[::1]'].includes(globalThis.window?.location?.hostname),
    adminStatus: (secret, { quiet = false } = {}) => adminCall('GET', '/admin/status', secret, !quiet),
    setDisplayName: displayName => call('PUT', '/teams/me', { displayName }),
    teamInfo: () => fetch(base + '/teams/me', { headers: { 'X-Api-Key': apiKey } }).then(r => r.ok ? r.json() : null),  // quiet balance refresh (unlogged)
    gameState: () => call('GET', '/game/state', undefined, false), // authenticated, unlogged polling
    gameMap: () => call('GET', '/game/map', undefined, false),
    suppliers: ({ quiet = false } = {}) => call('GET', '/suppliers', undefined, !quiet),
    supplierLinks: ({ quiet = false } = {}) => call('GET', '/admin/supplier-links', undefined, !quiet),
    store: (id, { quiet = false } = {}) => call('GET', '/stores/' + id, undefined, !quiet),
    bid: (roundId, amount) => call('POST', '/auction/bid', { roundId, amount }),
    signContract: (c) => call('POST', '/contracts', c),
    cancelContract: (id) => call('DELETE', '/contracts/' + id),
    setPrice: (storeId, productCategory, qualityTier, price) =>
      call('PUT', `/stores/${storeId}/pricing`, { productCategory, qualityTier, price }),
    // organizer controls (admin secret) — for solo/local play
    startAuction: async secret => {
      if (await api.localMode()) {
        const games = await adminCall('GET', '/admin/games', secret);
        if (!games.some(game => ['CREATED', 'AUCTION', 'PLAYING'].includes(game.status))) {
          const defaults = globalThis.GameConfiguration?.defaults;
          if (!defaults) throw new Error('Game defaults are unavailable. Reload the player console.');
          const [teams, maps] = await Promise.all([adminCall('GET', '/admin/teams', secret), adminCall('GET', '/admin/maps', secret)]);
          // Use the same defaults as Game Management, independent of remembered draft edits.
          const game = await adminCall('POST', '/admin/game/init', secret, true, {
            ...defaults, name: 'Local game',
            participatingTeamIds: teams.filter(team => !team.spectator).map(team => team.id), mapId: maps[0]?.id ?? null
          });
          await adminCall('POST', `/admin/game/${game.gameId}/publish`, secret);
        }
      }
      return adminCall('POST', '/admin/start-auction', secret);
    },
    startGame: (secret) => adminCall('POST', '/admin/start-game', secret),
    resetGame: (secret) => adminCall('POST', '/admin/reset', secret),
  };
  return api;
}
