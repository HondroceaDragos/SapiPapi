import { node, button, field, status, errorMessage } from './dom.mjs';
const views = new WeakMap();
export function createOrganizerSession() {
  const host = node('section', 'phase-screen card'); host.id = 'organizer-session'; host.hidden = true;
  host.append(node('span', 'eyebrow', 'Organizer'), node('h1', '', 'Connected as organizer.'),
    node('p', 'muted', 'Use Organizer controls to start or reset the game.'));
  return host;
}
export function renderAdmin(el, s, api, { requireSecret = false } = {}) {
  let view = views.get(el);
  if (!view) {
    const dialog = node('dialog'); dialog.id = 'organizer-dialog'; dialog.setAttribute('aria-labelledby', 'organizer-title');
    const opener = button('Organizer controls', () => { if (!dialog.open) dialog.showModal(); }, 'sec');
    opener.setAttribute('aria-haspopup', 'dialog'); opener.setAttribute('aria-controls', dialog.id);
    const title = node('h2', '', 'Organizer controls'); title.id = 'organizer-title';
    const close = button('Close', () => dialog.close(), 'sec'); close.autofocus = true;
    const header = node('header', 'store-dialog-header'); header.append(title, close);
    dialog.addEventListener('click', event => {
      if (event.target !== dialog) return;
      const bounds = dialog.getBoundingClientRect();
      if (event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom) dialog.close();
    });
    let reentryRequired = requireSecret;
    const secret = node('input'); secret.type = 'password'; secret.id = 'adminSecret'; secret.value = ''; secret.autocomplete = 'off';
    const actions = node('div', 'row'), feedback = status(), explanation = node('p', 'muted'); let current = s, currentApi = api, pending = false, secretEntered = false;
    secret.addEventListener('input', () => { secretEntered = true; if (!reentryRequired) currentApi?.setReadAdminSecret?.(secret.value); refresh(); });
    dialog.addEventListener('close', () => { if (reentryRequired) { secret.value = ''; secretEntered = false; refresh(); } });
    const run = async action => { if (pending || !secret.value.trim()) return; pending = true; refresh(); feedback.textContent = 'Submitting organizer action…';
      try { await currentApi[action](secret.value); feedback.textContent = 'Organizer action accepted.'; }
      catch (e) { feedback.textContent = errorMessage(e); } finally { if (reentryRequired) { secret.value = ''; secretEntered = false; } pending = false; refresh(); } };
    const start = button('Start default game', () => run('startAuction')), reset = button('Reset game', () => { if (confirm('Reset back to LOBBY? This wipes the current round.')) run('resetGame'); }, 'sec'); actions.append(start, reset);
    function refresh() { start.hidden = current.phase !== 'LOBBY'; secret.disabled = reentryRequired && pending; for (const b of [start, reset]) b.disabled = pending || !secret.value.trim(); }
    dialog.append(header, explanation, field('Organizer secret', secret), actions, feedback);
    el.replaceChildren(opener, dialog);
    view = { update(s, api, requireSecret) {
      if (reentryRequired !== requireSecret) { reentryRequired = requireSecret; secret.value = ''; secretEntered = false; feedback.textContent = ''; }
      if (!reentryRequired && secretEntered && api !== currentApi) api?.setReadAdminSecret?.(secret.value);
      explanation.textContent = reentryRequired ? 'These actions affect the whole game. Enter your admin secret for each action.' : 'Organizer actions for solo or local sessions. These affect the whole game.';
      current = s; currentApi = api; refresh();
    } }; views.set(el, view);
  }
  view.update(s, api, requireSecret);
}
