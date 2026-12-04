'use strict';

let resultGames = [];
let selectedGameId = null;
let listRequest = null;
let detailRequest = null;
const numberFormat = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function number(value) { return value == null ? '—' : numberFormat.format(value); }
function date(value) { return value ? new Date(value).toLocaleString() : '—'; }
function gameName(game) { return game.gameName || 'Game #' + game.gameId; }

function statusBadge(status) {
  const badge = element('span', status, 'status');
  if (['DRAFT', 'CREATED', 'AUCTION', 'PLAYING', 'FINISHED', 'CANCELLED'].includes(status))
    badge.classList.add('status-' + status.toLowerCase());
  return badge;
}

function detailMessage(message, error = false) {
  const panel = element('div', undefined, 'panel');
  const text = element('p', message, error ? 'error' : undefined);
  text.setAttribute('role', 'status');
  panel.append(text);
  document.getElementById('result-detail').replaceChildren(panel);
}

async function resultRequest(path, signal) {
  const response = await fetch(path, {
    signal, cache: 'no-store', credentials: 'omit', mode: 'same-origin', redirect: 'error',
    headers: { 'X-Admin-Secret': getSecret() }
  });
  if (response.status === 401 || response.status === 403) {
    listRequest?.abort();
    detailRequest?.abort();
    sessionStorage.removeItem(STORAGE_KEY);
    resultGames = [];
    selectedGameId = null;
    document.getElementById('games-list').replaceChildren();
    detailMessage('Select a game to view its results.');
    document.getElementById('secret-input').value = '';
    document.getElementById('app').classList.add('hidden');
    document.getElementById('login-gate').classList.remove('hidden');
    document.getElementById('login-error').classList.remove('hidden');
    throw new Error('Session expired. Unlock to view results.');
  }
  const body = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(body.error || body.message || 'Request failed (' + response.status + '). Please try again.');
  return body;
}

function renderGameList() {
  const query = document.getElementById('game-search').value.trim().toLowerCase();
  const visible = resultGames.filter(game => [gameName(game), game.mapName, game.status, game.gameId].join(' ').toLowerCase().includes(query));
  const list = document.getElementById('games-list');
  list.replaceChildren();
  document.getElementById('game-count').textContent = '(' + resultGames.length + ')';
  const message = document.getElementById('games-message');
  message.className = 'help';
  message.textContent = resultGames.length === 0 ? 'No games yet. Create a game in Game Management.'
    : visible.length === 0 ? 'No games match your search.' : 'Showing ' + visible.length + ' of ' + resultGames.length + ' games.';
  for (const game of visible) {
    const item = element('li');
    const button = element('button', undefined, 'game-option');
    button.type = 'button';
    button.dataset.gameId = String(game.gameId);
    button.setAttribute('aria-pressed', String(game.gameId === selectedGameId));
    button.setAttribute('aria-controls', 'result-detail');
    const heading = element('span', undefined, 'game-option-title');
    heading.append(element('span', gameName(game), 'game-name'), statusBadge(game.status));
    button.append(heading, element('span', '#' + game.gameId + ' · ' + (game.mapName || 'No map'), 'game-meta'),
      element('span', date(game.createdAt), 'game-meta'));
    button.addEventListener('click', () => selectGame(game.gameId));
    item.append(button);
    list.append(item);
  }
}

async function loadGames() {
  listRequest?.abort();
  detailRequest?.abort();
  const request = new AbortController();
  listRequest = request;
  const button = document.getElementById('refresh-games');
  button.disabled = true;
  document.getElementById('games-message').textContent = 'Loading games…';
  document.getElementById('games-message').className = 'help';
  try {
    const games = await resultRequest('/admin/games', request.signal);
    if (listRequest !== request || request.signal.aborted) return;
    resultGames = games;
    if (!games.some(game => game.gameId === selectedGameId))
      selectedGameId = games.find(game => game.status === 'FINISHED' || game.status === 'CANCELLED')?.gameId ?? games[0]?.gameId ?? null;
    renderGameList();
    if (selectedGameId !== null) await selectGame(selectedGameId);
    else detailMessage('No games yet. Results will appear here after a game is played.');
  } catch (error) {
    if (error.name === 'AbortError' || listRequest !== request || request.signal.aborted) return;
    document.getElementById('games-message').textContent = error.message;
    document.getElementById('games-message').className = 'error';
    detailMessage('Could not refresh results. Use Refresh to try again.', true);
  } finally {
    if (listRequest === request) button.disabled = false;
  }
}

async function selectGame(gameId) {
  selectedGameId = gameId;
  // Keep existing buttons in place so keyboard focus stays on the selected game.
  document.querySelectorAll('.game-option').forEach(button =>
    button.setAttribute('aria-pressed', String(Number(button.dataset.gameId) === gameId)));
  detailRequest?.abort();
  const request = new AbortController();
  detailRequest = request;
  const detail = document.getElementById('result-detail');
  detail.setAttribute('aria-busy', 'true');
  detailMessage('Loading results…');
  try {
    const result = await resultRequest('/admin/game/' + encodeURIComponent(gameId) + '/results', request.signal);
    if (detailRequest !== request || request.signal.aborted) return;
    const index = resultGames.findIndex(game => game.gameId === gameId);
    if (index >= 0) {
      resultGames[index] = result.game;
      const button = [...document.querySelectorAll('.game-option')].find(b => b.getAttribute('aria-pressed') === 'true');
      button?.querySelector('.status')?.replaceWith(statusBadge(result.game.status));
    }
    renderResults(result);
  } catch (error) {
    if (error.name !== 'AbortError' && detailRequest === request && !request.signal.aborted) detailMessage(error.message, true);
  } finally {
    if (detailRequest === request) detail.setAttribute('aria-busy', 'false');
  }
}

function table(headers, rows, className) {
  const scroll = element('div', undefined, 'table-scroll');
  const grid = element('table', undefined, className);
  const head = element('thead');
  const heading = element('tr');
  for (const title of headers) { const th = element('th', title); th.scope = 'col'; heading.append(th); }
  head.append(heading);
  const body = element('tbody');
  for (const values of rows) {
    const row = element('tr');
    for (const value of values) row.append(element('td', value));
    body.append(row);
  }
  grid.append(head, body); scroll.append(grid);
  return scroll;
}

function settingsPanel(game) {
  const settings = [
    ['Starting balance', 'startingBalance'], ['Tick interval (ms)', 'tickIntervalMs'], ['Playing ticks', 'playingTicks'],
    ['Auction round duration (seconds)', 'auctionRoundDurationSeconds'], ['Auction polling interval (ms)', 'auctionPollIntervalMs'],
    ['Bid cooldown (ms)', 'auctionBidCooldownMs'], ['Maximum outposts per house', 'auctionMaxStoresPerTeam'],
    ['Minimum bid', 'auctionMinBid'], ['Maximum bid', 'auctionMaxBid'],
    ['Contract cancellation penalty (%)', 'contractCancelPenaltyPercent'], ['Maximum contract duration fraction', 'maxContractDurationFraction'],
    ['Initial rating', 'initialRating'], ['Minimum rating', 'minRating'], ['Maximum rating', 'maxRating'],
    ['Demand per customer', 'demandPerCustomer'], ['Fulfillment target', 'fulfillmentTarget'],
    ['Fulfillment reward scale', 'fulfillmentRewardScale'], ['Stockout penalty scale', 'stockoutPenaltyScale'],
    ['Rating change scale', 'ratingDeltaScale'], ['Demand elasticity', 'demandElasticityK'],
    ['Public outpost visibility', 'publicStoreVisibility'], ['Queued demand visibility', 'exposeQueuedDemand'],
    ['Spectator price visibility', 'spectatorPriceVisibility'], ['Player outpost revenue visibility', 'playerStoreRevenueVisibility'],
    ['Player revenue summary visibility', 'playerStoreRevenueSummaryVisibility'],
    ['Player drill associations visibility', 'playerSupplierAssociationsVisibility']
  ];
  const panel = element('details', undefined, 'panel');
  panel.append(element('summary', 'Game settings'), table(['Setting', 'Value'], settings.map(([label, key]) =>
    [label, typeof game[key] === 'boolean' ? (game[key] ? 'Yes' : 'No') : game[key] == null ? '—' : String(game[key])]), 'settings'));
  return panel;
}

function storePanel(stores) {
  const panel = element('details', undefined, 'panel');
  panel.append(element('summary', 'Outposts (' + stores.length + ')'));
  if (!stores.length) panel.append(element('p', 'No outposts in this game.'));
  for (const store of stores) {
    const details = element('details', undefined, 'store-result');
    const summary = element('summary', store.storeName + ' · #' + store.storeId);
    summary.append(element('span', (store.ownerTeamId == null ? 'Unowned' : store.ownerTeamName || 'House #' + store.ownerTeamId)
      + ' · Rating ' + number(store.rating), 'store-summary-meta'));
    details.append(summary);
    const products = new Map();
    for (const item of [...store.inventory, ...store.prices]) {
      const key = JSON.stringify([item.productCategory, item.qualityTier]);
      products.set(key, { ...products.get(key), ...item });
    }
    if (products.size) details.append(table(['Product', 'Quality', 'Stock quantity', 'Selling price'],
      [...products.values()].sort((a, b) => a.productCategory.localeCompare(b.productCategory) || a.qualityTier.localeCompare(b.qualityTier))
        .map(item => [item.productCategory, item.qualityTier, number(item.quantity), number(item.price)]), 'products'));
    else details.append(element('p', 'No saved stock or prices for this outpost.'));
    panel.append(details);
  }
  return panel;
}

function renderResults(result) {
  const game = result.game;
  const detail = document.getElementById('result-detail');
  const metadata = element('div', undefined, 'panel');
  const heading = element('div', undefined, 'result-heading');
  heading.append(element('h2', gameName(game)), statusBadge(game.status));
  const facts = element('dl', undefined, 'game-facts');
  for (const [label, value] of [['Game / Map', '#' + game.gameId + ' · ' + (game.mapName || 'No map')],
    ['Tick', number(game.currentTick) + ' / ' + number(game.playingTicks)], ['Houses', number(game.participatingTeams.length)],
    ['Created', date(game.createdAt)], ['Started', date(game.startedAt)], [game.status === 'CANCELLED' ? 'Cancelled' : 'Finished', date(game.finishedAt)]]) {
    const fact = element('div'); fact.append(element('dt', label), element('dd', value)); facts.append(fact);
  }
  metadata.append(heading, facts);
  detail.replaceChildren(metadata);
  if (!result.resultsAvailable) {
    const empty = element('div', undefined, 'panel empty-results');
    empty.append(element('h2', 'No saved results'), element('p', 'Results are saved when a running game finishes or is cancelled.'));
    if (['AUCTION', 'PLAYING'].includes(game.status)) {
      const link = element('a', 'View the current game in Lobby & Controls'); link.href = 'lobby.html'; empty.append(link);
    }
    detail.append(empty, settingsPanel(game));
    return;
  }
  const standings = element('div', undefined, 'panel');
  standings.append(element('h2', game.status === 'CANCELLED' ? 'Standings at cancellation' : 'Final standings'),
    element('p', 'Score = balance + inventory value + contract refund value. Revenue is already included in the balance.', 'help'),
    table(['Rank', 'House', 'Score', 'Balance', 'Revenue', 'Inventory value', 'Contract refund value', 'Outposts'],
      result.standings.map(team => [number(team.rank), team.teamName, number(team.finalScore), number(team.balance),
        number(team.totalRevenue), number(team.inventoryValue), number(team.contractRefundValue), number(team.ownedStores)]), 'standings'));
  const suppliers = element('details', undefined, 'panel');
  suppliers.append(element('summary', 'Drills (' + result.suppliers.length + ')'));
  if (result.suppliers.length) suppliers.append(table(['Drill', 'Product', 'Quality', 'Capacity per tick', 'Used capacity'],
    result.suppliers.map(supplier => [supplier.supplierName, supplier.productCategory, supplier.qualityTier,
      number(supplier.capacityPerTick), number(supplier.usedCapacity)]), 'suppliers'));
  else suppliers.append(element('p', 'No drills in this game.'));
  detail.append(standings, storePanel(result.stores), suppliers, settingsPanel(game));
}

function onLogin() { loadGames(); }
document.getElementById('login-button').addEventListener('click', () => submitLogin());
document.getElementById('refresh-games').addEventListener('click', loadGames);
document.getElementById('game-search').addEventListener('input', renderGameList);
