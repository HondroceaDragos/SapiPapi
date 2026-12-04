import { node } from './dom.mjs';
import { money, teamSummary, teamLabel } from './viewState.mjs';
import { rankedEntries, appendClassification, classificationSeparator } from './leaderboardStatus.mjs';
export { createLeaderboardsPage } from './leaderboardsPage.mjs';
export function renderLeaderboard(el, s) {
  el.hidden = s.phase !== 'FINISHED'; if (el.hidden) return;
  const summary = teamSummary(s), table = node('table'), head = node('tr');
  for (const label of ['Rank', 'House', 'Net worth', 'Cash', 'Sales revenue']) head.append(node('th', '', label)); table.append(head);
  const entries = rankedEntries(s.leaderboard), normal = entries.filter(e => e.rank != null), classified = entries.filter(e => e.rank == null);
  for (const group of [normal, classified]) {
    if (group === classified && group.length) table.append(classificationSeparator(5));
    for (const e of group) {
      const row = node('tr', e.teamName === s.team ? 'mine' : '');
      for (const value of [e.rank ?? '—', teamLabel(s, e.teamName), money(e.score), money(e.balance), money(e.totalRevenue)]) row.append(node('td', '', value));
      appendClassification(row.children[1], e); table.append(row);
    }
  }
  const ownRank = entries.find(e => e.teamName === s.team)?.rank;
  const scroll = node('div', 'table-scroll'); scroll.append(table);
  el.replaceChildren(node('span', 'eyebrow', 'Final results'), node('h1', '', ownRank == null ? 'Game complete' : 'You finished #' + ownRank),
    node('p', 'muted', 'Final net worth ' + money(summary.score) + '. Standings use the final score reported by the game server.'),
    ...(s.leaderboard.length ? [scroll] : [node('p', 'muted', 'Waiting for final standings from the server.') ]));
}
