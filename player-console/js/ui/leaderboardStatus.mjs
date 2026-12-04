import { node } from './dom.mjs';

export function rankedEntries(leaderboard) {
  let rank = 0;
  return leaderboard.map((entry, order) => ({ ...entry, order, rank: entry.classificationStatus == null ? ++rank : null }));
}

export function appendClassification(cell, entry) {
  if (entry.classificationStatus == null) return;
  const status = entry.classificationStatus;
  const badge = node('span', 'classification-badge', status);
  badge.setAttribute('data-classification', status);
  badge.setAttribute('title', { DNS: 'Did not start', DNQ: 'Did not qualify', DSQ: 'Disqualified' }[status] ?? status);
  cell.append(' ', badge);
  if (status === 'DSQ' && entry.dsqReason) cell.append(node('span', 'classification-reason', entry.dsqReason));
}

export function classificationSeparator(columns) {
  const row = node('tr', 'classification-separator');
  const cell = node('td', '', '— classified below (DNS / DNQ / DSQ) —');
  cell.setAttribute('colspan', columns); row.append(cell);
  return row;
}
