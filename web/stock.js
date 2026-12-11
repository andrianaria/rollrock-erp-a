import { h, button, field, formGrid, heading, section, dataTable, amount, integerValue, note, when, badge } from './ui.js';
import { locationChoices, readiness } from './catalog.js';

function productChoices(ctx) { return [{ value: '', label: 'Choose a product' }, ...ctx.state.products.filter(item => item.active).map(item => ({ value: item.id, label: `${item.sku} · ${item.name}` }))]; }

function adjustForm(ctx) {
  const location = field('Location', { type: 'select', required: true, choices: locationChoices(ctx) });
  const product = field('Product', { type: 'select', required: true, choices: productChoices(ctx) });
  const quantity = field('Quantity change', { type: 'number', step: 1, required: true, hint: 'Positive adds stock; negative removes stock. Zero is not allowed.' });
  const reason = field('Reason', { type: 'textarea', required: true, maxLength: 500, wide: true });
  ctx.commandForm({ title: 'Adjust stock', description: 'Record a correction with a reason. Stock cannot become negative.', body: formGrid(location, product, quantity, reason), action: 'stock.adjust', submitLabel: 'Record adjustment', read: () => ({ locationId: location.input.value, productId: product.input.value, quantity: integerValue(quantity.input, 'Quantity change', { minimum: -Number.MAX_SAFE_INTEGER, nonzero: true }), reason: reason.input.value.trim() }), success: 'Stock adjustment recorded.' });
}

function countForm(ctx) {
  const baseRevision = ctx.state.revision;
  const location = field('Location', { type: 'select', required: true, choices: locationChoices(ctx), hint: 'Choose a location before entering the physical quantities.' });
  const reason = field('Count reference / reason', { required: true, maxLength: 500 });
  const rows = [];
  const list = h('div', { className: 'count-lines' });
  const baseProducts = ctx.state.products.filter(item => item.active);
  const baseBalances = ctx.state.balances.map(item => ({ ...item }));
  function showLines() {
    if (rows.some(row => row.input.value !== '') && !confirm('Changing the location clears the quantities entered for this count. Continue?')) { location.input.value = location.input.dataset.previous || ''; return; }
    location.input.dataset.previous = location.input.value;
    rows.length = 0;
    list.replaceChildren();
    if (!location.input.value) return;
    for (const product of baseProducts) {
      const balance = baseBalances.find(item => item.locationId === location.input.value && item.productId === product.id)?.quantity || 0;
      const count = field(`${product.sku} · ${product.name} (${product.unit})`, { type: 'number', min: 0, step: 1, placeholder: 'Leave blank to skip', hint: `Recorded at opening: ${amount(balance)} ${product.unit}` });
      rows.push({ productId: product.id, input: count.input });
      list.append(count.node);
    }
  }
  location.input.addEventListener('change', showLines);
  ctx.commandForm({ title: 'Record a physical count', description: `Based on revision ${baseRevision}. An intervening stock change requires reloading and checking this count again.`, body: [formGrid(location, reason), note('Enter absolute quantities for counted products. Blank fields leave that product unchanged.'), list], wide: true, action: 'stock.count', version: baseRevision, submitLabel: 'Post count',
    read: () => { const lines = rows.filter(row => row.input.value.trim() !== '').map(row => ({ productId: row.productId, quantity: integerValue(row.input, 'Counted quantity') })); if (!lines.length) throw new Error('Enter at least one counted quantity.'); return { locationId: location.input.value, lines, reason: reason.input.value.trim() }; },
    reopen: () => countForm(ctx), success: 'Physical count posted.' });
}

export function stockPage(ctx) {
  const filter = field('Location', { type: 'select', choices: [{ value: '', label: 'All permitted locations' }, ...ctx.state.locations.map(item => ({ value: item.id, label: item.name }))] });
  const onlyLow = field('Stock level', { type: 'select', choices: [{ value: '', label: 'All stock levels' }, { value: 'low', label: 'At or below reorder point' }] });
  const results = h('div');
  function show() {
    const records = [];
    for (const location of ctx.state.locations.filter(item => !filter.input.value || item.id === filter.input.value)) {
      for (const product of ctx.state.products) {
        const quantity = ctx.state.balances.find(item => item.locationId === location.id && item.productId === product.id)?.quantity || 0;
        const low = product.active && quantity <= product.reorderPoint;
        if (onlyLow.input.value === 'low' && !low) continue;
        records.push({ location, product, quantity, low });
      }
    }
    results.replaceChildren(dataTable([
      { label: 'Product', render: row => h('div', { className: 'cell-title' }, h('strong', {}, row.product.name), h('small', {}, row.product.sku)) },
      { label: 'Location', render: row => row.location.name },
      { label: 'On hand', numeric: true, render: row => h('strong', {}, `${amount(row.quantity)} ${row.product.unit}`) },
      { label: 'Reorder point', numeric: true, render: row => amount(row.product.reorderPoint) },
      { label: 'Level', render: row => badge(row.low ? 'reorder' : 'available', row.low ? 'amber' : 'positive') },
    ], records, { search: row => `${row.product.sku} ${row.product.name} ${row.location.name}`, emptyTitle: 'No stock positions', emptyText: 'Add a location and a product to start tracking stock.' }));
  }
  filter.input.addEventListener('change', show); onlyLow.input.addEventListener('change', show); show();
  return h('div', { className: 'page' }, heading('Inventory', 'Know what is on hand.', 'Review balances, record a physical count, or explain an adjustment.', ctx.can('operate') ? [button('Adjust stock', () => adjustForm(ctx), 'secondary'), button('＋ Physical count', () => countForm(ctx))] : []), readiness(ctx),
    section('Stock positions', 'On-hand quantities exclude dispatched items that are still in transit.', formGrid(filter, onlyLow), results),
    section('Movement ledger', 'Every receipt, sale, return and stock correction is recorded.', dataTable([
      { label: 'When', render: row => when(row.at) }, { label: 'Product', render: row => ctx.label('products', row.productId) }, { label: 'Location', render: row => ctx.label('locations', row.locationId) },
      { label: 'Change', numeric: true, render: row => h('strong', { className: row.quantity < 0 ? 'negative-text' : 'positive-text' }, `${row.quantity > 0 ? '+' : ''}${amount(row.quantity)}`) },
      { label: 'Kind', render: row => badge(row.kind) }, { label: 'Reference', key: 'reference' },
    ], [...ctx.state.movements].reverse(), { search: row => `${row.reference} ${row.kind} ${ctx.label('products', row.productId)} ${ctx.label('locations', row.locationId)}`, emptyTitle: 'No stock movements yet', emptyText: 'Posted operations will appear in this ledger.' })));
}
