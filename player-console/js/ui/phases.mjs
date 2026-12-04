import { worldLabel } from '../../../map-renderer/story.mjs';
import { node, helpPin } from './dom.mjs';
import { phaseView, auctionQueue, teamLabel, teamDisplayName } from './viewState.mjs';
const queueViews = new WeakMap();
const lobbyViews = new WeakMap();
function queueSection(title, explanation, includeCurrent = false) {
  const section = node('section'), empty = node('p', 'muted'), list = node('div');
  const heading = node('h3', '', title); section.append(heading);
  if (explanation) heading.append(helpPin(title + ' help', explanation));
  const current = includeCurrent ? node('div', 'current-auction') : null, currentName = current ? node('strong') : null;
  if (current) { current.setAttribute('data-current-auction', ''); current.append(node('span', 'small', 'Auctioning now'), currentName); section.append(current); }
  section.append(empty, list);
  return { section, empty, list, current, currentName, rows: new Map(), signature: null };
}
function updateQueueSection(view, stores, emptyText) {
  const scrollTop = view.section.scrollTop;
  view.empty.textContent = emptyText; view.empty.hidden = !!stores?.length;
  const names = (stores ?? []).map(st => st.name), signature = JSON.stringify(names);
  if (signature !== view.signature) {
    const rows = names.map(name => {
      let row = view.rows.get(name);
      if (!row) { row = node('div', 'queue-store', worldLabel(name)); view.rows.set(name, row); }
      return row;
    });
    const keep = new Set(names);
    for (const name of view.rows.keys()) if (!keep.has(name)) view.rows.delete(name);
    view.list.replaceChildren(...rows); view.signature = signature;
    view.section.scrollTop = scrollTop;
  }
}
export function renderPhaseLayout(nodes, s) {
  const v = phaseView(s.phase);
  nodes.console.dataset.phase = s.phase.toLowerCase(); nodes.map.hidden = !v.map; nodes.side.hidden = !v.map;
  nodes.lobby.hidden = !v.lobby; nodes.auction.hidden = !v.auction; nodes.queue.hidden = !v.auction; nodes.playing.hidden = !v.playing; nodes.results.hidden = !v.results;
  if (v.lobby) {
    let view = lobbyViews.get(nodes.lobby);
    if (!view) {
      const identity = node('p', 'muted');
      const roster = node('section', 'lobby-roster'), summary = node('p', 'muted'), scroll = node('div', 'table-scroll');
      const table = node('table'), head = node('thead'), headings = node('tr'), body = node('tbody');
      table.setAttribute('aria-label', 'Lobby house connections');
      for (const label of ['House', 'Player name', 'Connection']) {
        const cell = node('th', '', label); cell.setAttribute('scope', 'col'); headings.append(cell);
      }
      head.append(headings); table.append(head, body); scroll.append(table);
      roster.append(node('h2', '', 'Houses / players'), summary, scroll);
      nodes.lobby.replaceChildren(node('span', 'eyebrow', 'Waiting room'), node('h1', '', 'Connected and ready to play.'),
        identity, roster, node('div', 'waiting', 'Waiting for the organizer to start the auction.'),
        node('div', 'first-steps', 'Win an outpost in the auction, set a spice price, and arrange supply. Watch your storage and cash.'));
      view = { identity, summary, table, body }; lobbyViews.set(nodes.lobby, view);
    }
    view.identity.textContent = (s.team ? teamLabel(s, s.team) : 'Your house') + ' · ' + s.connection;
    const teams = s.lobbyTeams;
    view.summary.textContent = teams == null ? 'Waiting for lobby status.' : teams.length
      ? teams.filter(team => team.connected === true).length + ' / ' + teams.length + ' houses connected' : 'No houses registered.';
    view.table.hidden = !teams?.length;
    view.body.replaceChildren(...(teams ?? []).map(team => {
      const row = node('tr');
      for (const value of [team.name, teamDisplayName({ teamDisplayNames: { [team.name]: team.displayName } }, team.name),
        team.connected === true ? 'Connected' : team.connected === false ? 'Disconnected' : 'Unknown']) row.append(node('td', '', value));
      return row;
    }));
  }
  if (v.auction) {
    let view = queueViews.get(nodes.queue);
    if (!view) {
      view = { upcoming: queueSection('Upcoming outposts', null, true), won: queueSection('Won by your house') };
      view.won.list.className = 'teal'; nodes.queue.replaceChildren(view.upcoming.section, view.won.section); queueViews.set(nodes.queue, view);
    }
    const queue = auctionQueue(s);
    view.upcoming.current.hidden = !s.auction?.storeName;
    view.upcoming.currentName.textContent = worldLabel(s.auction?.storeName) ?? '';
    updateQueueSection(view.upcoming, queue.upcoming, queue.upcoming == null ? 'The next outposts are not available yet.' : 'This is the last outpost in the expected order.');
    updateQueueSection(view.won, queue.won, 'No outposts won yet.');
  }
}
