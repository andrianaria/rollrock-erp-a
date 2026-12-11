import { h, button, field, formGrid, heading, section, dataTable, statusBadge, amount, integerValue, documentLines, note, keyValues, when } from './ui.js';
import { locationChoices, readiness } from './catalog.js';

function purchaseForm(ctx) {
  const supplier = field('Supplier', { type: 'select', required: true, choices: [{ value: '', label: 'Choose a supplier' }, ...ctx.state.suppliers.filter(item => item.active).map(item => ({ value: item.id, label: `${item.code} · ${item.name}` }))] });
  const location = field('Receiving location', { type: 'select', required: true, choices: locationChoices(ctx) });
  const lines = documentLines(ctx.state.products.filter(item => item.active));
  ctx.commandForm({ title: 'New purchase order', description: 'Create a draft first. Submitting authorizes receiving; creating a draft does not change stock.', body: [formGrid(supplier, location), h('h3', {}, 'Order lines'), lines.node], wide: true,
    action: 'purchase.create', submitLabel: 'Create draft', read: () => ({ supplierId: supplier.input.value, locationId: location.input.value, lines: lines.read() }), success: 'Purchase draft created.' });
}

function transferForm(ctx) {
  const from = field('From location', { type: 'select', required: true, choices: locationChoices(ctx) });
  const to = field('To location', { type: 'select', required: true, choices: locationChoices(ctx) });
  const lines = documentLines(ctx.state.products.filter(item => item.active), { kind: 'transfer' });
  ctx.commandForm({ title: 'New stock transfer', description: 'Drafts do not move stock. Dispatch removes the source quantities and records them in transit.', body: [formGrid(from, to), h('h3', {}, 'Transfer lines'), lines.node], wide: true,
    action: 'transfer.create', submitLabel: 'Create draft', read: () => { if (from.input.value === to.input.value) throw new Error('Choose two different locations.'); return { fromId: from.input.value, toId: to.input.value, lines: lines.read() }; }, success: 'Transfer draft created.' });
}

function transition(ctx, kind, id, action) {
  const collection = kind === 'purchase' ? 'purchases' : 'transfers';
  const record = ctx.state[collection].find(item => item.id === id);
  if (!record) { ctx.toast('The document is no longer available.', 'error'); return; }
  const verb = action === 'submit' ? 'Submit purchase order' : 'Dispatch transfer';
  const description = action === 'submit' ? 'After submission, this order can be received in one or more deliveries.' : 'The source quantities will leave on-hand stock and remain in transit until received or cancelled.';
  ctx.commandForm({ title: `${verb} ${record.number}`, description, body: keyValues([['Document', record.number], ['Version', record.version], ['Lines', record.lines.length]]), action: `${kind}.${action}`, version: record.version, submitLabel: verb, read: () => ({ id }), reopen: () => transition(ctx, kind, id, action) });
}

function receiveForm(ctx, kind, id) {
  const record = ctx.state[kind === 'purchase' ? 'purchases' : 'transfers'].find(item => item.id === id);
  if (!record) return;
  const remaining = record.lines.filter(line => line.quantity > line.received);
  const inputs = remaining.map(line => {
    const product = ctx.state.products.find(item => item.id === line.productId);
    const control = field(`${product?.sku || line.productId} · ${product?.name || 'Product'}`, { type: 'number', min: 0, max: line.quantity - line.received, step: 1, value: 0, required: true, hint: `${amount(line.quantity - line.received)} ${product?.unit || 'units'} still expected; ${amount(line.received)} received so far.` });
    return { line, control };
  });
  ctx.commandForm({ title: `Receive ${record.number}`, description: 'Enter only what arrived in this delivery. Partial receiving keeps the remaining quantities open.', body: [keyValues([['Receiving at', ctx.label('locations', kind === 'purchase' ? record.locationId : record.toId)], ['Document version', record.version]]), formGrid(...inputs.map(item => item.control))],
    action: `${kind}.receive`, version: record.version, submitLabel: 'Post receipt', read: () => {
      const lines = inputs.map(({ line, control }) => ({ productId: line.productId, quantity: integerValue(control.input, 'Received quantity', { maximum: line.quantity - line.received }) })).filter(line => line.quantity > 0);
      if (!lines.length) throw new Error('Enter a positive quantity for at least one product.');
      return { id, lines };
    }, reopen: () => receiveForm(ctx, kind, id), success: 'Receipt posted to stock.' });
}

function cancelForm(ctx, kind, id) {
  const record = ctx.state[kind === 'purchase' ? 'purchases' : 'transfers'].find(item => item.id === id);
  if (!record) return;
  if (kind === 'purchase' && (!['draft', 'submitted'].includes(record.status) || record.lines.some(line => line.received > 0))) {
    ctx.toast('Purchase orders can be cancelled only before the first receipt.', 'error');
    return;
  }
  const reason = field('Cancellation reason', { type: 'textarea', required: true, maxLength: 500 });
  ctx.commandForm({ title: `Cancel ${record.number}`, description: kind === 'transfer' ? 'Already received quantities stay at the destination. The remaining in-transit stock returns to its source.' : 'A draft or submitted purchase order can be cancelled only before its first receipt. No stock is changed.', body: [note('This cancellation is recorded in the history.', 'warning'), reason.node], action: `${kind}.cancel`, version: record.version, submitLabel: 'Confirm cancellation', read: () => ({ id, reason: reason.input.value.trim() }), reopen: () => cancelForm(ctx, kind, id), success: 'Document cancelled.' });
}

export function documentDetail(ctx, kind, id) {
  const record = ctx.state[kind === 'purchase' ? 'purchases' : 'transfers'].find(item => item.id === id);
  if (!record) return;
  const purchase = kind === 'purchase';
  const linkedOrder = !purchase && ctx.state.supplyOrders.find(order => order.transferId === id);
  const actions = [];
  if (linkedOrder) {
    actions.push(button('Open outlet supply orders', () => { ctx.closeDialog(); ctx.go('supply'); }, 'secondary'));
  } else if (ctx.can('operate')) {
    if (record.status === 'draft') actions.push(button(purchase ? 'Submit order' : 'Dispatch stock', () => transition(ctx, kind, id, purchase ? 'submit' : 'dispatch')));
    if (['submitted', 'dispatched', 'partial'].includes(record.status)) actions.push(button('Receive delivery', () => receiveForm(ctx, kind, id)));
    const cancellable = purchase ? ['draft', 'submitted'].includes(record.status) && record.lines.every(line => line.received === 0) : ['draft', 'dispatched', 'partial'].includes(record.status);
    if (cancellable) actions.push(button(purchase ? 'Cancel order' : 'Cancel remainder', () => cancelForm(ctx, kind, id), 'danger-secondary'));
  }
  ctx.showDialog({ title: record.number, description: purchase ? 'Purchase order and receiving progress' : 'Stock transfer and receiving progress', wide: true, body: [
    h('div', { className: 'detail-top' }, statusBadge(record.status), h('span', { className: 'muted-text' }, `Version ${record.version}`)),
    keyValues(purchase ? [['Supplier', ctx.label('suppliers', record.supplierId)], ['Receiving location', ctx.label('locations', record.locationId)], ['Created', when(record.createdAt)], ['Last updated', when(record.updatedAt)], ['Total', amount(record.total)]] : [['From', ctx.label('locations', record.fromId)], ['To', ctx.label('locations', record.toId)], ['Created', when(record.createdAt)], ['Last updated', when(record.updatedAt)]]),
    dataTable([{ label: 'Product', render: line => ctx.label('products', line.productId) }, { label: 'Ordered', numeric: true, render: line => amount(line.quantity) }, { label: 'Received', numeric: true, render: line => amount(line.received) }, { label: 'Remaining', numeric: true, render: line => amount(line.quantity - line.received) }, ...(purchase ? [{ label: 'Unit cost', numeric: true, render: line => amount(line.unitPrice) }] : [])], record.lines),
    actions.length ? h('div', { className: 'detail-actions' }, actions) : note('This document is available for review. No further action is available in its current status.'),
  ] });
}

export function purchasesPage(ctx) {
  return h('div', { className: 'page' }, heading('Procurement', 'From order to receipt.', 'Create, submit and receive purchase orders without losing sight of partial deliveries.', ctx.can('operate') ? [button('＋ Purchase order', () => purchaseForm(ctx))] : []), readiness(ctx, true),
    h('div', { className: 'workflow-strip' }, ['Draft', 'Submit', 'Receive partially', 'Complete'].map((text, index) => h('span', {}, h('b', {}, index + 1), text))),
    section('Purchase orders', 'Open a document to review quantities and perform its next action.', dataTable([
      { label: 'Order', render: row => button(row.number, () => documentDetail(ctx, 'purchase', row.id), 'text-link') }, { label: 'Supplier', render: row => ctx.label('suppliers', row.supplierId) }, { label: 'Location', render: row => ctx.label('locations', row.locationId) },
      { label: 'Status', render: row => statusBadge(row.status) }, { label: 'Total', numeric: true, render: row => amount(row.total) }, { label: 'Updated', render: row => when(row.updatedAt) },
    ], [...ctx.state.purchases].reverse(), { search: row => `${row.number} ${row.status} ${ctx.label('suppliers', row.supplierId)} ${ctx.label('locations', row.locationId)}`, emptyTitle: 'No purchase orders yet', emptyText: 'Create your first draft to plan incoming stock.' })));
}

export function transfersPage(ctx) {
  return h('div', { className: 'page' }, heading('Stock logistics', 'Move stock with a trail.', 'Track each movement from the source through transit to its destination.', ctx.can('operate') ? [button('＋ Stock transfer', () => transferForm(ctx))] : []), readiness(ctx),
    h('div', { className: 'workflow-strip' }, ['Draft', 'Dispatch', 'Receive partially', 'Complete'].map((text, index) => h('span', {}, h('b', {}, index + 1), text))),
    section('Transfers', 'Dispatched quantities are in transit until the destination receives them.', dataTable([
      { label: 'Transfer', render: row => button(row.number, () => documentDetail(ctx, 'transfer', row.id), 'text-link') }, { label: 'From', render: row => ctx.label('locations', row.fromId) }, { label: 'To', render: row => ctx.label('locations', row.toId) },
      { label: 'Status', render: row => statusBadge(row.status) }, { label: 'Lines', numeric: true, render: row => row.lines.length }, { label: 'Updated', render: row => when(row.updatedAt) },
    ], [...ctx.state.transfers].reverse(), { search: row => `${row.number} ${row.status} ${ctx.label('locations', row.fromId)} ${ctx.label('locations', row.toId)}`, emptyTitle: 'No transfers yet', emptyText: 'Use a transfer to move available stock between two locations.' })));
}
