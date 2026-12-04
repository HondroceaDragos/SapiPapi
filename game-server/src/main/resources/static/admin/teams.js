'use strict';
let teamMutationPending = false;
let rosterCount = 0;

function setTeamMutationPending(pending) {
  teamMutationPending = pending;
  for (const id of ['create-team', 'create-teams', 'create-named-teams', 'refresh-teams']) document.getElementById(id).disabled = pending;
  document.getElementById('delete-all-teams').disabled = pending || rosterCount === 0;
  document.getElementById('reset-all-keys').disabled = pending || rosterCount === 0;
  for (const button of document.querySelectorAll('#teams-body button')) {
    const deletable = button.getAttribute('data-deletable');
    button.disabled = pending || (deletable !== null && deletable !== 'true');
  }
}

function showTeamsMessage(message, error = false) {
  const element = document.getElementById('teams-message');
  element.textContent = message;
  element.className = error ? 'error' : 'success';
}

function clearTeamCredentials() {
  const key = document.getElementById('team-key');
  key.value = '';
  key.type = 'password';
  document.getElementById('batch-keys-body').replaceChildren();
  document.getElementById('bulk-credentials').classList.add('hidden');
  document.getElementById('single-credentials').classList.remove('hidden');
  document.getElementById('credentials-title').textContent = 'API key';
  document.getElementById('credentials-panel').classList.add('hidden');
  document.getElementById('toggle-key').textContent = 'Show';
  document.getElementById('toggle-key').setAttribute('aria-pressed', 'false');
  document.getElementById('copy-key').textContent = 'Copy key';
}

function showTeamCredentials(credentials) {
  clearTeamCredentials();
  if (document.hidden || !getSecret()) return;
  document.getElementById('credentials-title').textContent = 'API key — ' + credentials.name;
  document.getElementById('team-key').value = credentials.apiKey;
  document.getElementById('credentials-panel').classList.remove('hidden');
}

function showBulkTeamCredentials(credentials) {
  clearTeamCredentials();
  if (document.hidden || !getSecret()) return;
  document.getElementById('credentials-title').textContent = 'API keys (' + credentials.length + ' houses)';
  const body = document.getElementById('batch-keys-body');
  for (const team of credentials) {
    const row = document.createElement('tr');
    const name = document.createElement('td'); name.textContent = team.name;
    const cell = document.createElement('td');
    const key = document.createElement('input');
    key.type = 'password'; key.readOnly = true; key.autocomplete = 'off'; key.spellcheck = false;
    key.className = 'credential'; key.value = team.apiKey;
    key.setAttribute('aria-label', 'API key for ' + team.name);
    cell.append(key); row.append(name, cell); body.append(row);
  }
  document.getElementById('single-credentials').classList.add('hidden');
  document.getElementById('bulk-credentials').classList.remove('hidden');
  document.getElementById('toggle-key').textContent = 'Show all';
  document.getElementById('copy-key').textContent = 'Copy all';
  document.getElementById('credentials-panel').classList.remove('hidden');
}

async function teamRequest(path, options = {}) {
  const response = await fetch(path, {
    ...options, cache: 'no-store', credentials: 'omit', mode: 'same-origin', redirect: 'error',
    headers: { 'X-Admin-Secret': getSecret(), ...(options.body ? { 'Content-Type': 'application/json' } : {}) }
  });
  if (response.status === 401 || response.status === 403) {
    clearTeamCredentials();
    sessionStorage.removeItem(STORAGE_KEY);
    document.getElementById('secret-input').value = '';
    document.getElementById('app').classList.add('hidden');
    document.getElementById('login-gate').classList.remove('hidden');
    document.getElementById('login-error').classList.remove('hidden');
  }
  if (response.status === 204) return null;
  const body = await response.json().catch(() => ({}));
  if (!response.ok) {
    const message = body.error || (body.errors && Object.values(body.errors).join('. '));
    throw new Error(message || 'Request failed (' + response.status + '). Please try again.');
  }
  return body;
}

async function resetTeamKey(team, button) {
  if (teamMutationPending || button.disabled) return;
  if (!confirm('Reset API key for ' + team.name + '? The old key will stop working immediately.')) return;
  setTeamMutationPending(true);
  clearTeamCredentials();
  try {
    const credentials = await teamRequest('/admin/teams/' + encodeURIComponent(team.id) + '/reset-key', { method: 'POST' });
    showTeamCredentials(credentials);
    showTeamsMessage('API key reset for ' + credentials.name + '. Save the new key now; it cannot be retrieved again.');
    await loadTeams(true);
  } catch (error) { showTeamsMessage(error.message, true); }
  finally { setTeamMutationPending(false); }
}

async function deleteTeam(team, button) {
  if (teamMutationPending || !team.deletable || button.disabled) return;
  if (!confirm('Delete ' + team.name + '? Its API key will stop working.')) return;
  setTeamMutationPending(true);
  clearTeamCredentials();
  try {
    await teamRequest('/admin/teams/' + encodeURIComponent(team.id), { method: 'DELETE' });
    await loadTeams();
    showTeamsMessage('Deleted ' + team.name + '. Its API key no longer works.');
  } catch (error) { showTeamsMessage(error.message, true); }
  finally { setTeamMutationPending(false); }
}

function showBulkDeleteResults(result) {
  const body = document.getElementById('bulk-delete-body'); body.replaceChildren();
  for (const team of result.skipped) {
    const row = document.createElement('tr');
    const name = document.createElement('td'); name.textContent = team.name + ' (ID ' + team.id + ')';
    const reason = document.createElement('td'); reason.textContent = team.reason;
    row.append(name, reason); body.append(row);
  }
  document.getElementById('bulk-delete-results').classList.toggle('hidden', result.skipped.length === 0);
}

async function resetAllKeys() {
  if (teamMutationPending || rosterCount === 0) return;
  if (!confirm('Reset API keys for all ' + rosterCount + ' houses? All old keys will stop working immediately. '
      + 'New keys will be shown once — save them before leaving this page.')) return;
  setTeamMutationPending(true); clearTeamCredentials();
  try {
    const credentials = await teamRequest('/admin/teams/reset-keys', { method: 'POST' });
    showBulkTeamCredentials(credentials);
    const message = 'Reset keys for ' + credentials.length + ' houses. Save all new keys now; they cannot be retrieved again.';
    showTeamsMessage(message);
    const refreshed = await loadTeams(true);
    if (!refreshed && getSecret()) showTeamsMessage(message + ' The roster could not be refreshed.');
  } catch (error) { showTeamsMessage(error.message, true); }
  finally { setTeamMutationPending(false); }
}

async function deleteAllTeams() {
  if (teamMutationPending || rosterCount === 0) return;
  if (!confirm('Delete all houses? Eligible houses will be permanently removed and their API keys will stop working. '
      + 'Houses with saved activity, game assignments, or live connections will be kept.')) return;
  setTeamMutationPending(true); clearTeamCredentials();
  document.getElementById('bulk-delete-results').classList.add('hidden');
  try {
    const result = await teamRequest('/admin/teams', { method: 'DELETE' });
    showBulkDeleteResults(result);
    const refreshed = await loadTeams();
    showTeamsMessage('Deleted ' + result.deletedCount + ' houses. Kept ' + result.skipped.length
      + ' houses because validation blocked deletion.' + (refreshed ? '' : ' The roster could not be refreshed.'));
  } catch (error) { showTeamsMessage(error.message, true); }
  finally { setTeamMutationPending(false); }
}

function renderTeams(teams) {
  rosterCount = teams.length;
  document.getElementById('delete-all-teams').disabled = teamMutationPending || rosterCount === 0;
  const body = document.getElementById('teams-body');
  body.replaceChildren();
  document.getElementById('team-count').textContent = '(' + teams.length + ')';
  document.getElementById('reset-all-keys').disabled = teamMutationPending || teams.length === 0;
  if (!teams.length) {
    const row = document.createElement('tr');
    const cell = document.createElement('td');
    cell.colSpan = 4;
    cell.textContent = 'No houses yet. Add a house to get started.';
    row.append(cell); body.append(row);
    return;
  }
  for (const team of teams) {
    const row = document.createElement('tr');
    const name = document.createElement('td');
    const label = document.createElement('div');
    label.textContent = team.displayName;
    const identity = document.createElement('div');
    identity.className = 'team-identity';
    identity.textContent = team.name + ' · ID ' + team.id;
    name.append(label, identity);
    const role = document.createElement('td');
    role.textContent = team.spectator ? 'Spectator' : 'Player';
    const status = document.createElement('td');
    status.textContent = team.connected ? 'Connected' : team.active ? 'Identified' : 'Not identified';
    const actions = document.createElement('td');
    const resetKey = document.createElement('button');
    resetKey.type = 'button'; resetKey.textContent = 'Reset key';
    resetKey.disabled = teamMutationPending;
    resetKey.addEventListener('click', () => resetTeamKey(team, resetKey));
    const remove = document.createElement('button');
    remove.type = 'button'; remove.className = 'danger'; remove.textContent = 'Delete';
    remove.setAttribute('data-deletable', String(team.deletable));
    remove.disabled = teamMutationPending || !team.deletable;
    remove.addEventListener('click', () => deleteTeam(team, remove));
    actions.append(resetKey, remove);
    if (team.deletionReason) {
      const reason = document.createElement('p');
      reason.className = 'help'; reason.textContent = team.deletionReason;
      actions.append(reason);
    }
    row.append(name, role, status, actions); body.append(row);
  }
}

async function loadTeams(preserveCredentials = false) {
  const refresh = document.getElementById('refresh-teams');
  refresh.disabled = true;
  if (preserveCredentials !== true) clearTeamCredentials();
  try { renderTeams(await teamRequest('/admin/teams')); return true; }
  catch (error) { showTeamsMessage(error.message, true); return false; }
  finally { refresh.disabled = teamMutationPending; }
}

async function addTeam(event) {
  event.preventDefault();
  if (teamMutationPending) return;
  setTeamMutationPending(true); clearTeamCredentials();
  const name = document.getElementById('team-name').value;
  try {
    const credentials = await teamRequest('/admin/teams', { method: 'POST', body: JSON.stringify({ name }) });
    document.getElementById('team-form').reset();
    showTeamCredentials(credentials);
    const message = 'Created ' + credentials.name + '. Save its key now; it cannot be retrieved again.';
    showTeamsMessage(message);
    const refreshed = await loadTeams(true);
    if (!refreshed && getSecret()) showTeamsMessage(message + ' The roster could not be refreshed.');
  } catch (error) { showTeamsMessage(error.message, true); }
  finally { setTeamMutationPending(false); }
}

async function addTeams(event) {
  event.preventDefault();
  if (teamMutationPending) return;
  const count = Number(document.getElementById('team-quantity').value);
  if (!Number.isInteger(count) || count < 1 || count > 1000) {
    showTeamsMessage('Enter a whole number of houses from 1 to 1000.', true); return;
  }
  if (!confirm('Create ' + count + ' houses with random names? Their API keys will be shown once. '
      + 'Save all names and keys before dismissing or leaving this page.')) return;
  setTeamMutationPending(true); clearTeamCredentials();
  try {
    const credentials = await teamRequest('/admin/teams/bulk', { method: 'POST', body: JSON.stringify({ count }) });
    showBulkTeamCredentials(credentials);
    const message = 'Created ' + credentials.length + ' houses. Save all names and keys now; the keys cannot be retrieved again.';
    showTeamsMessage(message);
    const refreshed = await loadTeams(true);
    if (!refreshed && getSecret()) showTeamsMessage(message + ' The roster could not be refreshed.');
  } catch (error) { showTeamsMessage(error.message, true); }
  finally { setTeamMutationPending(false); }
}

async function addNamedTeams(event) {
  event.preventDefault();
  if (teamMutationPending) return;
  const names = document.getElementById('team-names').value.split(/\r\n|\n|\r/).filter(name => name.trim());
  if (names.length < 1 || names.length > 30) {
    showTeamsMessage('Enter 1 to 30 house names, one per line.', true); return;
  }
  if (!confirm('Create ' + names.length + ' houses with the supplied names? Their API keys will be shown once. '
      + 'Save all names and keys before dismissing or leaving this page.')) return;
  setTeamMutationPending(true); clearTeamCredentials();
  try {
    const credentials = await teamRequest('/admin/teams/named-bulk', { method: 'POST', body: JSON.stringify({ names }) });
    document.getElementById('named-team-form').reset();
    showBulkTeamCredentials(credentials);
    const message = 'Created ' + credentials.length + ' houses. Save all names and keys now; the keys cannot be retrieved again.';
    showTeamsMessage(message);
    const refreshed = await loadTeams(true);
    if (!refreshed && getSecret()) showTeamsMessage(message + ' The roster could not be refreshed.');
  } catch (error) { showTeamsMessage(error.message, true); }
  finally { setTeamMutationPending(false); }
}

function onLogin() {
  document.getElementById('secret-input').value = '';
  document.getElementById('teams-message').classList.add('hidden'); loadTeams();
}

document.getElementById('login-button').addEventListener('click', () => submitLogin());
document.getElementById('team-form').addEventListener('submit', addTeam);
document.getElementById('bulk-team-form').addEventListener('submit', addTeams);
document.getElementById('named-team-form').addEventListener('submit', addNamedTeams);
document.getElementById('delete-all-teams').addEventListener('click', deleteAllTeams);
document.getElementById('reset-all-keys').addEventListener('click', resetAllKeys);
document.getElementById('refresh-teams').addEventListener('click', loadTeams);
document.getElementById('dismiss-key').addEventListener('click', clearTeamCredentials);
document.getElementById('toggle-key').addEventListener('click', () => {
  const key = document.getElementById('team-key');
  const bulk = !document.getElementById('bulk-credentials').classList.contains('hidden');
  const keys = bulk ? [...document.querySelectorAll('#batch-keys-body input')] : [key];
  const visible = keys.length > 0 && keys[0].type === 'password';
  keys.forEach(input => { input.type = visible ? 'text' : 'password'; });
  document.getElementById('toggle-key').textContent = (visible ? 'Hide' : 'Show') + (bulk ? ' all' : '');
  document.getElementById('toggle-key').setAttribute('aria-pressed', String(visible));
});
document.getElementById('copy-key').addEventListener('click', async () => {
  const bulk = !document.getElementById('bulk-credentials').classList.contains('hidden');
  let value = document.getElementById('team-key').value;
  if (bulk) {
    const rows = [...document.querySelectorAll('#batch-keys-body tr')];
    if (!rows.length) return;
    value = JSON.stringify(rows.map(row => ({
      name: row.querySelector('td').textContent,
      apiKey: row.querySelector('input').value
    })), null, 2);
  }
  if (!value) return;
  try {
    await navigator.clipboard.writeText(value);
    showTeamsMessage(bulk ? 'All house names and API keys copied as JSON. Save them securely and share each key privately.'
      : 'API key copied. Save it securely and share it privately with the house.');
  } catch { showTeamsMessage('Could not copy. Use Show and copy the key manually.', true); }
});
window.addEventListener('pagehide', clearTeamCredentials);
document.addEventListener('visibilitychange', () => { if (document.hidden) clearTeamCredentials(); });
