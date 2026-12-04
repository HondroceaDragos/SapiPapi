// player-console/js/app.mjs
import { makeApi } from './api.mjs';
import { SHOW_LOCAL_KEYS } from './settings.mjs';
import { connect } from './sse.mjs';
import { initialState, reduce } from './state.mjs';
import { onLog, renderLog } from './log.mjs';
import { renderBanner, renderHeaderStatus } from './ui/banner.mjs';
import { renderAuction } from './ui/auction.mjs';
import { renderStores } from './ui/stores.mjs';
import { createManagementWorkspace } from './ui/management.mjs';
import { renderPhaseLayout } from './ui/phases.mjs';
import { ownedStores, selectedOwnedStore } from './ui/viewState.mjs';
import { createThemeControl } from './ui/themes.mjs';
import { renderLeaderboard, createLeaderboardsPage } from './ui/leaderboard.mjs';
import { renderAdmin, createOrganizerSession } from './ui/admin.mjs';
import { createMap } from './map/mapView.mjs';
import { createPlayerMapController } from './map/mapController.mjs';
import { createStoreDialog } from './ui/storeDialog.mjs';
import { createSupplierDialog } from './ui/supplierDialog.mjs';
import { selectTeamFinancials } from './ui/financials.mjs';
import { renderTeamProfile } from './ui/teamProfile.mjs';
import { createSidePanel, createSpectatorPanel, isSpectator } from './ui/sidePanel.mjs';

let state = initialState;
let api = null;
let mapView = null;
let mapController = null;
let storeDialog = null;
let supplierDialog = null;
let disconnectStream = null;
let pollTimer = null, renderTimer = null;
let sessionVersion = 0;
let gameStateRequestVersion = 0;
let currentMapId, mapLoadRequest = 0;
let supplierLinksRequestVersion = 0;
let validatedApiKey = null, sessionViewport = null, suspendedSession = null;
let sessionMode = null, localSession = false;
let selectedStoreId = null, details = new Map(), detailVersion = 0;
const detailsPending = new Map();
let workspace = null;
let activePage = 'play';
let financialOptions = { showPrices: false, product: null };

const $ = (id) => document.getElementById(id);
const localKeys = $('local-keys');
if (localKeys) {
  localKeys.hidden = !SHOW_LOCAL_KEYS;
}
const mapState = () => {
  // Chart history is not map data; avoid cloning it on every map redraw.
  const { leaderboardHistory, ratingHistory, auctionBidHistory, ...live } = state;
  return { ...live, teamFinancials: selectTeamFinancials(state), storeDetailsById: Object.fromEntries(details) };
};
const leaderboardsPage = createLeaderboardsPage($('leaderboards-page'));
const sidePanel = createSidePanel($('side'), $('session-grid'));
const organizerHost = createOrganizerSession(); $('session-grid').append(organizerHost);
const spectatorHost = document.createElement('section'); spectatorHost.className = 'card spectator-panel'; spectatorHost.hidden = true; $('side').append(spectatorHost);
const spectatorPanel = createSpectatorPanel(spectatorHost, store => {
  const marker = mapView?.getData().stores.find(marker => marker.name === store.name);
  if (!marker) return;
  mapController?.selectStore(marker.name); storeDialog?.open(marker);
});

function showPage(page) {
  if (sessionMode === 'admin') return;
  if (page === activePage) return;
  if ($('map-panel').classList.contains('map-expanded')) $('map-controls').querySelector('[data-map-action="expand"]').click();
  if ($('store-detail').open) $('store-detail').close();
  if ($('supplier-detail').open) $('supplier-detail').close();
  activePage = page; render();
  if (page === 'leaderboards') leaderboardsPage.focus();
}
$('page-play').addEventListener('click', () => showPage('play'));
$('page-leaderboards').addEventListener('click', () => showPage('leaderboards'));

function toast(msg) {
  const el = document.createElement('div');
  el.className = 'toast'; el.textContent = msg; document.body.appendChild(el);
  setTimeout(() => el.remove(), 3500);
}
// surface action errors (thrown by api.mjs) as a toast; the log already has detail
window.addEventListener('unhandledrejection', (e) => {
  const d = e.reason?.data; if (d?.error) toast(d.error); else if (e.reason?.status) toast('HTTP ' + e.reason.status);
});

function render() {
  const organizer = sessionMode === 'admin';
  $('console').classList.toggle('is-admin', organizer); organizerHost.hidden = !organizer;
  $('admin').hidden = !organizer && !localSession;
  $('log-panel').hidden = sessionMode !== 'player';
  $('page-play').textContent = organizer ? 'Controls' : 'Play';
  $('page-leaderboards').hidden = organizer;
  renderHeaderStatus($('session-status'), state);
  renderAdmin($('admin'), state, api, { requireSecret: organizer });
  if (organizer) {
    $('console').dataset.phase = state.phase.toLowerCase(); $('console').dataset.page = 'play';
    $('console').classList.remove('is-spectator');
    for (const id of ['map-panel', 'side', 'lobby', 'auction', 'auction-queue', 'player-controls', 'leaderboard', 'banner', 'leaderboards-page']) $(id).hidden = true;
    $('session-grid').hidden = false;
    $('page-play').setAttribute('aria-current', 'page'); $('page-leaderboards').removeAttribute('aria-current');
    return;
  }
  const selected = selectedOwnedStore(state, selectedStoreId);
  selectedStoreId = selected?.storeId ?? null;
  renderPhaseLayout({ console: $('console'), map: $('map-panel'), side: $('side'),
    lobby: $('lobby'), auction: $('auction'), queue: $('auction-queue'), playing: $('stores'), results: $('leaderboard') }, state);
  if (state.phase === 'LOBBY') renderTeamProfile($('lobby'), state, api, info => {
    dispatch({ type: 'me', data: info }); pollGameState();
  });
  const banner = $('banner'), bannerHost = state.phase === 'PLAYING' ? $('player-controls') : $('console');
  if (banner.parentElement !== bannerHost) {
    bannerHost.insertBefore(banner, state.phase === 'PLAYING' ? bannerHost.firstChild : $('session-grid'));
  }
  renderBanner($('banner'), state);
  renderAuction($('auction'), state, api);
  renderStores($('stores'), state, selectOwnedStore, selectedStoreId, details);
  workspace?.render(selectedStoreId, details.get(selectedStoreId) ?? {}, { loading: detailsPending.has(selectedStoreId) });
  renderLeaderboard($('leaderboard'), state);
  const spectator = isSpectator(state);
  $('console').classList.toggle('is-spectator', spectator);
  sidePanel.render(state); $('side').classList.toggle('is-spectator', spectator);
  spectatorHost.hidden = !spectator || !['AUCTION', 'PLAYING'].includes(state.phase);
  $('player-controls').hidden = spectator;
  if (spectator) { $('auction').hidden = true; $('auction-queue').hidden = true; spectatorPanel.render(state, details); }
  const viewingLeaderboards = activePage === 'leaderboards';
  $('console').dataset.page = activePage;
  $('session-grid').hidden = viewingLeaderboards; $('leaderboards-page').hidden = !viewingLeaderboards;
  banner.hidden = viewingLeaderboards || spectator;
  for (const [page, id] of [['play', 'page-play'], ['leaderboards', 'page-leaderboards']]) {
    if (activePage === page) $(id).setAttribute('aria-current', 'page'); else $(id).removeAttribute('aria-current');
  }
  if (viewingLeaderboards) leaderboardsPage.render(state);
  mapController?.render(mapState());
}
function selectOwnedStore(id) {
  const selected = ownedStores(state).find(st => st.storeId === id);
  if (!selected || state.phase !== 'PLAYING') return;
  selectedStoreId = id; mapController?.selectStore(selected.storeName);
  sidePanel.expand();
  render(); workspace?.focus(); refreshStoreDetails();
}
async function refreshStoreDetails(id = selectedStoreId, deferRender = false) {
  const knownStore = () => Object.values(state.storesByName).some(store => store.id === id);
  if (state.phase !== 'PLAYING' || id == null || detailsPending.has(id) || !knownStore()) return;
  const version = sessionVersion, request = detailVersion, pending = {};
  detailsPending.set(id, pending);
  try {
    const fetched = await api.store(id, { quiet: true });
    if (version !== sessionVersion || request !== detailVersion || state.phase !== 'PLAYING' || !knownStore()) return;
    details.set(id, fetched); if (!deferRender) render();
  } catch { /* Keep the last known prices; the next poll retries this store. */ }
  finally { if (detailsPending.get(id) === pending) detailsPending.delete(id); }
}
const themeControl = createThemeControl($('theme'), $('map-panel'), document.body, () => mapController?.render(mapState()));

function disposeSession() {
  sessionVersion++; mapLoadRequest++; detailVersion++; detailsPending.clear();
  validatedApiKey = null; sessionViewport = null; suspendedSession = null;
  sessionMode = null; localSession = false;
  const organizerDialog = $('admin').querySelector('dialog');
  if (organizerDialog?.open) organizerDialog.close();
  mapController?.destroy(); mapController = null; mapView = null;
  if ($('store-detail').open) $('store-detail').close();
  if ($('supplier-detail').open) $('supplier-detail').close();
  disconnectStream?.(); disconnectStream = null;
  clearInterval(pollTimer); clearInterval(renderTimer);
  pollTimer = null; renderTimer = null;
}
window.addEventListener('pagehide', event => {
  const suspended = event.persisted && validatedApiKey
    ? { apiKey: validatedApiKey, viewport: mapView?.getViewport() ?? sessionViewport } : null;
  disposeSession(); suspendedSession = suspended;
  $('connect').disabled = false;
});
window.addEventListener('pageshow', event => {
  if (!event.persisted || !suspendedSession) return;
  const suspended = suspendedSession; suspendedSession = null;
  connectSession(suspended.apiKey, suspended.viewport, true);
});
onLog((list) => renderLog($('log'), list));

function dispatch(ev) {
  const previousPhase = state.phase; state = reduce(state, ev);
  if (state.phase === 'LOBBY' && previousPhase !== 'LOBBY') { details.clear(); detailVersion++; detailsPending.clear(); selectedStoreId = null; workspace?.reset(); storeDialog?.reset(); supplierDialog?.reset(); }
  render();
}

function updateOrganizerStatus(status) {
  state = reduce(state, { type: 'game-state', data: { phase: status.phase, tick: status.tick, gameName: status.gameName ?? null } });
  state = reduce(state, { type: 'connection', data: 'connected' }); render();
}

async function pollGameState() {
  const version = sessionVersion, sessionApi = api;
  if (sessionMode === 'admin') {
    const request = ++gameStateRequestVersion;
    try {
      const status = await sessionApi.adminStatus(validatedApiKey, { quiet: true });
      if (version === sessionVersion && request === gameStateRequestVersion) updateOrganizerStatus(status);
    } catch { if (version === sessionVersion && request === gameStateRequestVersion) dispatch({ type: 'connection', data: 'disconnected' }); }
    return;
  }
  const requestedTick = state.tick;
  const stateRequest = ++gameStateRequestVersion;
  try {
    const snapshot = await sessionApi.gameState();
    if (version !== sessionVersion || stateRequest !== gameStateRequestVersion) return;
    if (Object.hasOwn(snapshot, 'mapId') && snapshot.mapId !== currentMapId) {
      const bundle = await sessionApi.gameMap();
      if (version !== sessionVersion || stateRequest !== gameStateRequestVersion || bundle.mapId !== snapshot.mapId) return;
      await loadPlayerMap(bundle, version);
      if (version !== sessionVersion || stateRequest !== gameStateRequestVersion) return;
    }
    // Retain a newer stream tick while recording the snapshot's exact financial window.
    const data = snapshot.phase === state.phase && snapshot.tick >= requestedTick && snapshot.tick < state.tick
      ? { ...snapshot, tick: state.tick } : snapshot;
    dispatch({ type: 'game-state', data });
  } catch { /* ignore */ }
  if (version !== sessionVersion) return;
  try {
    const info = await sessionApi.teamInfo();
    if (version !== sessionVersion) return;
    if (info) dispatch({ type: 'me', data: info });
  } catch { /* ignore */ }
  if (version === sessionVersion) {
    try { const suppliers = await sessionApi.suppliers({ quiet: true }); if (version === sessionVersion) dispatch({ type: 'suppliers', data: suppliers }); } catch {}
    if (version === sessionVersion && (isSpectator(state) || state.supplierAssociationsVisible) && state.phase === 'PLAYING') {
      const request = ++supplierLinksRequestVersion, round = detailVersion;
      const canApply = () => version === sessionVersion && request === supplierLinksRequestVersion && round === detailVersion
        && (isSpectator(state) || state.supplierAssociationsVisible) && state.phase === 'PLAYING';
      try {
        const links = await sessionApi.supplierLinks({ quiet: true });
        if (canApply()) dispatch({ type: 'supplier-links', data: links });
      } catch {
        if (canApply()) dispatch({ type: 'supplier-links', data: [] });
      }
    }
    if (version === sessionVersion) {
      await Promise.all(Object.values(state.storesByName).map(store => refreshStoreDetails(store.id, true)));
      if (version !== sessionVersion) return;
      render(); await storeDialog?.refresh();
    }
  }
}

async function loadPlayerMap(bundle, version, viewport) {
  const request = ++mapLoadRequest;
  const canvas = $('map');
  const loadedMap = await createMap(canvas, { data: bundle.data ?? undefined, financialOptions, fitStoresInitially: true,
    onFinancialOptionsChange: options => { financialOptions = options; }, onSupplierActivate: supplier => {
    if ($('store-detail').open) $('store-detail').close();
    mapView?.setFinancialHoverSuspended(true);
    mapView?.setInteraction({ selectedStoreName: null, selectedZoneName: null, hover: null });
    supplierDialog?.open(supplier);
  } });
  if (version !== sessionVersion || request !== mapLoadRequest) { loadedMap.destroy(); return; }
  mapController?.destroy();
  const sameMap = currentMapId === (bundle.mapId ?? null);
  if (!sameMap) {
    details.clear(); detailVersion++; detailsPending.clear(); selectedStoreId = null;
    workspace?.reset(); storeDialog?.reset(); supplierDialog?.reset();
    state = { ...state, storesByName: {}, zonesByName: {}, storeOrder: [], ratingHistory: [], storeRevenueHistory: {} };
  }
  currentMapId = bundle.mapId ?? null;
  mapView = loadedMap;
  dispatch({ type: 'map-metadata', data: { stores: loadedMap.getData().stores } });
  if (viewport && sameMap) mapView.setViewport(viewport);
  storeDialog ??= createStoreDialog($('store-detail'), () => state, {
    store: (...args) => api.store(...args), setPrice: (...args) => api.setPrice(...args), cancelContract: (...args) => api.cancelContract(...args),
  }, { onManage: selectOwnedStore, onChange: () => pollGameState() });
  supplierDialog ??= createSupplierDialog($('supplier-detail'), () => state, { signContract: (...args) => api.signContract(...args) }, { onChange: () => pollGameState() });
  mapController = createPlayerMapController({ canvas, container: $('map-panel'),
    controlsContainer: $('map-controls'), renderer: mapView, storeDialog,
    dialogElement: $('store-detail'), supplierDialog, supplierDialogElement: $('supplier-detail'), obscuredElements: [$('side'), $('log-panel'), $('banner'), $('session-status')] });
  themeControl.setStoryTheme(mapView.storyTheme);
}

async function start(apiKey, viewport, restoring = false) {
  disposeSession();
  const version = sessionVersion;
  if (!restoring) { currentMapId = undefined; state = { ...initialState }; activePage = 'play'; selectedStoreId = null; details.clear(); workspace?.reset(); storeDialog?.reset(); supplierDialog?.reset(); }
  // A cached-page return reuses an already validated key. Retain it across
  // another departure while revalidation is pending; failure clears it.
  if (restoring) validatedApiKey = apiKey;
  sessionViewport = viewport ?? null;
  api = makeApi(apiKey);
  let me, organizerStatus;
  try { me = await api.me(); }
  catch (error) {
    if (version !== sessionVersion) return;
    if (![401, 403, 404].includes(error.status)) throw error;
    try { organizerStatus = await api.adminStatus(apiKey, { quiet: true }); }
    catch (adminError) {
      if ([401, 403].includes(adminError.status)) { if (restoring) throw error; throw new Error('Invalid team API key or admin secret.'); }
      throw adminError;
    }
  }
  if (version !== sessionVersion) return;
  validatedApiKey = apiKey;
  if (organizerStatus) {
    sessionMode = 'admin'; activePage = 'play';
    $('login').hidden = true; $('console').hidden = false;
    updateOrganizerStatus(organizerStatus);
    pollTimer = setInterval(pollGameState, 2000);
    return;
  }
  sessionMode = isSpectator({ team: me.teamName ?? me.name }) ? 'spectator' : 'player';
  localSession = await api.localMode();
  if (version !== sessionVersion) return;
  workspace ??= createManagementWorkspace($('management'), () => state, {
    setPrice: (...args) => api.setPrice(...args), signContract: (...args) => api.signContract(...args), cancelContract: (...args) => api.cancelContract(...args),
  }, { onChange: () => pollGameState() });
  dispatch({ type: 'me', data: me });
  $('login').hidden = true; $('console').hidden = false;
  const bundle = await api.gameMap();
  if (version !== sessionVersion) return;
  await loadPlayerMap(bundle, version, viewport);
  if (version !== sessionVersion) return;
  disconnectStream = connect(apiKey, event => {
    if (version !== sessionVersion) return;
    if (event.type === 'tick' && event.data?.phase && event.data.phase !== state.phase) gameStateRequestVersion++;
    dispatch(event);
  }, status => {
    if (version !== sessionVersion) return;
    dispatch({ type: 'connection', data: status }); if (status === 'connected') pollGameState();
  });
  await pollGameState();
  if (version !== sessionVersion) return;
  pollTimer = setInterval(pollGameState, 2000);     // keep owner/rating fresh across phases
  try { const data = await api.suppliers(); if (version === sessionVersion) dispatch({ type: 'suppliers', data }); } catch {}
  if (version !== sessionVersion) return;
  renderTimer = setInterval(render, 1000);          // tick the auction countdown display
}

async function connectSession(key, viewport, restoring = false) {
  $('loginErr').textContent = '';
  const pending = start(key, viewport, restoring), version = sessionVersion;
  $('connect').disabled = true;
  try { await pending; }
  catch (e) {
    if (version !== sessionVersion) return;
    disposeSession();
    $('login').hidden = false; $('console').hidden = true;
    $('loginErr').textContent = e?.data?.error || e?.message || 'Could not connect — check the key.';
    $('connect').disabled = false;
  } finally { if (version === sessionVersion) $('connect').disabled = false; }
}

$('connect').addEventListener('click', () => {
  const key = $('apiKey').value.trim();
  $('loginErr').textContent = '';
  if (!key) { $('loginErr').textContent = 'Enter a team API key or admin secret.'; return; }
  connectSession(key);
});
