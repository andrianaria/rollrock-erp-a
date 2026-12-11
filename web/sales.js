import { h, button, field, formGrid, heading, section, dataTable, statusBadge, amount, integerValue, note, keyValues, when, checkedSum, checkedProduct, empty } from './ui.js';
import { locationChoices } from './catalog.js';

function returnForm(ctx, id) {
  const sale = ctx.state.sales.find(item => item.id === id);
  if (!sale) return;
  const controls = sale.lines.filter(line => line.quantity > line.returned).map(line => {
    const product = ctx.state.products.find(item => item.id === line.productId);
    const control = field(`${product?.name || line.productId} · return quantity`, { type: 'number', min: 0, max: line.quantity - line.returned, step: 1, required: true, value: 0, hint: `${amount(line.quantity - line.returned)} ${product?.unit || 'units'} returnable at ${amount(line.unitPrice - line.unitDiscount)} each.` });
    return { line, control };
  });
  const reason = field('Return reason', { type: 'textarea', required: true, maxLength: 500, wide: true });
  ctx.commandForm({ title: `Return items · ${sale.number}`, description: 'A return restores stock to the original store and records a refund at the original net selling price.', body: [formGrid(...controls.map(item => item.control)), reason.node], action: 'sale.return', version: sale.version, submitLabel: 'Post return', read: () => {
    const lines = controls.map(({ line, control }) => ({ productId: line.productId, quantity: integerValue(control.input, 'Return quantity', { maximum: line.quantity - line.returned }) })).filter(line => line.quantity > 0);
    if (!lines.length) throw new Error('Enter at least one positive return quantity.');
    return { id, reason: reason.input.value.trim(), lines };
  }, reopen: () => returnForm(ctx, id), success: 'Return and stock restoration posted.' });
}

function saleDetail(ctx, id) {
  const sale = ctx.state.sales.find(item => item.id === id);
  if (!sale) return;
  const costColumns = ctx.can('cost') ? [
    { label: 'HPP / unit', numeric: true, render: row => amount(row.unitCost) },
    { label: 'Margin / unit', numeric: true, render: row => amount(row.unitPrice - row.unitDiscount - row.unitCost) },
  ] : [];
  ctx.showDialog({ title: sale.number, description: 'Posted sale and item return history', wide: true, body: [h('div', { className: 'detail-top' }, statusBadge(sale.status), h('span', { className: 'muted-text' }, `Version ${sale.version}`)),
    keyValues([['Store', ctx.label('locations', sale.locationId)], ['Posted', when(sale.createdAt)], ['Payment method', sale.paymentMethod], ['Original total', amount(sale.total)], ['Refunded', amount(sale.refunded)], ['Retained amount', amount(sale.total - sale.refunded)]]),
    dataTable([{ label: 'Product', render: row => ctx.label('products', row.productId) }, { label: 'Sold', numeric: true, render: row => amount(row.quantity) }, { label: 'Returned', numeric: true, render: row => amount(row.returned) }, { label: 'Price', numeric: true, render: row => amount(row.unitPrice) }, { label: 'Discount / unit', numeric: true, render: row => amount(row.unitDiscount) }, { label: 'Net / unit', numeric: true, render: row => amount(row.unitPrice - row.unitDiscount) }, ...costColumns], sale.lines),
    ctx.can('sell') && sale.lines.some(line => line.returned < line.quantity) ? h('div', { className: 'detail-actions' }, button('Return items', () => returnForm(ctx, id), 'secondary')) : null] });
}

function cartPanel(ctx) {
  const cart = ctx.cart;
  const allowedLocations = locationChoices(ctx, { stores: true });
  if (ctx.user.locationId) cart.locationId = ctx.user.locationId;
  else if (!cart.locationId && allowedLocations.length === 2) cart.locationId = allowedLocations[1].value;
  const location = field('Selling store', { type: 'select', required: true, choices: allowedLocations, value: cart.locationId, disabled: !!ctx.user.locationId });
  const payment = field('Payment method', { type: 'select', value: cart.paymentMethod, choices: [{ value: 'cash', label: 'Cash' }, { value: 'card', label: 'Card' }, { value: 'other', label: 'Other' }] });
  location.input.addEventListener('change', () => { cart.locationId = location.input.value; ctx.render(); });
  payment.input.addEventListener('change', () => { cart.paymentMethod = payment.input.value; });
  const lineList = h('div', { className: 'cart-lines' });
  const total = h('strong', {}, '0');
  const controls = [];
  function estimate() {
    try {
      const sums = controls.map(({ product, quantity, discount }) => {
        const count = Number(quantity.input.value);
        const reduction = Number(discount.input.value);
        if (!quantity.input.value || !discount.input.value || !Number.isSafeInteger(count) || count < 1 || !Number.isSafeInteger(reduction) || reduction < 0 || reduction > product.price) throw new Error();
        return checkedProduct(count, product.price - reduction);
      });
      total.textContent = amount(checkedSum(sums));
    } catch { total.textContent = 'Check quantities'; }
  }
  for (const item of cart.lines) {
    const product = ctx.state.products.find(product => product.id === item.productId);
    if (!product) continue;
    const quantity = field(`Quantity · ${product.name}`, { type: 'number', min: 1, step: 1, required: true, value: item.quantity });
    const discount = field(`Discount per unit · ${product.name}`, { type: 'number', min: 0, max: product.price, step: 1, required: true, value: item.unitDiscount });
    const row = h('div', { className: 'cart-line' }, h('div', { className: 'cart-line-title' }, h('div', {}, h('strong', {}, product.name), h('small', {}, `${product.sku} · ${amount(product.price)} / ${product.unit}`)), button('Remove', () => { cart.lines.splice(cart.lines.indexOf(item), 1); ctx.render(); }, 'quiet small', { 'aria-label': `Remove ${product.name} from cart` })), formGrid(quantity, discount));
    controls.push({ item, product, quantity, discount });
    quantity.input.addEventListener('input', () => { item.quantity = quantity.input.value; estimate(); });
    discount.input.addEventListener('input', () => { item.unitDiscount = discount.input.value; estimate(); });
    lineList.append(row);
  }
  estimate();
  function checkout() {
    if (!location.input.value) { location.input.reportValidity(); location.input.focus(); return; }
    try {
      const lines = controls.map(({ item, product, quantity, discount }) => ({ productId: item.productId, quantity: integerValue(quantity.input, 'Quantity', { minimum: 1 }), unitDiscount: integerValue(discount.input, 'Discount per unit', { maximum: product.price }) }));
      if (!lines.length) throw new Error('Add at least one product to the cart.');
      if (lines.length !== cart.lines.length) throw new Error('A cart product is no longer available. Remove it and rebuild this cart.');
      const payload = { locationId: location.input.value, paymentMethod: payment.input.value, lines };
      const estimatedTotal = checkedSum(lines.map(line => checkedProduct(line.quantity, ctx.state.products.find(item => item.id === line.productId).price - line.unitDiscount)));
      ctx.commandForm({ title: 'Review & post sale', description: 'The server checks current product prices and available stock when posting. Nothing is posted until you confirm.', body: [keyValues([['Store', ctx.label('locations', payload.locationId)], ['Payment method', payload.paymentMethod], ['Estimated total', amount(estimatedTotal)]]), dataTable([{ label: 'Product', render: row => ctx.label('products', row.productId) }, { label: 'Quantity', numeric: true, render: row => amount(row.quantity) }, { label: 'Discount / unit', numeric: true, render: row => amount(row.unitDiscount) }], lines), note('This records a sale and payment method. It does not connect to a payment processor.')], wide: true, action: 'sale.post', submitLabel: 'Post sale', read: () => payload, onSuccess: () => { cart.lines = []; }, success: 'Sale posted and stock deducted.' });
    } catch (failure) { ctx.toast(failure.message, 'error'); }
  }
  return section('Current sale', 'Review quantities and discounts before posting.', formGrid(location, payment), cart.lines.length ? lineList : empty('Your cart is empty', 'Add products from the list to begin a sale.'), h('div', { className: 'cart-total' }, h('span', {}, 'Estimated total'), total), note('Prices, discounts and totals use whole-number minor units.'), h('div', { className: 'actions cart-actions' }, button('Clear cart', () => { if (!cart.lines.length || confirm('Discard all items in this unsaved cart?')) { cart.lines = []; ctx.render(); } }, 'secondary', { disabled: !cart.lines.length }), button('Review sale →', checkout, 'primary', { disabled: !cart.lines.length })));
}

export function salesPage(ctx) {
  const canSell = ctx.can('sell');
  const products = ctx.state.products.filter(item => item.active);
  const cartView = canSell ? cartPanel(ctx) : null;
  const productList = canSell ? section('Add products', 'Select the selling store to see its current on-hand quantities.', dataTable([
    { label: 'Product', render: row => h('div', { className: 'cell-title' }, h('strong', {}, row.name), h('small', {}, `${row.sku} · ${row.unit}`)) },
    { label: 'Price', numeric: true, render: row => amount(row.price) },
    { label: 'On hand', numeric: true, render: row => ctx.cart.locationId ? amount(ctx.state.balances.find(item => item.locationId === ctx.cart.locationId && item.productId === row.id)?.quantity || 0) : 'Choose store' },
    { label: 'Cart', render: row => button('＋ Add', () => { const existing = ctx.cart.lines.find(item => item.productId === row.id); if (existing) { const quantity = Number(existing.quantity); if (!Number.isSafeInteger(quantity) || quantity < 1 || !Number.isSafeInteger(quantity + 1)) { ctx.toast('Check the existing cart quantity first.', 'error'); return; } existing.quantity = String(quantity + 1); } else ctx.cart.lines.push({ productId: row.id, quantity: '1', unitDiscount: '0' }); ctx.render(); }, 'secondary small', { 'aria-label': `Add ${row.name} to cart` }) },
  ], products, { search: row => `${row.sku} ${row.name}`, emptyTitle: 'No active products', emptyText: 'An administrator or stock operator can create products in Catalog.' })) : null;
  return h('div', { className: 'page' }, heading('Sales desk', canSell ? 'A sale, with every item accounted for.' : 'Sales & returns', 'Posted sales deduct stock. Item returns use the original net price and restore the original store’s stock.',
    canSell ? [button('Order supplies', () => ctx.go('supply'), 'secondary')] : []),
    canSell ? h('div', { className: 'sales-layout' }, productList, cartView) : null,
    section('Posted sales', 'Open a sale to review original prices and any returned quantities.', dataTable([
      { label: 'Sale', render: row => button(row.number, () => saleDetail(ctx, row.id), 'text-link') }, { label: 'Store', render: row => ctx.label('locations', row.locationId) }, { label: 'Status', render: row => statusBadge(row.status) },
      { label: 'Total', numeric: true, render: row => amount(row.total) }, { label: 'Refunded', numeric: true, render: row => amount(row.refunded) }, { label: 'Posted', render: row => when(row.createdAt) },
    ], [...ctx.state.sales].reverse(), { search: row => `${row.number} ${row.status} ${ctx.label('locations', row.locationId)}`, emptyTitle: 'No posted sales yet', emptyText: 'Completed sales and their returns appear here.' })));
}
