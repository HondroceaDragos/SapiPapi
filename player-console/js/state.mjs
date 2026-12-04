// player-console/js/state.mjs
// Pure reducer: (state, {type, data}) -> new state. No DOM, no fetch.
// `type` is an SSE event name (tick/auction/zone-stats/market/contracts) or
// one of the client-originated kinds: game-state, me, suppliers, map-metadata.
export const initialState = {
  phase: 'LOBBY', tick: 0, team: null, balance: 0,
  gameName: null,
  teamDisplayNames: {},
  teamRoster: null,
  lobbyTeams: null,
  supplierAssociationsVisible: false,
  auction: null, auctionSettings: null, auctionBidHistory: [], leaderboard: [], leaderboardHistory: [], ratingHistory: [], storeRevenueHistory: {},
  mapShelfCapacity: 0, storeRevenueCeiling: 0,
  myStores: [], contracts: [], suppliers: [], supplierLinks: [],
  storesByName: {}, zonesByName: {}, storeOrder: [], connection: 'connecting',
};
const hideSupplierTeams = suppliers => suppliers.map(supplier => ({ ...supplier, activeTeams: null }));

function recordLeaderboard(state, data) {
  const history = state.leaderboardHistory ?? [];
  const phase = data?.phase ?? state.phase;
  if (phase === 'LOBBY' || phase === 'AUCTION') return [];
  if (!['PLAYING', 'FINISHED'].includes(phase) || !Number.isSafeInteger(data?.tick) || data.tick < 0 || !data.leaderboard?.length) return history;
  const last = history.at(-1);
  const preceding = last && data.tick <= last.tick ? (data.tick === last.tick ? history.slice(0, -1) : []) : history;
  // Bound session memory while retaining a full default 90-minute game.
  return [...preceding, { tick: data.tick, leaderboard: data.leaderboard.map(e => ({ ...e })) }].slice(-5000);
}

function recordStoreRevenue(state, data) {
  const phase = data?.phase ?? state.phase;
  if (['LOBBY', 'AUCTION'].includes(phase)) return {};
  const history = data?.tick < state.tick ? {} : { ...state.storeRevenueHistory };
  if (!['PLAYING', 'FINISHED'].includes(phase)) return history;
  for (const store of data?.stores ?? []) {
    if (!Object.hasOwn(store, 'financials')) continue;
    const tick = store.financials?.tick, windowTicks = store.financials?.windowTicks, revenue = store.financials?.recentRevenue;
    if (!Number.isSafeInteger(tick) || tick < 0 || windowTicks !== 5 || !Number.isSafeInteger(revenue) || revenue < 0) {
      delete history[store.name]; continue;
    }
    if (tick < windowTicks) continue;
    const samples = store.id !== state.storesByName[store.name]?.id ? [] : history[store.name] ?? [];
    const last = samples.at(-1);
    if (last && tick !== last.tick && tick < last.tick + windowTicks) continue;
    const preceding = last?.tick === tick ? samples.slice(0, -1) : samples;
    // Sample the endpoint's five-tick total directly; no per-tick reconstruction.
    history[store.name] = [...preceding, { tick, windowTicks, revenue }].slice(-12);
  }
  return history;
}

const largestPositive = values => values.reduce((largest, value) => Number.isFinite(value) && value > largest ? value : largest, 0);

function reduceEvent(state, { type, data }) {
  switch (type) {
    case 'connection':
      return { ...state, connection: data };
    case 'tick': {
      const ownBalance = data?.leaderboard?.find(e => e.teamName === state.team)?.balance;
      return { ...state, tick: data?.tick ?? state.tick, phase: data?.phase ?? state.phase,
        leaderboard: data?.leaderboard ?? state.leaderboard,
        leaderboardHistory: recordLeaderboard(state, data),
        storeRevenueHistory: data?.tick < state.tick || ['LOBBY', 'AUCTION'].includes(data?.phase ?? state.phase)
          ? {} : state.storeRevenueHistory ?? {},
        balance: Number.isSafeInteger(ownBalance) && ownBalance >= 0 ? ownBalance : state.balance,
        ...(data?.phase === 'AUCTION' && state.leaderboardHistory?.length ? { leaderboard: data?.leaderboard ?? [] } : {}),
        ...(data?.phase === 'LOBBY' ? { myStores: [], contracts: [], auction: null, leaderboard: data?.leaderboard ?? [] } : {}) };
    }
    case 'auction': {
      const history = data?.roundId === state.auction?.roundId ? state.auctionBidHistory ?? [] : [];
      const previous = history.at(-1);
      const hasBid = typeof data?.currentLeader === 'string' && data.currentLeader.length > 0
        && Number.isSafeInteger(data.currentHighBid) && data.currentHighBid > 0;
      const changed = hasBid && (previous?.amount !== data.currentHighBid || previous?.teamName !== data.currentLeader);
      return { ...state, auction: data || null, auctionBidHistory: changed
        ? [...history, { teamName: data.currentLeader, amount: data.currentHighBid }].slice(-100) : history };
    }
    case 'market':
      return { ...state, myStores: data?.stores ?? [] };
    case 'contracts':
      return { ...state, contracts: (data?.contracts ?? []).filter(c => c.status === 'QUEUED' || c.status === 'ACTIVE') };
    case 'suppliers':
      return { ...state, suppliers: state.team === 'Spectator' || state.supplierAssociationsVisible ? data ?? [] : hideSupplierTeams(data ?? []) };
    case 'map-metadata':
      return { ...state, mapShelfCapacity: largestPositive((data?.stores ?? []).map(store => store.shelfCapacity)) };
    case 'supplier-links':
      return { ...state, supplierLinks: (state.team === 'Spectator' || state.supplierAssociationsVisible) && state.phase === 'PLAYING'
        ? (data ?? []).filter(link => ['ACTIVE', 'QUEUED'].includes(link.status)) : [] };
    case 'zone-stats': {
      const storesByName = { ...state.storesByName };
      for (const z of data?.zones ?? [])
        for (const st of z.stores ?? [])
          storesByName[st.storeName] = { ...storesByName[st.storeName], name: st.storeName,
            rating: st.rating, owner: st.ownerTeam, id: st.storeId };
      return { ...state, storesByName };
    }
    case 'game-state': {
      const storeRevenueHistory = recordStoreRevenue(state, data);
      const storesByName = { ...state.storesByName };
      for (const s of data?.stores ?? [])
        storesByName[s.name] = { ...storesByName[s.name], id: s.id, name: s.name, rating: s.rating, owner: s.owner,
          ...(Object.hasOwn(s, 'pricing') ? { pricing: s.pricing } : {}),
          ...(Object.hasOwn(s, 'financials') ? { financials: s.financials } : {}) };
      const zonesByName = { ...state.zonesByName };
      for (const z of data?.zones ?? []) zonesByName[z.name] = { id: z.id, name: z.name, population: z.population };
      return { ...state, phase: data?.phase ?? state.phase, tick: data?.tick ?? state.tick, storesByName, zonesByName,
        storeRevenueHistory,
        gameName: data?.gameName ?? state.gameName,
        teamDisplayNames: data?.teamDisplayNames ?? state.teamDisplayNames,
        // Own-team profile metadata may include a viewer outside this game's participants.
        teamRoster: data?.teamDisplayNames ? Object.keys(data.teamDisplayNames) : state.teamRoster,
        auctionSettings: data?.auctionSettings ?? state.auctionSettings,
        lobbyTeams: (data?.phase ?? state.phase) === 'LOBBY' ? data?.lobbyTeams ?? state.lobbyTeams : null,
        supplierAssociationsVisible: data?.supplierAssociationsVisible ?? state.supplierAssociationsVisible,
        ...(data?.supplierAssociationsVisible === false && state.team !== 'Spectator' ? { supplierLinks: [], suppliers: hideSupplierTeams(state.suppliers) } : {}),
        storeOrder: data?.stores ? data.stores.map(st => st.name) : state.storeOrder,
        ...(data?.phase === 'AUCTION' ? { leaderboardHistory: [], ...(state.leaderboardHistory?.length ? { leaderboard: [] } : {}) } : {}),
        ...(data?.phase === 'LOBBY' ? { myStores: [], contracts: [], auction: null, leaderboard: [], leaderboardHistory: [] } : {}) };
    }
    case 'me':
      return { ...state, team: data.teamName, balance: data.balance,
        ...(data.teamName !== state.team ? { supplierLinks: [] } : {}),
        teamDisplayNames: { ...state.teamDisplayNames, [data.teamName]: data.displayName ?? data.teamName } };
    default:
      return state;
  }
}

export function reduce(state, event) {
  let next = reduceEvent(state, event);
  const history = state.ratingHistory ?? [];
  // One reference scale for the loaded map; freeze it during play so sales never rescale the bars.
  if (!(next.storeRevenueCeiling > 0) || ['LOBBY', 'AUCTION'].includes(next.phase)
    || next.tick < state.tick || next.mapShelfCapacity !== state.mapShelfCapacity) {
    const ceiling = (next.mapShelfCapacity ?? 0) * largestPositive(next.suppliers.map(supplier => supplier.pricePerUnit)) * 3;
    next = { ...next, storeRevenueCeiling: Number.isFinite(ceiling) && ceiling > 0 ? ceiling : 0 };
  }
  if (['LOBBY', 'AUCTION'].includes(next.phase)) return { ...next, ratingHistory: [], storeRevenueHistory: {}, supplierLinks: [],
    ...(next.phase === 'LOBBY' || next.phase === 'AUCTION' && state.phase !== 'AUCTION' ? { auctionBidHistory: [] } : {}) };
  if (!['PLAYING', 'FINISHED'].includes(next.phase) || !['game-state', 'zone-stats'].includes(event.type)
    || !Number.isSafeInteger(next.tick) || next.tick < 0) return next;
  const stores = Object.entries(next.storesByName).map(([name, store]) => ({ name, owner: store.owner, rating: store.rating }));
  if (!stores.length) return next;
  const last = history.at(-1);
  const preceding = last && next.tick <= last.tick ? (next.tick === last.tick ? history.slice(0, -1) : []) : history;
  return { ...next, ratingHistory: [...preceding, { tick: next.tick, stores }].slice(-5000) };
}

export const selectMyStores = (s) => s.myStores;
export const selectContracts = (s) => s.contracts;

// Map metadata is baked; ownership, financials and public prices are live.
// Other teams' inventory comes from GET /stores/{id}. null means unavailable.
export function selectStoreDetails(s, marker, fetched = {}) {
  const live = s.storesByName[marker.name] ?? {};
  const id = live.id ?? fetched.id;
  const owner = Object.hasOwn(live, 'owner') ? live.owner : fetched.owner ?? null;
  const mine = !!s.team && owner === s.team;
  const market = mine ? s.myStores.find(st => st.storeId === id) : null;
  const inventory = market?.inventory ?? fetched.inventory ?? null;
  return {
    id, name: marker.name, owner,
    rating: market?.rating ?? live.rating ?? fetched.rating ?? null,
    shelfCapacity: market?.shelfCapacity ?? fetched.shelfCapacity ?? marker.shelfCapacity,
    usedShelfSpace: market?.usedShelfSpace ?? (inventory ? inventory.reduce((n, i) => n + i.quantity, 0) : null),
    lat: marker.lat, lng: marker.lng,
    zones: (marker.zones ?? []).map(name => ({ name, population: s.zonesByName[name]?.population ?? null })),
    inventory, pricing: Object.hasOwn(live, 'pricing') ? live.pricing : fetched.pricing ?? null,
    financials: Object.hasOwn(live, 'financials') ? live.financials : fetched.financials ?? null,
    contracts: mine ? s.contracts
      .filter(c => c.storeId === id && (c.status === 'QUEUED' || c.status === 'ACTIVE'))
      .map(c => ({ ...c, supplier: s.suppliers.find(su => su.id === c.supplierId) ?? null })) : null,
  };
}
