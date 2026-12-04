import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
import { selectStoreDetails } from '../state.mjs';
import { node, helpPin } from './dom.mjs';
import { money, priceText, teamLabel } from './viewState.mjs';

const known = value => Number.isFinite(value) ? value : null;
const difference = (current, baseline) => Number.isFinite(current) && Number.isFinite(baseline) ? current - baseline : null;
const signedMoney = value => Number.isFinite(value) ? (value < 0 ? '−' : value > 0 ? '+' : '') + money(Math.abs(value)) : 'Unavailable';
const axisMoney = new Intl.NumberFormat('en', { style: 'currency', currency: 'USD', notation: 'compact', minimumFractionDigits: 0, maximumFractionDigits: 0 });
const revenueThresholds = [100, 250, 500, 1000, 2000, 5000, 10000, 20000];
let nextRevenueTooltipId = 0;

function revenueHeight(revenue, bands) {
  const value = Math.max(0, Math.min(revenue, bands.at(-1)));
  const band = Math.max(0, bands.findIndex(boundary => boundary >= value) - 1);
  const fraction = (value - bands[band]) / (bands[band + 1] - bands[band]);
  return (band + fraction) / (bands.length - 1) * 100;
}

export function selectTeamFinancials(state, windowTicks = 5) {
  const tick = state.tick;
  const history = ['PLAYING', 'FINISHED'].includes(state.phase) ? state.leaderboardHistory ?? [] : [];
  const current = history.findLast(sample => sample.tick === tick);
  const baseline = history.findLast(sample => sample.tick === tick - windowTicks);
  return (state.leaderboard ?? []).map(team => {
    const latest = current?.leaderboard.find(entry => entry.teamName === team.teamName);
    const preceding = baseline?.leaderboard.find(entry => entry.teamName === team.teamName);
    const revenueGain = difference(latest?.totalRevenue, preceding?.totalRevenue);
    return {
      teamName: team.teamName, tick, windowTicks, balance: known(team.balance),
      cashDelta: difference(latest?.balance, preceding?.balance),
      recentRevenue: revenueGain != null && revenueGain >= 0 ? revenueGain : null,
      trend: history.filter(sample => sample.tick <= tick).flatMap(sample => {
        const revenue = known(sample.leaderboard.find(entry => entry.teamName === team.teamName)?.totalRevenue);
        return revenue == null ? [] : [{ tick: sample.tick, revenue }];
      }).slice(-12),
    };
  });
}

export function selectStoreFinancials(state, marker, fetched = {}) {
  const store = selectStoreDetails(state, marker, fetched);
  const teams = state.teamFinancials ?? selectTeamFinancials(state);
  const revenueTrend = Number.isFinite(store.financials?.recentRevenue)
    ? (state.storeRevenueHistory?.[store.name] ?? []).filter(sample => sample.tick <= store.financials.tick) : [];
  return { ...store, revenueTrend, revenueCeiling: state.storeRevenueCeiling ?? 0,
    teamFinancials: store.owner == null ? null : teams.find(team => team.teamName === store.owner) ?? null };
}

function revenueChange(financials) {
  const recent = known(financials?.recentRevenue), previous = known(financials?.previousRevenue);
  if (recent == null || previous == null) return 'Unavailable';
  if (previous === 0) return recent === 0 ? '0%' : 'New sales';
  const change = Math.round((recent - previous) / previous * 100);
  return (change < 0 ? '−' : change > 0 ? '+' : '') + Math.abs(change) + '%';
}

export function createFinancialCard(host) {
  const tooltipId = 'store-revenue-tooltip-' + ++nextRevenueTooltipId;
  let activeTick = null, activeStore = null, graphHelp = null;
  function clear() { host.replaceChildren(); activeTick = null; activeStore = null; graphHelp = null; }
  function render(state, marker, fetched = {}, { showPrices = true, loading = false } = {}) {
    if (!marker) { clear(); return; }
    const focusedTick = activeStore === marker.name && host.contains(host.ownerDocument?.activeElement)
      ? host.ownerDocument.activeElement.getAttribute('data-store-revenue-slot') : null;
    const helpFocused = activeStore === marker.name && graphHelp?.querySelector('button') === host.ownerDocument?.activeElement;
    const store = selectStoreFinancials(state, marker, fetched), team = store.teamFinancials;
    if (activeStore !== store.name) { activeTick = null; graphHelp = null; }
    activeStore = store.name;
    const windowTicks = team?.windowTicks ?? 5, storeWindow = store.financials?.windowTicks ?? 5;
    const card = node('section', 'financial-card');
    card.setAttribute('data-financial-card', store.name);
    card.append(node('h3', 'financial-card-heading', worldLabel(store.name)),
      node('p', 'financial-card-owner', store.owner == null ? 'Unowned' : teamLabel(state, store.owner) + (store.owner === state.team ? ' · Your outpost' : '')));
    const metrics = node('div', 'financial-card-metrics');
    function metric(label, value, detail) {
      const item = node('div', 'financial-card-metric');
      item.append(node('span', 'financial-card-label', label), node('strong', 'financial-card-value', value));
      if (detail) item.append(node('span', 'financial-card-detail', detail));
      metrics.append(item);
    }
    metric('House cash', money(team?.balance), signedMoney(team?.cashDelta) + ' / ' + windowTicks + ' ticks');
    metric('House sales · ' + windowTicks + ' ticks', money(team?.recentRevenue));
    metric('Outpost sales · ' + storeWindow + ' ticks', money(store.financials?.recentRevenue), revenueChange(store.financials) + ' vs previous ' + storeWindow + ' ticks');
    metric('Outpost sales · total', money(store.financials?.totalRevenue));
    card.append(metrics);
    const chart = node('section', 'financial-card-trend-section');
    const ceiling = store.revenueCeiling;
    const bands = ceiling > 0 ? [0, ...revenueThresholds.filter(value => value < ceiling), ceiling] : [];
    graphHelp ??= helpPin('Outpost revenue graph help', [
      ['Bars', 'Each bar shows sales over five ticks.'],
      ['Scale', ''],
      ['Markers', 'Line = $0; ↑ = sales above the chart maximum.'],
    ], { attribute: 'data-store-revenue-help', prefix: 'store-revenue-help' });
    graphHelp.querySelectorAll('li')[1].replaceChildren(node('strong', '', 'Scale:'),
      ' Equal space per dollar range. Read the labels for amounts. ' + (bands.length
        ? 'Same scale for all outposts; maximum ' + money(ceiling) + '.' : 'Chart scale unavailable.'));
    const chartHeading = node('div', 'financial-card-trend-heading');
    chartHeading.append(node('h4', 'financial-card-label', 'Outpost sales · 5-tick windows'), graphHelp);
    chart.append(chartHeading);
    if (store.revenueTrend.length && bands.length) {
      const plot = node('div', 'financial-card-trend-plot'), axis = node('div', 'financial-card-trend-axis');
      const bandCount = bands.length - 1;
      const labelIndices = bandCount >= 6 ? [bandCount, Math.round(bandCount * 2 / 3), Math.round(bandCount / 3), 0]
        : bandCount >= 2 ? [bandCount, Math.round(bandCount / 2), 0] : [bandCount, 0];
      for (const index of labelIndices) {
        const label = node('span', '', axisMoney.format(bands[index]));
        label.setAttribute('title', money(bands[index]));
        label.setAttribute('data-store-revenue-axis', bands[index]);
        label.style.bottom = index / bandCount * 100 + '%';
        axis.append(label);
      }
      const trend = node('div', 'financial-card-trend');
      const guides = node('div', 'financial-card-trend-guides');
      guides.setAttribute('aria-hidden', 'true');
      bands.slice(1, -1).forEach((boundary, i) => {
        const guide = node('span', 'financial-card-trend-guide');
        guide.setAttribute('data-store-revenue-boundary', boundary);
        guide.style.bottom = (i + 1) / bandCount * 100 + '%';
        guide.classList.toggle('is-labelled', labelIndices.includes(i + 1));
        guides.append(guide);
      });
      trend.append(guides);
      const valueHost = node('div', 'financial-card-trend-value'), tooltip = node('p', 'financial-card-detail');
      tooltip.id = tooltipId; tooltip.hidden = true; tooltip.setAttribute('role', 'tooltip');
      tooltip.setAttribute('data-store-revenue-tooltip', ''); valueHost.append(tooltip);
      trend.setAttribute('role', 'list');
      trend.setAttribute('aria-label', 'Outpost sales over five-tick windows, shared revenue bands: ' + bands.map(value => money(value)).join(', '));
      for (const point of store.revenueTrend) {
        const capped = point.revenue > ceiling;
        const bar = node('span', 'financial-card-trend-bar', capped ? '↑' : '');
        const label = 'Ticks ' + (point.tick - point.windowTicks + 1) + '–' + point.tick + ': ' + money(point.revenue)
          + (capped ? ' (above chart scale)' : '');
        const slot = node('span', 'financial-card-trend-slot');
        slot.setAttribute('data-store-revenue-slot', point.tick); slot.setAttribute('tabindex', '0');
        slot.setAttribute('role', 'listitem'); slot.setAttribute('aria-label', label); slot.setAttribute('aria-describedby', tooltipId);
        bar.setAttribute('data-store-revenue-tick', point.tick);
        bar.setAttribute('aria-hidden', 'true'); bar.setAttribute('title', label);
        bar.style.height = revenueHeight(point.revenue, bands) + '%';
        bar.classList.toggle('is-capped', capped);
        bar.classList.toggle('is-zero', point.revenue === 0);
        let hovered = false, focused = false;
        const show = () => {
          activeTick = point.tick; tooltip.textContent = label; tooltip.hidden = false; slot.classList.add('is-active');
        };
        const hide = () => {
          if (!host.contains(slot)) return;
          slot.classList.remove('is-active');
          if (activeTick === point.tick) { activeTick = null; tooltip.hidden = true; }
        };
        slot.addEventListener('pointerenter', () => { hovered = true; show(); });
        slot.addEventListener('pointerleave', () => { hovered = false; if (!focused) hide(); });
        slot.addEventListener('focus', () => { focused = true; show(); });
        slot.addEventListener('blur', () => { focused = false; if (!hovered) hide(); });
        slot.addEventListener('click', show);
        if (activeTick === point.tick) show();
        slot.append(bar); trend.append(slot);
      }
      if (tooltip.hidden) activeTick = null;
      plot.append(axis, trend); chart.append(plot);
      chart.append(node('p', 'financial-card-trend-ticks', 'Ticks ' + (store.revenueTrend[0].tick - store.revenueTrend[0].windowTicks + 1) + '–' + store.revenueTrend.at(-1).tick));
      chart.append(valueHost);
    } else chart.append(node('p', 'financial-card-detail', store.revenueTrend.length
      ? 'Chart scale unavailable' : Number.isFinite(store.financials?.recentRevenue)
        ? 'Waiting for five completed ticks…' : loading ? 'Loading…' : 'Unavailable'));
    chart.append(node('p', 'financial-card-detail', 'Hover a bar for its ticks and sales.'));
    card.append(chart);
    const prices = node('div', 'financial-card-prices');
    prices.append(node('h4', 'financial-card-label', 'Outpost prices'));
    for (const price of store.pricing ?? []) {
      const row = node('div', 'financial-card-price');
      row.append(node('span', '', productLabel(price.productCategory)),
        node('strong', '', priceText(price.price) + (Number.isFinite(price.price) ? ' / unit' : '')));
      prices.append(row);
    }
    if (!store.pricing?.length) prices.append(node('p', 'muted', priceText(null, { known: store.pricing != null, loading })));
    if (showPrices) card.append(prices);
    host.replaceChildren(card);
    if (focusedTick != null) host.querySelector('[data-store-revenue-slot="' + focusedTick + '"]')?.focus({ preventScroll: true });
    if (helpFocused) graphHelp.querySelector('button').focus({ preventScroll: true });
  }
  return { render, clear };
}
