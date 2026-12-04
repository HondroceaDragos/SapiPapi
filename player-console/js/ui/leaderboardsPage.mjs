import { worldLabel } from '../../../map-renderer/story.mjs';
import { node, helpPin } from './dom.mjs';
import { money, teamLabel } from './viewState.mjs';
import { rankedEntries, appendClassification, classificationSeparator } from './leaderboardStatus.mjs';
import { getTeamColor } from '../../../map-renderer/theme.mjs';

const metrics = { score: 'Net worth', balance: 'Cash', totalRevenue: 'Sales revenue' };
const teamColor = (team, state) => getTeamColor(team, { state, cssLightness: 'var(--chart-lightness, 65%)' });
function domain(values) {
  let min = 0, max = 0;
  for (const value of values) {
    if (Number.isFinite(value)) { min = Math.min(min, value); max = Math.max(max, value); }
  }
  return { min, max: max === min ? min + 1 : max };
}
function svgNode(tag, attrs = {}, text) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value);
  if (text != null) el.textContent = text;
  return el;
}
function compactMoney(value) {
  return new Intl.NumberFormat('en', { style: 'currency', currency: 'USD', notation: 'compact', maximumFractionDigits: 1 }).format(value);
}
function renderComparison(host, state, metric, orientation) {
  const vertical = orientation === 'vertical';
  host.setAttribute('data-orientation', orientation);
  host.setAttribute('role', 'group');
  host.setAttribute('aria-label', metrics[metric] + ' by house, ' + orientation + ' bars');
  const board = state.leaderboard;
  if (!board.length) { host.replaceChildren(node('p', 'chart-empty muted', 'Waiting for standings from the server.')); return; }
  const { min, max } = domain(board.map(e => e[metric]));
  const position = value => (value - min) / (max - min) * 100;
  host.replaceChildren(...board.map(entry => {
    const row = node('div', 'comparison-row'); row.setAttribute('data-comparison-team', entry.teamName);
    row.style.color = teamColor(entry.teamName, state);
    const name = node('span', 'comparison-team', teamLabel(state, entry.teamName) + (entry.teamName === state.team ? ' · You' : ''));
    const rail = node('div', 'comparison-rail'); rail.setAttribute('aria-hidden', 'true');
    const zero = node('span', 'comparison-zero'); zero.style[vertical ? 'bottom' : 'left'] = position(0) + '%'; rail.append(zero);
    if (Number.isFinite(entry[metric])) {
      const fill = node('span', 'comparison-fill');
      fill.style[vertical ? 'bottom' : 'left'] = position(Math.min(0, entry[metric])) + '%';
      fill.style[vertical ? 'height' : 'width'] = Math.abs(position(entry[metric]) - position(0)) + '%';
      rail.append(fill);
    }
    const value = node('strong', 'comparison-value', money(entry[metric]));
    row.append(name, rail, value); return row;
  }));
}
function renderTrend(host, legend, note, state, metric, { label = metrics[metric], format = money, axis = compactMoney, range, nameLabel = name => teamLabel(state, name) } = {}) {
  const history = state.leaderboardHistory ?? [];
  note.textContent = history.length ? 'Observed ticks ' + history[0].tick + '–' + history.at(-1).tick + '. History begins when you connect; missed ticks are not backfilled.'
    : 'History begins when you connect. Trends become available during play.';
  legend.replaceChildren();
  if (history.length < 2) {
    host.replaceChildren(node('p', 'chart-empty muted', history.length ? 'Waiting for another observed tick to draw a trend.' : 'Waiting for playing ticks to draw trends.'));
    return;
  }
  const teams = [...new Set([...state.leaderboard, ...history.flatMap(sample => sample.leaderboard)].map(e => e.teamName))];
  const { min, max } = range ?? domain(history.flatMap(sample => sample.leaderboard.map(e => e[metric])));
  const start = history[0].tick, end = history.at(-1).tick;
  const width = Math.max(320, Math.min(760, host.clientWidth || 760)), right = width - 24;
  const x = tick => 62 + (tick - start) / (end - start) * (right - 62);
  const y = value => 252 - (value - min) / (max - min) * 230;
  const svg = svgNode('svg', { viewBox: '0 0 ' + width + ' 290', role: 'img', 'aria-label': label + ' over observed ticks ' + start + '–' + end });
  svg.append(svgNode('title', {}, label + ' over time'));
  for (let step = 0; step <= 4; step++) {
    const value = min + (max - min) * step / 4;
    svg.append(svgNode('line', { x1: 62, x2: right, y1: y(value), y2: y(value), class: 'chart-grid' }),
      svgNode('text', { x: 52, y: y(value) + 4, 'text-anchor': 'end', class: 'chart-axis' }, axis(value)));
  }
  for (const tick of [...new Set([start, Math.round((start + end) / 2), end])]) {
    svg.append(svgNode('text', { x: x(tick), y: 274, 'text-anchor': 'middle', class: 'chart-axis' }, 'Tick ' + tick));
  }
  // Draw the player's team last so its line stays visible where teams overlap.
  for (const team of [...teams.filter(name => name !== state.team), ...teams.filter(name => name === state.team)]) {
    const color = teamColor(team, state);
    let path = '', connected = false, lastPoint = null;
    for (const sample of history) {
      const value = sample.leaderboard.find(e => e.teamName === team)?.[metric];
      if (!Number.isFinite(value)) { connected = false; continue; }
      const point = [x(sample.tick), y(value)];
      path += (connected ? 'L' : 'M') + point.map(n => n.toFixed(2)).join(',') + ' ';
      connected = true; lastPoint = { point, tick: sample.tick, value };
    }
    if (!lastPoint) continue;
    const line = svgNode('path', { d: path.trim(), class: 'trend-line' + (team === state.team ? ' is-own' : ''), stroke: color, 'data-trend-team': team });
    line.append(svgNode('title', {}, nameLabel(team) + ' · ' + label + ' ' + format(lastPoint.value) + ' at tick ' + lastPoint.tick));
    const dot = svgNode('circle', { cx: lastPoint.point[0], cy: lastPoint.point[1], r: 3, fill: color });
    svg.append(line, dot);
    const item = node('span', 'chart-legend-team'), swatch = node('span', 'chart-swatch'); swatch.style.backgroundColor = color;
    item.append(swatch, node('span', '', nameLabel(team) + (team === state.team ? ' · You' : ''))); legend.append(item);
  }
  host.replaceChildren(svg);
}

function createRatingCharts() {
  const current = node('section', 'card chart-card'), currentHeader = node('div', 'chart-toolbar');
  const team = node('select'); team.setAttribute('data-rating-team', ''); team.setAttribute('aria-label', 'Filter rating charts by house');
  currentHeader.append(node('h2', '', 'Outpost ratings'), team);
  const storesHost = node('div', 'comparison-chart store-ratings-chart'); storesHost.setAttribute('data-store-ratings', '');
  current.append(currentHeader, storesHost);
  const evolution = node('section', 'card chart-card'), evolutionHeader = node('div', 'chart-toolbar');
  const mode = node('select'); mode.setAttribute('data-rating-mode', ''); mode.setAttribute('aria-label', 'Rating evolution series');
  for (const [value, label] of [['teams', 'House averages'], ['stores', 'Individual outposts']]) { const option = node('option', '', label); option.value = value; mode.append(option); }
  mode.value = 'teams';
  const help = helpPin('Rating evolution help', 'Ratings over observed ticks. House averages use only outposts with reported ratings. History starts when you connect.');
  const note = help.querySelector('[role="tooltip"]');
  evolutionHeader.append(node('h2', '', 'Rating evolution'), mode, help);
  const trend = node('div', 'trend-chart'); trend.setAttribute('data-rating-evolution', '');
  const legend = node('div', 'chart-legend'); evolution.append(evolutionHeader, trend, legend);
  let latest, signature, previousWidth;
  const update = () => {
    if (!latest) return;
    const selected = team.value || 'all';
    const stores = Object.entries(latest.storesByName).filter(([, store]) => selected === 'all' || store.owner === selected);
    storesHost.replaceChildren(...stores.map(([name, store]) => {
      const row = node('div', 'comparison-row'); row.setAttribute('data-rating-store', name);
      row.style.color = teamColor(store.owner ?? name, latest);
      const rail = node('div', 'comparison-rail'); rail.setAttribute('aria-hidden', 'true');
      if (Number.isFinite(store.rating)) {
        const fill = node('span', 'comparison-fill'); fill.style.left = '0%'; fill.style.width = Math.max(0, Math.min(5, store.rating)) / 5 * 100 + '%'; rail.append(fill);
      }
      const label = node('span', 'comparison-team', worldLabel(name)); label.title = store.owner ? teamLabel(latest, store.owner) : 'Unowned';
      row.append(label, rail, node('strong', 'comparison-value', Number.isFinite(store.rating) ? store.rating.toFixed(2) + ' / 5' : 'Unavailable')); return row;
    }));
    if (!stores.length) storesHost.append(node('p', 'muted chart-empty', 'No outposts to display.'));
    const history = (latest.ratingHistory ?? []).map(sample => {
      const groups = new Map();
      for (const store of sample.stores) {
        if (selected !== 'all' && store.owner !== selected) continue;
        const name = mode.value === 'stores' ? store.name : store.owner;
        if (!name) continue;
        if (!groups.has(name)) groups.set(name, []);
        if (Number.isFinite(store.rating)) groups.get(name).push(store.rating);
      }
      return { tick: sample.tick, leaderboard: [...groups].map(([teamName, values]) => ({ teamName, rating: values.length ? values.reduce((sum, value) => sum + value, 0) / values.length : null })) };
    });
    renderTrend(trend, legend, note, { ...latest, team: mode.value === 'stores' ? null : latest.team, teamDisplayNames: mode.value === 'stores' ? {} : latest.teamDisplayNames, leaderboard: [], leaderboardHistory: history }, 'rating',
      { nameLabel: name => mode.value === 'stores' ? worldLabel(name) : teamLabel(latest, name), label: mode.value === 'stores' ? 'Outpost rating' : 'Average outpost rating by house', format: value => value.toFixed(2) + ' / 5', axis: value => value.toFixed(1), range: { min: 0, max: 5 } });
    note.textContent = 'Reported ratings, 0–5. ' + note.textContent;
  };
  team.addEventListener('change', update); mode.addEventListener('change', update);
  return { cards: [current, evolution], render(state) {
    const changed = latest?.storesByName !== state.storesByName || latest?.ratingHistory !== state.ratingHistory || latest?.teamDisplayNames !== state.teamDisplayNames || latest?.team !== state.team || latest?.leaderboard !== state.leaderboard || latest?.tick !== state.tick;
    latest = state;
    const names = [...new Set([...state.leaderboard.map(entry => entry.teamName), ...Object.values(state.storesByName).map(store => store.owner)].filter(name => name && name.toLowerCase() !== 'spectator'))];
    const nextSignature = JSON.stringify(names.map(name => [name, teamLabel(state, name)]));
    if (signature !== nextSignature) {
      const selected = team.value || 'all', all = node('option', '', 'All houses'); all.value = 'all';
      team.replaceChildren(all, ...names.map(name => { const option = node('option', '', teamLabel(state, name)); option.value = name; return option; }));
      team.value = names.includes(selected) ? selected : 'all'; signature = nextSignature;
    }
    if (changed || previousWidth !== trend.clientWidth) update();
    previousWidth = trend.clientWidth;
  } };
}

export function createLeaderboardsPage(host) {
  const heading = node('header', 'leaderboards-heading'), context = node('p', 'muted small');
  const title = node('h1', '', 'Leaderboards'); title.id = 'leaderboards-title'; title.tabIndex = -1;
  heading.append(node('span', 'eyebrow', 'House performance'), title, context);
  const standings = node('section', 'card standings-card'), table = node('table'), head = node('thead'), headRow = node('tr'), body = node('tbody');
  table.setAttribute('aria-label', 'House standings');
  let standingsSort = 'rank', standingsDirection = 'ascending';
  const standingsHeaders = [];
  for (const [key, label] of [['rank', 'Rank'], ['team', 'House'], ['balance', 'Cash'], ['stores', 'Outposts'], ['rating', 'Avg. rating'], ['totalRevenue', 'Sales revenue'], ['score', 'Net worth']]) {
    const th = node('th'); th.setAttribute('scope', 'col');
    const control = node('button', 'standings-sort'), indicator = node('span', 'standings-sort-indicator');
    control.type = 'button'; control.setAttribute('data-standings-sort', key); control.setAttribute('aria-label', 'Sort by ' + label);
    indicator.setAttribute('aria-hidden', 'true'); control.append(node('span', '', label), indicator);
    control.addEventListener('click', () => {
      standingsDirection = standingsSort === key ? standingsDirection === 'ascending' ? 'descending' : 'ascending'
        : ['rank', 'team'].includes(key) ? 'ascending' : 'descending';
      standingsSort = key; updateStandings();
    });
    standingsHeaders.push({ key, th, indicator }); th.append(control); headRow.append(th);
  }
  head.append(headRow); table.append(head, body);
  const scroll = node('div', 'table-scroll'); scroll.append(table);
  const empty = node('p', 'muted', 'Waiting for standings from the server.');
  const standingsHeading = node('div', 'chart-toolbar');
  standingsHeading.append(node('h2', '', 'House standings'), helpPin('Standings help', [
    ['Ranking', 'Rank follows the server’s Net worth score, with the highest score ranked first.'],
    ['Net worth', 'Your ranking score: current cash + spice in storage + the current cancellation refund of each active or queued supply contract. Inventory uses the cheapest listed drill price for the same product and quality. Refunds account for remaining deliveries and the configured cancellation penalty.'],
    ['Sales revenue', 'Cumulative customer sales across your house’s outposts: units sold × selling price, added over all ticks. This is revenue before subtracting costs.'],
    ['House colors', 'Chart colors identify houses. Demo houses use a fixed palette; other houses get a consistent color derived from their internal team name.'],
  ]));
  standings.append(standingsHeading, scroll, empty);
  const charts = node('div', 'leaderboard-charts'), comparison = node('section', 'card chart-card'), comparisonBody = node('div', 'comparison-chart');
  const comparisonTitle = node('h2', '', 'Net worth by house'), comparisonControls = node('div', 'comparison-controls'), comparisonSelector = node('select');
  comparisonSelector.setAttribute('data-comparison-metric', ''); comparisonSelector.setAttribute('aria-label', 'House comparison metric');
  for (const [value, label] of Object.entries(metrics)) { const option = node('option', '', label); option.value = value; comparisonSelector.append(option); }
  comparisonSelector.value = 'score';
  const comparisonMetricLabel = node('label', 'comparison-metric'); comparisonMetricLabel.append(node('span', 'small muted', 'Metric'), comparisonSelector);
  const viewSwitch = node('div', 'chart-view-switch'), orientationButtons = [];
  viewSwitch.setAttribute('role', 'group'); viewSwitch.setAttribute('aria-label', 'House comparison orientation');
  let comparisonOrientation = 'horizontal';
  for (const [value, label] of [['horizontal', 'Horizontal'], ['vertical', 'Vertical']]) {
    const control = node('button', '', label); control.type = 'button';
    control.setAttribute('data-comparison-orientation', value); control.setAttribute('aria-pressed', String(value === comparisonOrientation));
    control.addEventListener('click', () => { comparisonOrientation = value; updateComparison(); });
    orientationButtons.push(control); viewSwitch.append(control);
  }
  comparisonControls.append(comparisonMetricLabel, viewSwitch);
  comparison.append(node('span', 'eyebrow', 'Current snapshot'), comparisonTitle, comparisonControls, comparisonBody);
  const trend = node('section', 'card chart-card'), toolbar = node('div', 'chart-toolbar'), selector = node('select');
  selector.setAttribute('data-trend-metric', ''); selector.setAttribute('aria-label', 'Trend metric');
  for (const [value, label] of Object.entries(metrics)) { const option = node('option', '', label); option.value = value; selector.append(option); }
  selector.value = 'score';
  const metricLabel = node('label', 'trend-metric'); metricLabel.append(node('span', 'small muted', 'Metric'), selector);
  toolbar.append(node('h2', '', 'Performance over time'), metricLabel);
  const trendHelp = helpPin('Performance history help', ''), note = trendHelp.querySelector('[role="tooltip"]'); toolbar.append(trendHelp);
  const trendBody = node('div', 'trend-chart'), legend = node('div', 'chart-legend');
  trend.append(node('span', 'eyebrow', 'Observed history'), toolbar, trendBody, legend);
  const ratingCharts = createRatingCharts();
  charts.append(comparison, trend, ...ratingCharts.cards); host.replaceChildren(heading, standings, charts);
  let latest = null, previousBoard, previousStores, previousNames, previousHistory, previousTeam, previousMetric, previousChartWidth;
  const updateStandings = () => {
    for (const { key, th, indicator } of standingsHeaders) {
      const active = key === standingsSort;
      th.setAttribute('aria-sort', active ? standingsDirection : 'none');
      indicator.textContent = active ? standingsDirection === 'ascending' ? '↑' : '↓' : '↕';
    }
    if (!latest) return;
    empty.hidden = !!latest.leaderboard.length; scroll.hidden = !latest.leaderboard.length;
    const entries = rankedEntries(latest.leaderboard).map(entry => {
      const stores = Object.values(latest.storesByName).filter(store => store.owner === entry.teamName);
      const ratings = stores.map(store => store.rating).filter(Number.isFinite);
      return { ...entry, team: teamLabel(latest, entry.teamName), stores: stores.length,
        rating: ratings.length ? ratings.reduce((a, b) => a + b, 0) / ratings.length : null };
    });
    entries.sort((a, b) => {
      const group = Number(a.rank == null) - Number(b.rank == null);
      if (group) return group;
      const left = standingsSort === 'team' ? a.teamName : a[standingsSort];
      const right = standingsSort === 'team' ? b.teamName : b[standingsSort];
      if (standingsSort !== 'team') {
        if (!Number.isFinite(left)) return Number.isFinite(right) ? 1 : a.order - b.order;
        if (!Number.isFinite(right)) return -1;
      }
      const order = standingsSort === 'team' ? left.localeCompare(right, 'en', { sensitivity: 'base' }) : left - right;
      return (standingsDirection === 'ascending' ? order : -order) || a.order - b.order;
    });
    const rows = [];
    let separated = false;
    for (const entry of entries) {
      if (entry.rank == null && !separated) { rows.push(classificationSeparator(7)); separated = true; }
      const row = node('tr', entry.teamName === latest.team ? 'mine' : '');
      for (const value of [entry.rank ?? '—', entry.team + (entry.teamName === latest.team ? ' · You' : ''), money(entry.balance), entry.stores,
        entry.rating == null ? 'Unavailable' : entry.rating.toFixed(2), money(entry.totalRevenue), money(entry.score)]) row.append(node('td', '', value));
      appendClassification(row.children[1], entry); rows.push(row);
    }
    body.replaceChildren(...rows);
  };
  updateStandings();
  const updateComparison = () => {
    comparisonTitle.textContent = metrics[comparisonSelector.value] + ' by house';
    for (const control of orientationButtons) control.setAttribute('aria-pressed', String(control.getAttribute('data-comparison-orientation') === comparisonOrientation));
    if (latest) renderComparison(comparisonBody, latest, comparisonSelector.value, comparisonOrientation);
  };
  comparisonSelector.addEventListener('change', updateComparison);
  const updateTrend = () => { if (latest) renderTrend(trendBody, legend, note, latest, selector.value); };
  selector.addEventListener('change', updateTrend);
  return {
    focus() { title.focus({ preventScroll: true }); },
    render(state) {
      latest = state;
      ratingCharts.render(state);
      context.textContent = (state.phase === 'FINISHED' ? 'Final standings' : 'Live standings') + ' · Tick ' + state.tick + ' · ' + state.connection;
      const teamChanged = previousTeam !== state.team;
      if (previousBoard !== state.leaderboard || previousStores !== state.storesByName || previousNames !== state.teamDisplayNames || teamChanged) updateStandings();
      if (previousBoard !== state.leaderboard || previousNames !== state.teamDisplayNames || teamChanged) updateComparison();
      if (previousHistory !== state.leaderboardHistory || previousBoard !== state.leaderboard || previousNames !== state.teamDisplayNames || teamChanged || previousMetric !== selector.value || previousChartWidth !== trendBody.clientWidth) updateTrend();
      previousBoard = state.leaderboard; previousStores = state.storesByName; previousNames = state.teamDisplayNames; previousHistory = state.leaderboardHistory; previousTeam = state.team; previousMetric = selector.value;
      previousChartWidth = trendBody.clientWidth;
    },
  };
}
