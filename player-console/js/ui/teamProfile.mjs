import { node, button, field, status, errorMessage } from './dom.mjs';
import { teamDisplayName, validateDisplayName, displayNameTaken } from './viewState.mjs';

const views = new WeakMap();
export function renderTeamProfile(host, state, api, onChange = () => {}) {
  let view = views.get(host);
  if (!view) {
    const section = node('section', 'team-profile'), input = node('input'), feedback = status();
    input.type = 'text'; input.maxLength = 80; input.autocomplete = 'off';
    let current, currentApi, changed, identity, pending = false, dirty = false;
    input.addEventListener('input', () => { dirty = true; feedback.textContent = ''; });
    const save = button('Save display name', async () => {
      if (pending || current.phase !== 'LOBBY') return;
      const { name, error } = validateDisplayName(input.value);
      if (error) { feedback.textContent = error; return; }
      if (displayNameTaken(name, current.team, current.teamDisplayNames)) {
        feedback.textContent = 'Display name is already used or reserved by another house.'; return;
      }
      pending = true; refresh();
      const savingTeam = current.team, saved = changed;
      try {
        const info = await currentApi.setDisplayName(name);
        if (current.team !== savingTeam) return;
        dirty = false; input.value = info.displayName; saved(info);
        feedback.textContent = 'Display name saved.';
      } catch (e) { if (current.team === savingTeam) feedback.textContent = errorMessage(e); }
      finally { pending = false; refresh(); }
    }, 'primary');
    function refresh() {
      save.disabled = input.disabled = pending || current.phase !== 'LOBBY';
      if (!dirty && !pending) input.value = teamDisplayName(current, current.team);
    }
    section.append(field('Your display name', input), save, feedback); host.append(section);
    view = { update(state, api, onChange) {
      current = state; currentApi = api; changed = onChange;
      if (identity !== state.team) { identity = state.team; dirty = false; feedback.textContent = ''; }
      refresh();
    } }; views.set(host, view);
  }
  view.update(state, api, onChange);
}
