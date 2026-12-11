import { h, button, field, note, heading, badge } from './ui.js';
import { pages } from './operations.js';

const app = document.getElementById('app');
const dialog = document.getElementById('dialog');
const notifications = document.getElementById('notifications');
let status = null;
let state = null;
let page = location.hash.slice(1) || 'overview';
let modal = null;
let refreshPending = false;
const cart = { locationId: '', paymentMethod: 'cash', lines: [] };
const commandAttempts = new Map();

class APIError extends Error {
  constructor(message, code, statusCode) { super(message); this.code = code; this.statusCode = statusCode; }
}

export function requestId() {
  if (globalThis.crypto?.randomUUID) return crypto.randomUUID();
  if (!globalThis.crypto?.getRandomValues) throw new Error('A browser with secure random number support is required.');
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 15) | 64;
  bytes[8] = (bytes[8] & 63) | 128;
  const text = [...bytes].map(value => value.toString(16).padStart(2, '0')).join('');
  return `${text.slice(0, 8)}-${text.slice(8, 12)}-${text.slice(12, 16)}-${text.slice(16, 20)}-${text.slice(20)}`;
}

async function api(path, { method = 'GET', body, authenticated = true } = {}) {
  const headers = { Accept: 'application/json' };
  if (method !== 'GET') {
    headers['Content-Type'] = 'application/json';
    headers['X-Request-ID'] = requestId();
    if (authenticated && status?.csrfToken) headers['X-CSRF-Token'] = status.csrfToken;
  }
  let response;
  try {
    response = await fetch(path, { method, headers, credentials: 'same-origin', cache: 'no-store', ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
  } catch {
    throw new APIError('The local server could not be reached. Your form is still here. Retry unchanged to reuse the same command ID.', 'network', 0);
  }
  let data;
  try { data = await response.json(); }
  catch { throw new APIError('The server returned an unreadable response. Refresh before continuing.', 'response', response.status); }
  if (!response.ok) {
    if (response.status === 401 && authenticated) {
      closeDialog(true);
      status = { initialized: true, authenticated: false };
      state = null;
      cart.lines = [];
      commandAttempts.clear();
      render();
      toast('Your session ended. Sign in again.', 'error');
    }
    throw new APIError(data.error?.message || 'The request was rejected.', data.error?.code || 'request', response.status);
  }
  return data;
}

function toast(message, tone = '') {
  const item = h('div', { className: `toast ${tone}`, role: tone === 'error' ? 'alert' : 'status' }, h('span', {}, message));
  item.append(button('Dismiss', () => item.remove(), 'quiet small', { 'aria-label': 'Dismiss notification' }));
  notifications.append(item);
  while (notifications.childElementCount > 2) notifications.firstElementChild.remove();
  setTimeout(() => item.remove(), 7000);
}

function closeDialog(force = false) {
  if (!modal) return true;
  if (!force && modal.busy) return false;
  if (!force && modal.dirty && !confirm('Discard the unsaved changes in this form?')) return false;
  const opener = modal.opener;
  modal = null;
  dialog.close();
  dialog.replaceChildren();
  if (opener?.isConnected) opener.focus();
  return true;
}

dialog.addEventListener('cancel', event => { event.preventDefault(); closeDialog(); });
dialog.addEventListener('click', event => { if (event.target === dialog) closeDialog(); });

function showDialog({ title, description, body, onSubmit, submitLabel = 'Save', wide = false }) {
  if (!closeDialog()) return null;
  const current = { opener: document.activeElement, dirty: false, busy: false };
  modal = current;
  dialog.className = wide ? 'wide-dialog' : '';
  const error = h('div', { className: 'form-error', role: 'alert', hidden: true });
  const fields = h('fieldset', { className: 'dialog-fields' }, body);
  const cancel = button(onSubmit ? 'Cancel' : 'Close', () => closeDialog(), 'secondary');
  const submit = onSubmit ? h('button', { type: 'submit', className: 'button primary' }, submitLabel) : null;
  const form = h('form', {}, h('header', { className: 'dialog-heading' }, h('h2', { id: 'dialog-title', tabIndex: -1 }, title), description ? h('p', {}, description) : null), error, fields,
    h('footer', { className: 'dialog-footer' }, cancel, submit));
  form.addEventListener('input', () => { current.dirty = true; });
  form.addEventListener('change', () => { current.dirty = true; });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (!onSubmit || current.busy || !form.reportValidity()) return;
    current.busy = true;
    fields.disabled = true;
    submit.disabled = true;
    cancel.disabled = true;
    submit.textContent = 'Working…';
    error.hidden = true;
    try { await onSubmit({ error, current }); }
    catch (failure) {
      if (modal === current) {
        error.replaceChildren(h('strong', {}, failure.code === 'conflict' ? 'This action conflicts with the current records.' : 'Could not complete the action.'), h('p', {}, failure.message));
        error.hidden = false;
        error.scrollIntoView({ block: 'nearest' });
      }
    } finally {
      current.busy = false;
      fields.disabled = false;
      submit.disabled = false;
      cancel.disabled = false;
      submit.textContent = submitLabel;
    }
  });
  dialog.replaceChildren(form);
  dialog.showModal();
  (form.querySelector('input:not([disabled]),select:not([disabled]),textarea:not([disabled])') || form.querySelector('h2')).focus();
  return { error, current };
}

function commandForm(options) {
  return showDialog({ ...options, onSubmit: async ({ error, current }) => {
    const payload = options.read();
    const identity = JSON.stringify({ action: options.action, payload, expectedVersion: options.version });
    if (!commandAttempts.has(identity)) commandAttempts.set(identity, { requestId: requestId(), action: options.action, payload, ...(options.version === undefined ? {} : { expectedVersion: options.version }) });
    let result;
    try { result = await api('/api/commands', { method: 'POST', body: commandAttempts.get(identity) }); }
    catch (failure) {
      if (failure.code === 'network' || failure.code === 'response') current.dirty = true;
      if (failure.code === 'conflict') {
        // Keep the original base version and every entered value until the operator explicitly reloads.
        error.replaceChildren(h('strong', {}, 'This action conflicts with the current records.'), h('p', {}, failure.message),
          button(options.reopen ? 'Reload this form' : 'Refresh current records', async () => {
            if (options.reopen && !confirm('Discard this form and reload the latest record?')) return;
            try {
              await refresh(false);
              if (options.reopen) { closeDialog(true); options.reopen(); }
              else toast('Current records refreshed. Your form is unchanged; check it before retrying.');
            }
            catch (refreshError) { toast(refreshError.message, 'error'); }
          }, 'secondary small'));
        error.hidden = false;
        return;
      }
      throw failure;
    }
    commandAttempts.delete(identity);
    options.onSuccess?.(result);
    closeDialog(true);
    toast(result.replay ? 'Previously completed action confirmed; nothing was applied twice.' : options.success || result.message || 'Action completed.');
    try { await refresh(false); }
    catch (failure) { toast(`The action was saved. ${failure.message}`, 'error'); }
  } });
}

function normalize(view) {
  for (const key of ['locations', 'products', 'suppliers', 'purchases', 'transfers', 'sales', 'balances', 'movements', 'audit', 'supplyOrders', 'supplySources', 'recipes', 'recipeCosts', 'ingredientCosts']) view[key] ||= [];
  view.summary ||= {};
  return view;
}

async function refresh(recheck = true) {
  if (refreshPending) return;
  refreshPending = true;
  document.querySelectorAll('[data-refresh]').forEach(control => { control.disabled = true; });
  try {
    if (recheck) status = await api('/api/status', { authenticated: false });
    if (status.authenticated) state = normalize(await api('/api/state'));
    else state = null;
    render();
  } finally {
    refreshPending = false;
    document.querySelectorAll('[data-refresh]').forEach(control => { control.disabled = false; });
  }
}

const context = {
  get user() { return status?.user; },
  get state() { return state; },
  cart, api, toast, refresh, showDialog, commandForm, closeDialog,
  render: () => render(),
  go: destination => { location.hash = destination; },
  can: permission => {
    const role = status?.user?.role;
    if (permission === 'admin') return role === 'admin';
    if (permission === 'operate') return ['admin', 'manager', 'warehouse'].includes(role);
    if (permission === 'sell') return ['admin', 'manager', 'cashier'].includes(role);
    if (permission === 'cost') return role !== 'cashier';
    return false;
  },
  label: (collection, id) => state?.[collection]?.find(item => item.id === id)?.name || id || '—',
};

function brand() { return h('div', { className: 'brand' }, h('img', { src: '/mark.svg', alt: '', width: 37, height: 37 }), h('div', {}, h('strong', {}, 'Roll&Rock'), h('span', {}, 'LOCAL OPERATIONS'))); }

function renderAuth() {
  const setup = !status?.initialized;
  const code = field('Account code', { required: true, minLength: 3, maxLength: 32, pattern: '[a-z0-9_\\-]{3,32}', autocomplete: 'username', autocapitalize: 'none', spellcheck: false, hint: '3–32 lowercase letters, numbers, hyphens or underscores.' });
  const password = field('Password', { type: 'password', required: true, minLength: 12, maxLength: 128, autocomplete: setup ? 'new-password' : 'current-password', hint: setup ? 'Use 12–128 characters. No password is supplied with this application.' : undefined });
  const confirmation = setup ? field('Confirm password', { type: 'password', required: true, minLength: 12, maxLength: 128, autocomplete: 'new-password' }) : null;
  const bootstrap = setup ? field('One-use setup code', { type: 'password', required: true, autocomplete: 'off', hint: 'Enter the code printed by this local server in your terminal.' }) : null;
  const error = h('div', { className: 'form-error', role: 'alert', hidden: true });
  const submit = h('button', { type: 'submit', className: 'button primary full' }, setup ? 'Create local administrator' : 'Sign in');
  const fields = h('fieldset', { className: 'auth-fields' }, code.node, password.node, confirmation?.node, bootstrap?.node);
  const form = h('form', {}, error, fields, submit);
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    if (setup && password.input.value !== confirmation.input.value) {
      error.replaceChildren('Passwords must match.'); error.hidden = false; confirmation.input.focus(); return;
    }
    fields.disabled = true; submit.disabled = true; error.hidden = true;
    submit.textContent = setup ? 'Creating administrator…' : 'Signing in…';
    try {
      const response = await api(setup ? '/api/setup' : '/api/login', { method: 'POST', authenticated: false, body: { code: code.input.value.trim(), password: password.input.value, ...(setup ? { bootstrapCode: bootstrap.input.value.trim() } : {}) } });
      status = { initialized: true, authenticated: true, user: response.user, csrfToken: response.csrfToken };
      state = normalize(await api('/api/state'));
      password.input.value = ''; if (confirmation) confirmation.input.value = ''; if (bootstrap) bootstrap.input.value = '';
      render();
    } catch (failure) {
      error.replaceChildren(failure.message); error.hidden = false;
      if (failure.code === 'conflict') toast('Setup may already be complete. Reload to sign in.', 'error');
    } finally { fields.disabled = false; submit.disabled = false; submit.textContent = setup ? 'Create local administrator' : 'Sign in'; }
  });
  app.replaceChildren(h('main', { id: 'main', className: 'auth-layout' }, h('section', { className: 'auth-story' }, brand(), h('div', {}, h('p', { className: 'eyebrow' }, 'One place. Every movement.'), h('h1', {}, 'A clear view of your daily operations.'), h('p', {}, 'Purchasing, inventory and sales, connected through one local stock ledger.'), h('div', { className: 'auth-features' }, ['Track stock across locations', 'Receive and return with a history', 'Keep access under your control'].map((text, index) => h('div', {}, h('span', {}, `0${index + 1}`), text)))), h('small', {}, 'Runs on this device · No external services')), h('section', { className: 'auth-card' }, h('p', { className: 'eyebrow' }, setup ? 'First-time setup' : 'Welcome back'), h('h2', {}, setup ? 'Make it your workspace.' : 'Sign in to operations.'), h('p', {}, setup ? 'Create the first administrator. Additional accounts are managed inside the workspace.' : 'Use a local account created by your administrator.'), form,
    button('Check server status again', () => refresh().catch(failure => toast(failure.message, 'error')), 'quiet small'))));
}

function render() {
  if (!status?.authenticated || !state) { renderAuth(); return; }
  const available = Object.entries(pages).filter(([, value]) => !value.allowed || value.allowed(context));
  if (!available.some(([key]) => key === page)) page = 'overview';
  const current = pages[page];
  const main = h('main', { id: 'main', className: 'main-content' });
  const refreshButton = button('↻ Refresh', () => refresh().catch(failure => toast(failure.message, 'error')), 'secondary small', { 'data-refresh': true });
  const logout = button('Sign out', async () => {
    if (!closeDialog()) return;
    if (cart.lines.length && !confirm('Sign out and discard the current unsaved cart?')) return;
    logout.disabled = true;
    try { await api('/api/logout', { method: 'POST', body: {} }); status = { initialized: true, authenticated: false }; state = null; cart.lines = []; commandAttempts.clear(); render(); }
    catch (failure) { toast(failure.message, 'error'); logout.disabled = false; }
  }, 'quiet small');
  const sidebar = h('aside', { className: 'sidebar' }, brand(), h('p', { className: 'nav-label' }, 'WORKSPACE'),
    h('nav', { 'aria-label': 'Main navigation' }, available.map(([key, value]) => h('a', { href: `#${key}`, className: `nav-item ${key === page ? 'selected' : ''}`, 'aria-current': key === page ? 'page' : null }, h('span', { className: 'nav-icon', 'aria-hidden': true }, value.icon), value.label))),
    h('div', { className: 'sidebar-foot' }, h('span', { className: 'connection-dot' }), h('div', {}, h('strong', {}, 'Local workspace'), h('small', {}, 'Your server, your records'))));
  const scope = status.user.locationId ? context.label('locations', status.user.locationId) : 'All permitted locations';
  const topbar = h('header', { className: 'topbar' }, h('div', { className: 'workspace-context' }, h('strong', {}, current.label), h('span', {}, scope)), h('div', { className: 'topbar-actions' }, h('span', { className: 'revision' }, `Revision ${state.revision}`), refreshButton, h('div', { className: 'account-summary' }, h('strong', {}, status.user.code), badge(status.user.role)), logout));
  app.replaceChildren(h('div', { className: 'app-shell' }, sidebar, h('div', { className: 'workspace' }, topbar, main, h('footer', { className: 'workspace-footer' }, 'Roll&Rock Operations', h('span', {}, 'Amounts are whole-number minor units · Quantities use the product base unit')))));
  try { main.replaceChildren(current.render(context)); }
  catch (failure) { main.replaceChildren(heading('Workspace', 'This view could not be displayed.', 'Refresh the latest data and try again.'), note(failure.message, 'warning')); }
}

window.addEventListener('hashchange', () => { page = location.hash.slice(1) || 'overview'; if (state) render(); });
window.addEventListener('beforeunload', event => { if (modal?.dirty || cart.lines.length) { event.preventDefault(); event.returnValue = ''; } });
refresh().catch(failure => {
  app.replaceChildren(h('main', { id: 'main', className: 'boot-screen' }, h('h1', {}, 'The local workspace is unavailable.'), h('p', {}, failure.message), button('Try again', () => location.reload())));
});
