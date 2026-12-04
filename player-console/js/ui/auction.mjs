import { worldLabel } from '../../../map-renderer/story.mjs';
import { node, button, numberInput, field, status, errorMessage, helpPin } from './dom.mjs';
import { validateBid, money, teamLabel } from './viewState.mjs';
import { getTeamColor } from '../../../map-renderer/theme.mjs';
const views = new WeakMap();
export function renderAuction(el, s, api) {
  el.hidden = s.phase !== 'AUCTION'; if (el.hidden) { views.get(el)?.update(s, api); return; }
  let view = views.get(el);
  if (!view) {
    const title = node('h2'), context = node('p', 'muted'), clock = node('div', 'clock'), high = node('div', 'bid-stats'), restriction = node('p', 'notice'), input = numberInput('', 1), quick = node('div', 'quick-bids'), cash = node('p', 'cost-line'), feedback = status(), validation = status();
    let pending = false, liveState = s, liveApi = api, round = null;
    const update = () => { const check = validateBid(input.value, liveState.auction, liveState.balance, Date.now(), liveState.auctionSettings, liveState.team); bid.disabled = pending || liveState.phase !== 'AUCTION' || !check.valid; cash.textContent = 'Cash left if you win: ' + money(check.remaining); validation.textContent = check.error; return check; };
    const bid = button('Place bid', async () => {
      const check = update(); if (bid.disabled) return; const submittedRound = liveState.auction.roundId;
      pending = true; update(); feedback.textContent = 'Submitting bid…';
      try { await liveApi.bid(submittedRound, check.amount); if (round === submittedRound) feedback.textContent = 'Bid accepted. Watch the live leader until the round closes.'; }
      catch (e) { if (round === submittedRound) feedback.textContent = errorMessage(e); }
      finally { pending = false; update(); }
    }, 'primary wide');
    input.id = 'bidAmt'; bid.id = 'bidBtn'; input.addEventListener('input', () => { feedback.textContent = ''; update(); });
    for (const n of [100, 500, 1000]) quick.append(button('High + ' + money(n), () => { input.value = String((liveState.auction?.currentHighBid ?? 0) + n); update(); }, 'sec'));
    el.replaceChildren(node('span', 'eyebrow', 'Current outpost auction'), title, context, clock, high, restriction, field('Your bid', input), quick, cash, validation, bid, feedback,
      node('p', 'muted', 'Winning an outpost commits this cash when the round closes. Review its tribal territories and storage capacity on the map.'));
    view = { update(s, api) {
      liveState = s; liveApi = api; const a = s.auction;
      input.min = String(s.auctionSettings?.minBid ?? 1);
      input.max = String(Math.min(s.auctionSettings?.maxBid ?? Number.MAX_SAFE_INTEGER, Number.MAX_SAFE_INTEGER));
      if (a?.roundId !== round) { round = a?.roundId ?? null; input.value = a ? String((a.currentHighBid ?? 0) + 500) : ''; feedback.textContent = ''; }
      title.textContent = worldLabel(a?.storeName) ?? 'Waiting for the next round';
      context.textContent = a ? 'Round ' + a.roundId + ' · Storage capacity ' + a.shelfCapacity : 'The server will announce the next outpost.';
      const secs = a?.endsAtEpochMs ? Math.max(0, Math.ceil((a.endsAtEpochMs - Date.now()) / 1000)) : null;
      clock.textContent = secs == null ? 'Deadline unavailable' : Math.floor(secs / 60) + ':' + String(secs % 60).padStart(2, '0');
      clock.title = a?.endsAtEpochMs ? 'Server deadline: ' + new Date(a.endsAtEpochMs).toLocaleTimeString() : '';
      high.textContent = 'High bid ' + money(a?.currentHighBid ?? null) + ' · ' + (a?.currentLeader === s.team ? 'You are leading' : 'Leader ' + (a?.currentLeader ? teamLabel(s, a.currentLeader) : 'No bids yet'));
      restriction.hidden = !s.auctionSettings;
      restriction.textContent = s.auctionSettings ? 'Maximum ' + s.auctionSettings.maxStoresPerTeam + ' outposts per house · Wait ' + s.auctionSettings.bidCooldownMs + ' ms between bid attempts.' : '';
      update();
    } }; views.set(el, view);
  }
  view.update(s, api);
}

export function createSpectatorAuction(host) {
  host.classList.add('spectator-auction'); host.setAttribute('data-spectator-auction', '');
  const heading = node('div', 'chart-toolbar'), title = node('h2', 'spectator-auction-store'), context = node('p', 'muted small');
  heading.append(node('span', 'eyebrow', 'Live auction'), helpPin('Spectator auction help', [
    'Watch the current leader and price as houses compete.',
    'The list records the latest 100 observed leading bids since you connected to this round; fast bids between server updates may be missed.',
    'The server confirms the winner after the round closes.',
  ].join('\n')));
  const clock = node('strong', 'spectator-auction-clock'); clock.setAttribute('data-spectator-auction-clock', '');
  const high = node('strong', 'spectator-auction-high'); high.setAttribute('data-spectator-auction-high', '');
  const leader = node('strong', 'spectator-auction-leader'); leader.setAttribute('data-spectator-auction-leader', '');
  const summary = node('div', 'spectator-auction-summary');
  for (const [label, value] of [['Time left', clock], ['High bid', high], ['Leading house', leader]]) {
    const item = node('div', 'metric'); item.append(node('span', 'metric-label', label), value); summary.append(item);
  }
  const liveStatus = node('p', 'spectator-auction-status'); liveStatus.setAttribute('data-spectator-auction-status', '');
  const restricted = node('span', 'spectator-auction-restricted', 'Restricted round');
  const contenders = node('div', 'spectator-auction-contenders'); contenders.setAttribute('aria-label', 'Observed bids by house');
  const bidsHeading = node('h3', '', 'Observed bid changes'), bids = node('ol', 'spectator-auction-bids');
  bids.setAttribute('data-auction-bids', ''); bids.setAttribute('aria-label', 'Observed leading bids, newest first');
  const empty = node('p', 'muted small', 'No bids observed yet.');
  host.replaceChildren(heading, title, context, summary, liveStatus, restricted, contenders, bidsHeading, empty, bids);
  let previousHistory, previousNames, previousRound, previousLeader;
  return { render(state, now = Date.now()) {
    host.hidden = state.phase !== 'AUCTION'; if (host.hidden) return;
    const auction = state.auction, history = state.auctionBidHistory ?? [];
    title.textContent = worldLabel(auction?.storeName) ?? 'Waiting for the next round';
    context.textContent = auction ? 'Round ' + auction.roundId + ' · Storage capacity ' + auction.shelfCapacity : 'The server will announce the next outpost.';
    const seconds = Number.isFinite(auction?.endsAtEpochMs) && auction.endsAtEpochMs > 0
      ? Math.max(0, Math.ceil((auction.endsAtEpochMs - now) / 1000)) : null;
    clock.textContent = seconds == null ? '—' : Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0');
    high.textContent = money(auction?.currentHighBid ?? null);
    leader.textContent = auction?.currentLeader ? teamLabel(state, auction.currentLeader) : 'No bids yet';
    leader.style.color = auction?.currentLeader ? getTeamColor(auction.currentLeader, { state }) : '';
    liveStatus.textContent = !auction ? 'Waiting for the next outpost.' : state.connection === 'reconnecting'
      ? 'Reconnecting · showing the last observed bid.' : seconds === 0 ? 'Waiting for the server to close this round.' : 'Bidding live';
    restricted.hidden = !auction?.restricted;
    empty.hidden = history.length > 0; bidsHeading.hidden = !auction;
    if (previousHistory !== history || previousNames !== state.teamDisplayNames || previousRound !== auction?.roundId || previousLeader !== auction?.currentLeader) {
      const latest = new Map();
      for (const bid of history) latest.set(bid.teamName, bid.amount);
      const maximum = Math.max(1, ...latest.values());
      contenders.replaceChildren(...[...latest].sort((a, b) => b[1] - a[1]).map(([team, amount]) => {
        const row = node('div', 'spectator-auction-contender'); row.setAttribute('data-auction-contender', team);
        row.classList.toggle('is-leading', team === auction?.currentLeader);
        const bar = node('span', 'spectator-auction-bid-bar'); bar.style.width = amount / maximum * 100 + '%'; bar.style.backgroundColor = getTeamColor(team, { state });
        row.append(node('span', '', teamLabel(state, team) + (team === auction?.currentLeader ? ' · Leading' : '')), node('strong', '', money(amount)), bar); return row;
      }));
      const scrollTop = bids.scrollTop, oldHeight = bids.scrollHeight;
      bids.replaceChildren(...[...history].reverse().map((bid, index) => {
        const row = node('li', 'spectator-auction-bid'); row.setAttribute('data-observed-bid', bid.teamName); row.setAttribute('data-bid-amount', bid.amount);
        const position = history.length - index - 1, preceding = history[position - 1];
        const detail = node('span', 'muted small', preceding ? '+' + money(bid.amount - preceding.amount) : 'First observed bid');
        row.append(node('span', '', teamLabel(state, bid.teamName)), node('strong', '', money(bid.amount)), detail); return row;
      }));
      if (scrollTop > 0) bids.scrollTop = scrollTop + Math.max(0, (bids.scrollHeight ?? 0) - (oldHeight ?? 0));
      previousHistory = history; previousNames = state.teamDisplayNames; previousRound = auction?.roundId; previousLeader = auction?.currentLeader;
    }
  } };
}
