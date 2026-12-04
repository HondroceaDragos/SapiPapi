import { money, teamSummary, teamLabel } from './viewState.mjs';
import { node } from './dom.mjs';
export function renderHeaderStatus(el, s) {
  const phase = node('span', 'header-phase', s.phase), tick = node('span', 'header-tick', 'Tick ' + s.tick);
  const connection = node('span', 'header-connection', s.connection);
  connection.setAttribute('aria-label', 'Connection: ' + s.connection);
  el.replaceChildren(phase, tick, connection);
  // Update brand subtitle and document title with game name when available.
  const subtitle = document.querySelector('.brand .muted');
  if (subtitle) subtitle.textContent = s.gameName || 'House console';
  if (s.gameName) document.title = s.gameName + ' — House Console';
}
export function renderBanner(el, s) {
  const summary = teamSummary(s);
  const metric = (label, value, className = '') => {
    const item = node('div', 'metric ' + className);
    item.append(node('span', 'metric-label', label), node('strong', label === 'Phase' ? 'teal' : '', value));
    return item;
  };
  const identity = node('div', 'banner-identity');
  identity.append(metric('House', s.team ? teamLabel(s, s.team) : 'Unavailable', 'banner-team'));
  const finances = node('div', 'banner-metrics');
  finances.append(metric('Rank', summary.rank == null ? 'Unavailable' : summary.rank + ' / ' + summary.teams),
    metric(s.phase === 'FINISHED' ? 'Final net worth' : 'Live net worth', money(summary.score)),
    metric('House sales', money(summary.revenue)), metric('Cash', money(s.balance)));
  el.replaceChildren(identity, finances);
}
