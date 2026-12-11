import { h, button, field, checkbox, formGrid, heading, section, dataTable, statusBadge, amount, integerValue, note } from './ui.js';

export function locationChoices(ctx, { stores = false, empty = true } = {}) {
  return [...(empty ? [{ value: '', label: 'Choose a location' }] : []), ...ctx.state.locations.filter(item => item.active && (!stores || item.kind === 'store')).map(item => ({ value: item.id, label: `${item.code} · ${item.name}` }))];
}

export function productForm(ctx, id) {
  const product = ctx.state.products.find(item => item.id === id);
  if (id && !product) { ctx.toast('This product is no longer available.', 'error'); return; }
  const sku = field('SKU', { required: true, maxLength: 64, value: product?.sku || '', disabled: !!product, hint: product ? 'SKU stays fixed after creation.' : 'Use a unique product code.' });
  const name = field('Product name', { required: true, maxLength: 160, value: product?.name || '' });
  const unit = field('Base unit', { required: true, maxLength: 32, value: product?.unit || 'unit', hint: 'All quantities are whole numbers in this unit, such as g, ml or unit.' });
  const price = field('Selling price', { type: 'number', min: 0, step: 1, required: true, value: product?.price ?? 0 });
  const cost = field('Unit cost', { type: 'number', min: 0, step: 1, required: true, value: product?.cost ?? 0 });
  const reorder = field('Reorder point', { type: 'number', min: 0, step: 1, required: true, value: product?.reorderPoint ?? 0 });
  const active = checkbox('Product is active', product?.active ?? true);
  ctx.commandForm({ title: product ? `Edit ${product.sku}` : 'New product', description: 'Prices and costs use whole-number minor units. Existing sale lines keep their original prices.', body: [formGrid(sku, name, unit, price, cost, reorder), product ? active.node : null],
    action: product ? 'product.update' : 'product.create', version: product?.version, submitLabel: product ? 'Save product' : 'Create product',
    read: () => ({ ...(product ? { id: product.id, active: active.input.checked } : { sku: sku.input.value.trim() }), name: name.input.value.trim(), unit: unit.input.value.trim(), price: integerValue(price.input, 'Selling price'), cost: integerValue(cost.input, 'Unit cost'), reorderPoint: integerValue(reorder.input, 'Reorder point') }),
    reopen: () => productForm(ctx, id), success: 'Product saved.' });
}

function locationForm(ctx) {
  const code = field('Location code', { required: true, maxLength: 64 });
  const name = field('Location name', { required: true, maxLength: 160 });
  const kind = field('Location type', { type: 'select', choices: [{ value: 'warehouse', label: 'Warehouse' }, { value: 'store', label: 'Store' }] });
  ctx.commandForm({ title: 'New location', description: 'Stock balances and movements are tracked separately for each location.', body: formGrid(code, name, kind), action: 'location.create', submitLabel: 'Create location',
    read: () => ({ code: code.input.value.trim(), name: name.input.value.trim(), kind: kind.input.value }), success: 'Location created.' });
}

function supplierForm(ctx) {
  const code = field('Supplier code', { required: true, maxLength: 64 });
  const name = field('Supplier name', { required: true, maxLength: 160 });
  ctx.commandForm({ title: 'New supplier', description: 'Use project-local business codes. Contact details are not required.', body: formGrid(code, name), action: 'supplier.create', submitLabel: 'Create supplier', read: () => ({ code: code.input.value.trim(), name: name.input.value.trim() }), success: 'Supplier created.' });
}

export function catalogPage(ctx) {
  const mutate = ctx.can('operate');
  const cost = ctx.can('cost');
  const columns = [
    { label: 'Product', render: row => h('div', { className: 'cell-title' }, h('strong', {}, row.name), h('small', {}, row.sku)) },
    { label: 'Unit', key: 'unit' }, { label: 'Price', numeric: true, render: row => amount(row.price) },
    ...(cost ? [{ label: 'Cost', numeric: true, render: row => amount(row.cost) }] : []),
    { label: 'Reorder at', numeric: true, render: row => amount(row.reorderPoint) },
    { label: 'Status', render: row => statusBadge(row.active ? 'active' : 'disabled') },
    ...(mutate ? [{ label: 'Manage', render: row => button('Edit', () => productForm(ctx, row.id), 'quiet small', { 'aria-label': `Edit ${row.name}` }) }] : []),
  ];
  return h('div', { className: 'page' }, heading('Workspace foundations', 'Catalog & locations', 'Keep product definitions, receiving locations and suppliers consistent.', mutate ? [button('＋ New product', () => productForm(ctx))] : []),
    note('All monetary amounts are whole-number minor units. Quantities use each product’s base unit.'),
    section('Products', `${ctx.state.products.length} product definitions`, dataTable(columns, ctx.state.products, { search: row => `${row.sku} ${row.name}`, emptyTitle: 'Start with a product', emptyText: 'Products connect purchasing, stock and sales.' })),
    h('div', { className: 'two-columns' }, section('Locations', 'Warehouses hold stock; stores can also post sales.', mutate ? h('div', { className: 'section-actions' }, button('＋ Add location', () => locationForm(ctx), 'secondary small')) : null,
      dataTable([{ label: 'Location', render: row => h('div', { className: 'cell-title' }, h('strong', {}, row.name), h('small', {}, row.code)) }, { label: 'Type', render: row => statusBadge(row.kind) }, { label: 'Status', render: row => statusBadge(row.active ? 'active' : 'disabled') }], ctx.state.locations)),
    ctx.user.role === 'cashier' ? null : section('Suppliers', 'Supplier records used on purchase orders.', mutate ? h('div', { className: 'section-actions' }, button('＋ Add supplier', () => supplierForm(ctx), 'secondary small')) : null,
      dataTable([{ label: 'Supplier', render: row => h('div', { className: 'cell-title' }, h('strong', {}, row.name), h('small', {}, row.code)) }, { label: 'Status', render: row => statusBadge(row.active ? 'active' : 'disabled') }], ctx.state.suppliers))));
}

export function readiness(ctx, needsSupplier = false) {
  if (!ctx.state.products.some(item => item.active) || !ctx.state.locations.some(item => item.active) || (needsSupplier && !ctx.state.suppliers.some(item => item.active))) {
    return note('Add active products, locations' + (needsSupplier ? ' and a supplier' : '') + ' in Catalog before creating this document.', 'warning');
  }
  return null;
}
