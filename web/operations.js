import { h, button, field, checkbox, formGrid, heading, section, dataTable, statusBadge, amount, note, keyValues, metric, when, badge } from './ui.js';
import { catalogPage, locationChoices } from './catalog.js';
import { stockPage } from './stock.js';
import { purchasesPage, transfersPage, documentDetail } from './documents.js';
import { salesPage } from './sales.js';
import { renderSupply } from './supply.js';
import { renderRecipes } from './recipes.js';

function overviewPage(ctx) {
  const summary = ctx.state.summary;
  const net = Number(summary.salesTotal || 0) - Number(summary.refundTotal || 0);
  const setupItems = [
    { label: 'Define products', done: ctx.state.products.length > 0, detail: 'Set the base units and selling prices.', target: 'catalog' },
    { label: 'Add operating locations', done: ctx.state.locations.length > 0, detail: 'Separate stores and warehouses.', target: 'catalog' },
    { label: 'Record opening stock', done: ctx.state.movements.length > 0, detail: 'Post a physical count or an explained adjustment.', target: 'stock' },
  ];
  const emptyProject = !ctx.state.products.length && !ctx.state.locations.length && !ctx.state.suppliers.length && !ctx.state.sales.length && !ctx.state.purchases.length && !ctx.state.transfers.length;
  const sampleButton = ctx.can('admin') && emptyProject ? button('Try a sample inventory', () => ctx.commandForm({ title: 'Create sample inventory?', description: 'For a new, empty workspace only. This creates generic products, locations, one supplier and opening stock movements. It creates no accounts or passwords.', body: note('Use this only when you want sample business records in this local workspace.'), action: 'demo.seed', submitLabel: 'Create sample inventory', read: () => ({}), success: 'Sample inventory created. No accounts were added.' }), 'secondary') : null;
  const openPurchases = ctx.state.purchases.filter(item => ['draft', 'submitted', 'partial'].includes(item.status));
  const openTransfers = ctx.state.transfers.filter(item => ['draft', 'dispatched', 'partial'].includes(item.status));
  const activity = [...ctx.state.audit].reverse().slice(0, 8);
  return h('div', { className: 'page' }, heading('Operational overview', 'Everything in motion, in one place.', 'A current view of sales, stock and documents that still need attention.', sampleButton ? [sampleButton] : []),
    h('div', { className: 'metrics' }, metric('Net recorded sales', amount(net), `${amount(summary.refundTotal)} refunded`, 'coral'), metric('Low stock positions', amount(summary.lowStockCount), 'At or below the reorder point', 'teal'), metric('Open purchase orders', amount(summary.openPurchaseCount), 'Draft, submitted or partially received'), metric('In-transit quantity', amount(summary.inTransitQuantity), 'Dispatched and not yet received')),
    ctx.can('cost') ? h('div', { className: 'summary-band' }, h('span', {}, 'Stock carrying value', h('strong', {}, amount(summary.stockValue))), h('span', {}, 'Recorded purchase total', h('strong', {}, amount(summary.purchaseTotal))), h('span', {}, 'Current revision', h('strong', {}, ctx.state.revision))) : null,
    setupItems.some(item => !item.done) ? section('Get the workspace ready', 'Start with consistent records, then begin posting operations.', h('div', { className: 'readiness-grid' }, setupItems.map((item, index) => h('article', { className: `readiness-card ${item.done ? 'complete' : ''}` }, h('span', { className: 'step-number' }, item.done ? '✓' : index + 1), h('h3', {}, item.label), h('p', {}, item.detail), h('a', { className: 'text-link', href: `#${item.target}` }, item.done ? 'Review →' : 'Open →'))))) : null,
    h('div', { className: 'two-columns' }, ctx.user.role !== 'cashier' ? section('Receiving queue', 'Open documents that can require a next action.',
      dataTable([{ label: 'Document', render: row => button(row.number, () => documentDetail(ctx, row.kind, row.id), 'text-link') }, { label: 'Type', render: row => row.kind === 'purchase' ? 'Purchase' : 'Transfer' }, { label: 'Status', render: row => statusBadge(row.status) }], [...openPurchases.map(item => ({ ...item, kind: 'purchase' })), ...openTransfers.map(item => ({ ...item, kind: 'transfer' }))], { emptyTitle: 'No open receiving documents', emptyText: 'Purchases and transfers requiring action will appear here.' })) : section('Sales access', 'Your sales and stock are limited to your assigned store.', note('Use the sales desk to post items or review the original sale before a return.'), h('a', { href: '#sales', className: 'button primary' }, 'Open sales desk →')),
    section('Recent activity', 'The latest committed changes in your permitted scope.', h('ol', { className: 'activity-list' }, activity.length ? activity.map(item => h('li', {}, h('span', { className: 'activity-dot', 'aria-hidden': true }), h('div', {}, h('strong', {}, item.summary || item.action), h('small', {}, `${item.action} · ${when(item.at)}`)))) : h('li', {}, h('p', { className: 'muted-text' }, 'The first committed operation will appear here.'))))));
}

function reportsPage(ctx) {
  const reports = [
    ['stock', 'Stock positions', 'Current on-hand quantities by product and permitted location.'],
    ['sales', 'Sales & returns', 'Posted sales, original totals and recorded refunds.'],
    ['purchases', 'Purchase orders', 'Procurement documents and their receiving progress.'],
    ['movements', 'Stock movements', 'Signed quantity changes with their recorded references.'],
    ['audit', 'Business audit', 'The committed operations available in your current scope.'],
  ].filter(([key]) => key !== 'purchases' || ctx.user.role !== 'cashier');
  return h('div', { className: 'page' }, heading('Reporting', 'Take the records with you.', 'Download current, permission-scoped CSV reports directly from this local server.'),
    note('Exports use whole-number amounts and product base quantities. Text cells are protected by the server against spreadsheet formula interpretation.'),
    h('div', { className: 'report-grid' }, reports.map(([key, label, description], index) => h('article', { className: 'report-card' }, h('span', { className: 'report-number' }, `0${index + 1}`), h('h2', {}, label), h('p', {}, description), h('a', { href: `/api/export?report=${key}`, className: 'button secondary', download: `${key}.csv` }, '↓ Download CSV')))),
    section('Export scope', 'Reports use the permissions of the signed-in account at download time.', keyValues([['Account role', badge(ctx.user.role)], ['Location scope', ctx.user.locationId ? ctx.label('locations', ctx.user.locationId) : 'All permitted locations'], ['Current revision', ctx.state.revision]])));
}

function auditPage(ctx) {
  return h('div', { className: 'page' }, heading('Accountability', 'A history behind every change.', 'Only committed operations appear in the business audit. Account access changes are shown separately to administrators.'),
    section('Business audit', 'Search by action, reference, actor or summary.', dataTable([
      { label: 'Sequence', numeric: true, key: 'sequence' }, { label: 'When', render: row => when(row.at) }, { label: 'Action', render: row => badge(row.action) }, { label: 'Actor', key: 'actorId' }, { label: 'Record', key: 'entityId' }, { label: 'Summary', key: 'summary' },
    ], [...ctx.state.audit].reverse(), { search: row => `${row.action} ${row.actorId} ${row.entityId} ${row.summary}`, emptyTitle: 'No business operations yet', emptyText: 'Create or post a record to begin its audit trail.' })));
}

function accountForm(ctx, user) {
  const code = field('Account code', { required: true, minLength: 3, maxLength: 32, pattern: '[a-z0-9_\\-]{3,32}', value: user?.code || '', disabled: !!user, autocomplete: 'off', autocapitalize: 'none', spellcheck: false, hint: 'Lowercase letters, digits, hyphens and underscores.' });
  const role = field('Role', { type: 'select', value: user?.role || 'viewer', choices: ['admin', 'manager', 'warehouse', 'cashier', 'viewer'].map(value => ({ value, label: value[0].toUpperCase() + value.slice(1) })) });
  const location = field('Location scope', { type: 'select', value: user?.locationId || '', choices: [{ value: '', label: 'All permitted locations' }, ...ctx.state.locations.filter(item => item.active).map(item => ({ value: item.id, label: `${item.name} (${item.kind})` }))], hint: 'Cashiers require an active store. Viewers may be limited to one location.' });
  const password = field(user ? 'New password (optional)' : 'Initial password', { type: 'password', required: !user, minLength: 12, maxLength: 128, autocomplete: 'new-password', hint: user ? 'Leave blank to keep the password. A change revokes existing sessions.' : '12–128 characters. Share credentials outside this application.' });
  const enabled = checkbox('Account is enabled', user?.enabled ?? true);
  const permissions = note('Viewers read records. Cashiers sell, return items, order supplies and receive deliveries at their store. Warehouse operators manage stock and purchasing. Managers operate the business. Administrators also manage accounts.');
  function updateScope() {
    const selected = role.input.value;
    const scoped = ['viewer', 'cashier'].includes(selected);
    location.input.disabled = !scoped;
    location.input.required = selected === 'cashier';
    for (const option of location.input.options) {
      const item = ctx.state.locations.find(item => item.id === option.value);
      option.disabled = selected === 'cashier' && (!item || item.kind !== 'store');
    }
    if (!scoped) location.input.value = '';
    if (selected === 'cashier' && ctx.state.locations.find(item => item.id === location.input.value)?.kind !== 'store') location.input.value = '';
  }
  role.input.addEventListener('change', updateScope); updateScope();
  ctx.showDialog({ title: user ? `Manage ${user.code}` : 'Create local account', description: user?.id === ctx.user.id ? 'You are editing your own account. Access changes can end your current session.' : 'Permissions are enforced by the server on every request.', body: [formGrid(code, role, location, password), user ? enabled.node : null, permissions], submitLabel: user ? 'Save account' : 'Create account', onSubmit: async () => {
    const selectedLocation = ['viewer', 'cashier'].includes(role.input.value) ? location.input.value : '';
    if (role.input.value === 'cashier' && ctx.state.locations.find(item => item.id === selectedLocation)?.kind !== 'store') throw new Error('Assign the cashier to an active store.');
    const body = user ? { role: role.input.value, locationId: selectedLocation, enabled: enabled.input.checked, ...(password.input.value ? { password: password.input.value } : {}) } : { code: code.input.value.trim(), password: password.input.value, role: role.input.value, locationId: selectedLocation };
    await ctx.api(user ? `/api/users/${encodeURIComponent(user.id)}` : '/api/users', { method: user ? 'PATCH' : 'POST', body });
    password.input.value = '';
    ctx.closeDialog(true);
    ctx.toast('Account saved. Permissions and session changes take effect on the server.');
    await ctx.refresh();
  } });
}

function accountsPage(ctx) {
  const body = h('div', { className: 'page' }, heading('Administration', 'Access that matches the work.', 'Create local accounts and assign only the permissions each operator needs.', [button('＋ Local account', () => accountForm(ctx))]));
  const content = h('div', { className: 'loading-block', role: 'status' }, 'Loading local accounts…');
  body.append(content);
  ctx.api('/api/users').then(response => {
    if (!body.isConnected) return;
    const users = response.users || [];
    const accountLabel = id => users.find(user => user.id === id)?.code || id || '—';
    content.className = '';
    content.replaceChildren(section('Local accounts', 'No public registration. Passwords are never displayed.', dataTable([
      { label: 'Account', render: row => h('div', { className: 'cell-title' }, h('strong', {}, row.code), row.id === ctx.user.id ? h('small', {}, 'You') : null) },
      { label: 'Role', render: row => badge(row.role) }, { label: 'Location', render: row => row.locationId ? ctx.label('locations', row.locationId) : 'All permitted locations' }, { label: 'Status', render: row => statusBadge(row.enabled ? 'enabled' : 'disabled') },
      { label: 'Manage', render: row => button('Manage', () => accountForm(ctx, row), 'quiet small', { 'aria-label': `Manage account ${row.code}` }) },
    ], users, { search: row => `${row.code} ${row.role}` })), note('The final active administrator cannot be disabled or demoted. Password and access changes revoke old sessions.'),
    section('Account audit', 'Access changes are separate from business stock and sales activity.', dataTable([
      { label: 'Sequence', numeric: true, key: 'sequence' }, { label: 'When', render: row => when(row.at) }, { label: 'Action', render: row => badge(row.action) }, { label: 'Actor', render: row => accountLabel(row.actorId) }, { label: 'Account', render: row => accountLabel(row.userId) },
    ], [...(response.audit || [])].reverse())));
  }).catch(failure => { if (body.isConnected) content.replaceChildren(note(failure.message, 'warning'), button('Try again', () => ctx.render(), 'secondary')); });
  return body;
}

export const pages = {
  overview: { label: 'Overview', icon: '◫', render: overviewPage },
  catalog: { label: 'Catalog', icon: '▦', render: catalogPage },
  recipes: { label: 'Recipes & HPP', icon: '≋', render: renderRecipes, allowed: ctx => ctx.can('cost') && !(ctx.user.role === 'viewer' && ctx.user.locationId) },
  supply: { label: 'Outlet supply orders', icon: '⇆', render: renderSupply },
  stock: { label: 'Stock & counts', icon: '▤', render: stockPage },
  purchases: { label: 'Purchases', icon: '↙', render: purchasesPage, allowed: ctx => ctx.user.role !== 'cashier' },
  transfers: { label: 'Transfers', icon: '⇄', render: transfersPage, allowed: ctx => ctx.user.role !== 'cashier' },
  sales: { label: 'Sales & returns', icon: '▱', render: salesPage },
  reports: { label: 'Reports', icon: '↓', render: reportsPage },
  audit: { label: 'Activity', icon: '◷', render: auditPage },
  accounts: { label: 'Local accounts', icon: '♙', render: accountsPage, allowed: ctx => ctx.can('admin') },
};
