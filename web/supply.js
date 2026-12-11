import {
  h, button, field, formGrid, heading, section, dataTable, statusBadge, amount,
  integerValue, documentLines, note, keyValues, when, metric,
} from './ui.js';

function orders(ctx) { return ctx.state.supplyOrders || []; }
function sources(ctx) { return ctx.state.supplySources || []; }
function isOperator(ctx) { return ctx.can('operate'); }
function canRequest(ctx) { return isOperator(ctx) || ctx.user.role === 'cashier'; }
function sourceName(ctx, id) {
  return sources(ctx).find(source => source.id === id)?.name || ctx.label('locations', id);
}
function productLabel(ctx, id) {
  const product = ctx.state.products.find(item => item.id === id);
  return product ? `${product.sku} · ${product.name}` : id;
}
function currentOrder(ctx, id) {
  const order = orders(ctx).find(item => item.id === id);
  if (!order) ctx.toast('This outlet supply order is no longer available. Refresh current records.', 'error');
  return order;
}

function createSupply(ctx) {
  const warehouses = sources(ctx);
  const stores = ctx.state.locations.filter(location => location.active && location.kind === 'store'
    && (ctx.user.role !== 'cashier' || location.id === ctx.user.locationId));
  const warehouse = field('Source warehouse', {
    type: 'select', required: true,
    choices: [{ value: '', label: 'Choose a warehouse' }, ...warehouses.map(item => ({ value: item.id, label: `${item.code} · ${item.name}` }))],
  });
  const location = field('Outlet location', {
    type: 'select', required: true, disabled: ctx.user.role === 'cashier',
    value: ctx.user.role === 'cashier' ? ctx.user.locationId : '',
    choices: [...(ctx.user.role === 'cashier' ? [] : [{ value: '', label: 'Choose an outlet' }]), ...stores.map(item => ({ value: item.id, label: `${item.code} · ${item.name}` }))],
  });
  const description = field('Supply note', { type: 'textarea', maxLength: 200, hint: 'Optional instructions for warehouse operations.' });
  const lines = documentLines(ctx.state.products.filter(item => item.active), { kind: 'transfer' });
  ctx.commandForm({
    title: 'New supply order',
    description: 'Request products for an outlet. Submission does not reserve stock; warehouse operations must approve and dispatch the order.',
    body: [formGrid(warehouse, location), h('h3', {}, 'Requested products'), lines.node, description.node],
    wide: true, action: 'supply.create', submitLabel: 'Submit supply order',
    read: () => ({ sourceId: warehouse.input.value, locationId: location.input.value, lines: lines.read(), note: description.input.value.trim() }),
    success: 'Outlet supply request submitted.',
  });
}

function reviewSupply(ctx, id, action) {
  const order = currentOrder(ctx, id);
  if (!order) return;
  const approving = action === 'approve';
  const title = approving ? 'Approve & prepare' : 'Dispatch supply order';
  const explanation = approving
    ? 'Approve the requested lines and create a linked transfer pick list. Stock is not reserved or removed until dispatch.'
    : 'Dispatch all requested quantities. The transaction checks available stock for every line and moves it into transit atomically.';
  const rows = order.lines.map(line => {
    const product = ctx.state.products.find(item => item.id === line.productId);
    const balance = ctx.state.balances.find(item => item.locationId === order.sourceId && item.productId === line.productId);
    return { ...line, unit: product?.unit || 'units', available: balance?.quantity ?? 0 };
  });
  ctx.commandForm({
    title: `${title} ${order.number}`, description: explanation,
    body: [
      keyValues([['Source warehouse', sourceName(ctx, order.sourceId)], ['Outlet location', ctx.label('locations', order.locationId)], ['Order version', order.version]]),
      dataTable([
        { label: 'Product', render: line => productLabel(ctx, line.productId) },
        { label: 'Requested', numeric: true, render: line => `${amount(line.quantity)} ${line.unit}` },
        { label: 'On hand at source', numeric: true, render: line => `${amount(line.available)} ${line.unit}` },
      ], rows),
      note('On-hand amounts are a reviewed snapshot. Dispatch checks current stock again; another operation may use stock before this order ships.'),
    ],
    action: `supply.${action}`, version: order.version, submitLabel: title,
    read: () => ({ id }), reopen: () => reviewSupply(ctx, id, action),
    success: approving ? 'Supply approved and pick list prepared.' : 'Supply dispatched into transit.',
  });
}

function receiveSupply(ctx, id) {
  const order = currentOrder(ctx, id);
  if (!order) return;
  const inputs = order.lines.filter(line => line.quantity > line.received).map(line => {
    const product = ctx.state.products.find(item => item.id === line.productId);
    return {
      line,
      control: field(`Receive ${product?.sku || line.productId}`, {
        type: 'number', min: 0, max: line.quantity - line.received, step: 1, value: 0, required: true,
        hint: `${product?.name || 'Product'}: ${amount(line.quantity - line.received)} ${product?.unit || 'units'} still in transit; ${amount(line.received)} already received.`,
      }),
    };
  });
  ctx.commandForm({
    title: `Receive delivery ${order.number}`,
    description: 'Enter only quantities that arrived at the outlet in this delivery. A partial receipt keeps the remaining stock in transit.',
    body: [keyValues([['Outlet location', ctx.label('locations', order.locationId)], ['Order version', order.version]]), formGrid(...inputs.map(item => item.control))],
    action: 'supply.receive', version: order.version, submitLabel: 'Post outlet receipt',
    read: () => {
      const lines = inputs.map(({ line, control }) => ({
        productId: line.productId,
        quantity: integerValue(control.input, 'Received quantity', { maximum: line.quantity - line.received }),
      })).filter(line => line.quantity > 0);
      if (!lines.length) throw new Error('Enter a positive received quantity for at least one product.');
      return { id, lines };
    },
    reopen: () => receiveSupply(ctx, id), success: 'Outlet stock and receiving progress updated.',
  });
}

function cancelSupply(ctx, id) {
  const order = currentOrder(ctx, id);
  if (!order) return;
  const inTransit = ['dispatched', 'partial'].includes(order.status);
  const reason = field('Supply cancellation reason', { type: 'textarea', required: true, maxLength: 200 });
  ctx.commandForm({
    title: `${inTransit ? 'Cancel remainder' : 'Cancel supply order'} ${order.number}`,
    description: inTransit
      ? 'Previously received stock stays at the outlet. All remaining in-transit quantities return to the source warehouse in this atomic cancellation.'
      : 'Cancel this request before dispatch. Approval alone has not reserved or moved stock.',
    body: [note('This decision and its reason are recorded in the activity history.', 'warning'), reason.node],
    action: 'supply.cancel', version: order.version, submitLabel: 'Confirm supply cancellation',
    read: () => ({ id, reason: reason.input.value.trim() }), reopen: () => cancelSupply(ctx, id),
    success: 'Supply order cancelled and remaining transit reconciled.',
  });
}

function supplyDetail(ctx, id) {
  const order = currentOrder(ctx, id);
  if (!order) return;
  const actions = [];
  if (isOperator(ctx) && order.status === 'submitted') actions.push(button('Approve & prepare', () => reviewSupply(ctx, id, 'approve')));
  if (isOperator(ctx) && order.status === 'approved') actions.push(button('Dispatch supply order', () => reviewSupply(ctx, id, 'dispatch')));
  if (canRequest(ctx) && ['dispatched', 'partial'].includes(order.status)) actions.push(button('Receive delivery', () => receiveSupply(ctx, id)));
  const canCancel = canRequest(ctx) && ['submitted', 'approved', 'dispatched', 'partial'].includes(order.status)
    && (isOperator(ctx) || ['submitted', 'approved'].includes(order.status));
  if (canCancel) actions.push(button(['dispatched', 'partial'].includes(order.status) ? 'Cancel remainder' : 'Cancel supply order', () => cancelSupply(ctx, id), 'danger-secondary'));
  const relatedAudit = ctx.state.audit.filter(item => item.entityId === id);
  const rows = order.lines.map(line => {
    const product = ctx.state.products.find(item => item.id === line.productId);
    return { ...line, unit: product?.unit || 'units' };
  });
  ctx.showDialog({
    title: order.number, description: 'Outlet request, warehouse pick list and linked transfer receiving progress', wide: true,
    body: [
      h('div', { className: 'detail-top' }, statusBadge(order.status), h('span', { className: 'muted-text' }, `Version ${order.version}`)),
      keyValues([
        ['Source warehouse', sourceName(ctx, order.sourceId)], ['Outlet location', ctx.label('locations', order.locationId)],
        ['Linked transfer', order.transferId || 'Created after approval'], ['Created', when(order.createdAt)], ['Updated', when(order.updatedAt)],
        ['Supply note', order.note || '—'], ...(order.cancelReason ? [['Cancellation reason', order.cancelReason]] : []),
      ]),
      dataTable([
        { label: 'Product', render: line => productLabel(ctx, line.productId) },
        { label: 'Requested', numeric: true, render: line => `${amount(line.quantity)} ${line.unit}` },
        { label: 'Received', numeric: true, render: line => `${amount(line.received)} ${line.unit}` },
        { label: order.status === 'cancelled' ? 'Unreceived / cancelled' : 'Still expected', numeric: true, render: line => `${amount(line.quantity - line.received)} ${line.unit}` },
      ], rows),
      actions.length ? h('div', { className: 'detail-actions' }, actions) : note('This order is available for review. No action is available for your role in its current status.'),
      ...(order.status === 'approved' ? [note('The linked pick list does not reserve inventory. Available stock is checked when warehouse operations dispatch.')] : []),
      ...(ctx.user.role === 'cashier' && ['dispatched', 'partial'].includes(order.status) ? [note('Only warehouse operations can cancel remaining transit. You may receive quantities that arrived at your outlet.')] : []),
      section('Supply history', 'Actions on this order use the reviewed version and are recorded with the operator account.', dataTable([
        { label: 'When', render: row => when(row.at) }, { label: 'Action', key: 'action' }, { label: 'Summary', key: 'summary' },
      ], [...relatedAudit].reverse(), { emptyTitle: 'No visible supply activity', emptyText: 'Permitted activity will appear here after the next refresh.' })),
    ],
  });
}

export function renderSupply(ctx) {
  const records = orders(ctx);
  const activeStores = ctx.state.locations.filter(location => location.active && location.kind === 'store');
  const ready = sources(ctx).length > 0 && activeStores.length > 0 && ctx.state.products.some(product => product.active);
  const open = records.filter(order => !['received', 'cancelled'].includes(order.status));
  const inbound = records.filter(order => ['dispatched', 'partial'].includes(order.status));
  return h('div', { className: 'page' },
    heading('Outlet operations', 'Outlet supply orders', 'Request replenishment, prepare a warehouse pick list, and receive the delivery into outlet stock.',
      canRequest(ctx) ? [button('New supply order', () => createSupply(ctx), 'primary', { disabled: !ready })] : []),
    ...(!ready ? [note('An active source warehouse, an active outlet store and an active product are needed to request supply. Ask an administrator to complete Catalog first.', 'warning')] : []),
    h('div', { className: 'metrics' },
      metric('Open orders', amount(open.length), 'Submitted, approved or awaiting full receipt'),
      metric('Warehouse review', amount(records.filter(order => order.status === 'submitted').length), 'Requests waiting for an approval'),
      metric('Inbound deliveries', amount(inbound.length), 'Dispatched or partially received orders'),
      metric('Received orders', amount(records.filter(order => order.status === 'received').length), 'All requested products received at the outlet')),
    h('div', { className: 'workflow-strip' }, ['Submit request', 'Approve & prepare', 'Dispatch stock', 'Receive at outlet'].map((label, index) => h('span', {}, h('b', {}, index + 1), label))),
    section('Requests & deliveries', 'Warehouse operations review each request before dispatch. The outlet records the quantities that arrive.', dataTable([
      { label: 'Supply order', render: row => button(row.number, () => supplyDetail(ctx, row.id), 'text-link') },
      { label: 'Warehouse', render: row => sourceName(ctx, row.sourceId) },
      { label: 'Outlet', render: row => ctx.label('locations', row.locationId) },
      { label: 'Status', render: row => statusBadge(row.status) },
      { label: 'Product lines', numeric: true, render: row => amount(row.lines.length) },
      { label: 'Updated', render: row => when(row.updatedAt) },
    ], [...records].reverse(), {
      search: row => `${row.number} ${row.status} ${sourceName(ctx, row.sourceId)} ${ctx.label('locations', row.locationId)}`,
      emptyTitle: 'No outlet supply orders', emptyText: 'Submit a request to move products from a warehouse into an outlet through a reviewed transfer.',
    })),
  );
}
