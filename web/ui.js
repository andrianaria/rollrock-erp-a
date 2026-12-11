let fieldSequence = 0;

export function h(tag, attributes = {}, ...children) {
  const node = document.createElement(tag);
  const deferred = [];
  for (const [key, value] of Object.entries(attributes || {})) {
    if (value === null || value === undefined || value === false) continue;
    if (/^on[A-Z]/.test(key)) node.addEventListener(key.slice(2).toLowerCase(), value);
    else if (key === 'className') node.className = value;
    else if (key === 'value' || key === 'checked') deferred.push([key, value]);
    else if (key === 'htmlFor') node.htmlFor = value;
    else if (key === 'disabled' || key === 'required' || key === 'multiple') node[key] = !!value;
    else node.setAttribute(key, value === true ? '' : String(value));
  }
  for (const child of children.flat(Infinity)) {
    if (child === null || child === undefined || child === false) continue;
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
  for (const [key, value] of deferred) node[key] = value;
  return node;
}

export const amount = value => new Intl.NumberFormat('en-US', { maximumFractionDigits: 0 }).format(Number(value || 0));
export const when = value => value ? new Intl.DateTimeFormat('en', { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(value)) : '—';
export const titleCase = value => String(value || '').replaceAll('_', ' ').replace(/\b\w/g, letter => letter.toUpperCase());
export const button = (text, onClick, style = 'primary', attributes = {}) => h('button', { type: 'button', className: `button ${style}`, onClick, ...attributes }, text);
export const badge = (text, tone = '') => h('span', { className: `badge ${tone}` }, titleCase(text));

export function statusBadge(status) {
  const tone = ['received', 'posted', 'active', 'enabled'].includes(status) ? 'positive'
    : ['partial', 'partial_return', 'submitted', 'dispatched'].includes(status) ? 'amber'
      : ['cancelled', 'returned', 'disabled'].includes(status) ? 'muted' : '';
  return badge(status, tone);
}

export function field(label, options = {}) {
  const id = `field-${++fieldSequence}`;
  const { type = 'text', value = '', choices, hint, wide, ...attributes } = options;
  let input;
  if (type === 'select') {
    input = h('select', { id, value, ...attributes }, (choices || []).map(choice => h('option', { value: choice.value, disabled: choice.disabled }, choice.label)));
  } else if (type === 'textarea') {
    input = h('textarea', { id, rows: 3, value, ...attributes });
  } else {
    input = h('input', { id, type, value, ...attributes });
  }
  const node = h('div', { className: `field ${wide ? 'wide' : ''}` }, h('label', { htmlFor: id }, label), input);
  if (hint) {
    const description = h('small', { id: `${id}-hint`, className: 'field-hint' }, hint);
    input.setAttribute('aria-describedby', description.id);
    node.append(description);
  }
  return { node, input };
}

export function checkbox(label, checked = false) {
  const input = h('input', { type: 'checkbox', checked });
  return { input, node: h('label', { className: 'check-field' }, input, h('span', {}, label)) };
}

export function integerValue(control, label, { minimum = 0, maximum = Number.MAX_SAFE_INTEGER, nonzero = false } = {}) {
  const text = control.value.trim();
  const number = Number(text);
  if (!/^-?\d+$/.test(text) || !Number.isSafeInteger(number) || number < minimum || number > maximum || (nonzero && number === 0)) {
    control.setCustomValidity(`${label} must be a whole number${minimum >= 0 ? ` of at least ${minimum}` : ''}${nonzero ? ', other than zero' : ''}.`);
    control.reportValidity();
    control.addEventListener('input', () => control.setCustomValidity(''), { once: true });
    throw new Error(`Check ${label.toLowerCase()}.`);
  }
  return number;
}

export function checkedSum(values) {
  let total = 0;
  for (const value of values) {
    if (!Number.isSafeInteger(value) || !Number.isSafeInteger(total + value)) throw new Error('The total is too large to display safely.');
    total += value;
  }
  return total;
}

export function checkedProduct(left, right) {
  const result = left * right;
  if (!Number.isSafeInteger(result)) throw new Error('This line total is too large to display safely.');
  return result;
}

export const formGrid = (...children) => h('div', { className: 'form-grid' }, children.map(child => child.node || child));
export const note = (text, tone = '') => h('div', { className: `note ${tone}` }, text);
export const section = (heading, description, ...children) => h('section', { className: 'panel' }, h('div', { className: 'panel-heading' }, h('div', {}, h('h2', {}, heading), description ? h('p', {}, description) : null)), children);
export const heading = (eyebrow, title, description, actions = []) => h('header', { className: 'page-heading' }, h('div', {}, h('p', { className: 'eyebrow' }, eyebrow), h('h1', { tabIndex: -1 }, title), h('p', { className: 'page-description' }, description)), h('div', { className: 'actions' }, actions));
export const empty = (title, description, action) => h('div', { className: 'empty' }, h('span', { className: 'empty-mark', 'aria-hidden': true }, '＋'), h('h3', {}, title), h('p', {}, description), action || null);
export const metric = (label, value, detail, accent = '') => h('article', { className: `metric ${accent}` }, h('span', { className: 'metric-label' }, label), h('strong', {}, value), h('small', {}, detail));

export function dataTable(columns, records, { emptyTitle = 'No records yet', emptyText = 'New records will appear here.', search, pageSize = 25, rowClass } = {}) {
  const body = h('tbody');
  const table = h('table', {}, h('thead', {}, h('tr', {}, columns.map(column => h('th', { scope: 'col' }, column.label)))), body);
  const container = h('div', { className: 'data-list' });
  const footer = h('div', { className: 'table-footer' });
  let page = 0;
  let query = '';
  function render() {
    const filtered = search ? records.filter(row => search(row).toLowerCase().includes(query.toLowerCase())) : records;
    const pages = Math.max(1, Math.ceil(filtered.length / pageSize));
    page = Math.min(page, pages - 1);
    const visible = filtered.slice(page * pageSize, (page + 1) * pageSize);
    body.replaceChildren(...visible.map(row => h('tr', { className: rowClass?.(row) || '' }, columns.map(column => h('td', { className: column.numeric ? 'numeric' : '' }, column.render ? column.render(row) : row[column.key] ?? '—')))));
    if (!visible.length) body.append(h('tr', {}, h('td', { colspan: columns.length }, empty(emptyTitle, emptyText))));
    footer.replaceChildren(h('span', {}, `${filtered.length ? page * pageSize + 1 : 0}–${Math.min((page + 1) * pageSize, filtered.length)} of ${filtered.length}`), h('div', { className: 'actions' },
      button('Previous', () => { page--; render(); }, 'quiet small', { disabled: page === 0 }),
      h('span', { className: 'page-counter' }, `${page + 1} / ${pages}`),
      button('Next', () => { page++; render(); }, 'quiet small', { disabled: page >= pages - 1 })));
  }
  if (search) {
    const control = field('Search records', { type: 'search', placeholder: 'Filter this list…' });
    control.node.classList.add('table-search');
    control.input.addEventListener('input', () => { query = control.input.value; page = 0; render(); });
    container.append(control.node);
  }
  container.append(h('div', { className: 'table-scroll' }, table), footer);
  render();
  return container;
}

export function keyValues(entries) {
  return h('dl', { className: 'key-values' }, entries.map(([key, value]) => h('div', {}, h('dt', {}, key), h('dd', {}, value ?? '—'))));
}

export function documentLines(products, { kind = 'purchase', initial = [] } = {}) {
  const rows = [];
  const root = h('div', { className: 'line-editor' });
  const list = h('div', { className: 'line-list' });
  function add(value = {}) {
    const position = rows.length + 1;
    const product = field(`Product ${position}`, { type: 'select', required: true, value: value.productId || '', choices: [{ value: '', label: 'Choose a product' }, ...products.map(item => ({ value: item.id, label: `${item.sku} · ${item.name}` }))] });
    const quantity = field(`Quantity ${position}`, { type: 'number', min: 1, step: 1, required: true, value: value.quantity ?? 1 });
    const price = kind === 'purchase' ? field(`Unit cost ${position}`, { type: 'number', min: 0, step: 1, required: true, value: value.unitPrice ?? 0 }) : null;
    const node = h('div', { className: 'line-row' }, product.node, quantity.node, price?.node,
      button('Remove', () => { const index = rows.indexOf(row); rows.splice(index, 1); node.remove(); update(); }, 'quiet small'));
    const row = { product, quantity, price, node };
    product.input.addEventListener('change', () => {
      const selected = products.find(item => item.id === product.input.value);
      if (price && selected) price.input.value = selected.cost ?? 0;
    });
    rows.push(row);
    list.append(node);
    update();
  }
  const addButton = button('＋ Add another line', () => add(), 'secondary small');
  function update() {
    addButton.disabled = rows.length >= 100 || !products.length;
    rows.forEach((row, index) => {
      row.product.node.querySelector('label').textContent = `Product ${index + 1}`;
      row.quantity.node.querySelector('label').textContent = `Quantity ${index + 1}`;
      if (row.price) row.price.node.querySelector('label').textContent = `Unit cost ${index + 1}`;
    });
  }
  root.append(list, addButton);
  for (const row of initial.length ? initial : [{}]) add(row);
  return {
    node: root,
    read() {
      if (!rows.length) throw new Error('Add at least one product line.');
      const seen = new Set();
      return rows.map(({ product, quantity, price }) => {
        if (!product.input.value) throw new Error('Choose a product for every line.');
        if (seen.has(product.input.value)) throw new Error('Use one line per product; combine duplicate quantities.');
        seen.add(product.input.value);
        const line = { productId: product.input.value, quantity: integerValue(quantity.input, 'Quantity', { minimum: 1 }) };
        if (price) line.unitPrice = integerValue(price.input, 'Unit cost');
        return line;
      });
    },
  };
}
