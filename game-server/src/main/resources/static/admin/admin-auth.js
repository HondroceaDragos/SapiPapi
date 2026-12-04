// Shared admin auth helper — included by all admin pages.
// Stores the admin secret in sessionStorage and attaches the login gate flow.

const STORAGE_KEY = 'admin_secret';

function getSecret() {
  return sessionStorage.getItem(STORAGE_KEY) || '';
}

async function verifySecret(secret) {
  try {
    const res = await fetch('/admin/status', { headers: { 'X-Admin-Secret': secret } });
    if (res.ok) return { ok: true };
    if (res.status === 429) {
      const retrySeconds = Number(res.headers.get('Retry-After'));
      const wait = Math.ceil(retrySeconds);
      const message = Number.isFinite(retrySeconds) && retrySeconds > 0
        ? `Too many requests. Try again in ${wait} ${wait === 1 ? 'second' : 'seconds'}.`
        : 'Too many requests. Please wait and try again.';
      return { ok: false, message };
    }
    return { ok: false, message: res.status === 401 || res.status === 403
      ? 'Invalid secret. Try again.' : 'Server unavailable. Please try again.' };
  } catch {
    return { ok: false, message: 'Could not reach the server. Please try again.' };
  }
}

function showLoginError(message) {
  const errorEl = document.getElementById('login-error');
  errorEl.textContent = message;
  errorEl.classList.remove('hidden');
}

async function submitLogin() {
  const input = document.getElementById('secret-input');
  const errorEl = document.getElementById('login-error');
  const secret = input.value.trim();
  if (!secret) return;
  const result = await verifySecret(secret);
  if (result.ok) {
    sessionStorage.setItem(STORAGE_KEY, secret);
    errorEl.textContent = 'Invalid secret. Try again.';
    errorEl.classList.add('hidden');
    document.getElementById('login-gate').classList.add('hidden');
    document.getElementById('app').classList.remove('hidden');
    if (typeof onLogin === 'function') onLogin(secret);
  } else {
    showLoginError(result.message);
    input.select();
  }
}

async function initAuth() {
  const secret = getSecret();
  if (secret) {
    const result = await verifySecret(secret);
    if (result.ok) {
      document.getElementById('login-gate').classList.add('hidden');
      document.getElementById('app').classList.remove('hidden');
      if (typeof onLogin === 'function') onLogin(secret);
    } else {
      showLoginError(result.message);
    }
  }
  document.getElementById('secret-input')?.addEventListener('keydown', e => {
    if (e.key === 'Enter') submitLogin();
  });
}

// Scripts are at end of body, so DOM is ready — call directly.
// Each page's inline script defines onLogin() before this file is included,
// so by the time initAuth() runs onLogin is already defined.
initAuth();
