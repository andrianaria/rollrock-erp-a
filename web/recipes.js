import {
  h, button, field, checkbox, formGrid, heading, section, dataTable,
  statusBadge, amount, integerValue, note, metric, keyValues, when,
} from './ui.js';

const MAX_MONEY = BigInt(Number.MAX_SAFE_INTEGER);

function fraction(numerator, denominator = 1n) {
  if (denominator <= 0n || numerator < 0n) throw new Error('Recipe costs must be nonnegative exact amounts.');
  let left = numerator;
  let right = denominator;
  while (right) [left, right] = [right, left % right];
  const divisor = left || 1n;
  return { numerator: numerator / divisor, denominator: denominator / divisor };
}

function parseFraction(text) {
  const parts = String(text).split('/');
  if (parts.length > 2 || parts.some(part => !/^\d+$/.test(part))) throw new Error('A current component cost is unavailable. Refresh the records.');
  return fraction(BigInt(parts[0]), parts.length === 2 ? BigInt(parts[1]) : 1n);
}

function addFraction(left, right) {
  return fraction(left.numerator * right.denominator + right.numerator * left.denominator, left.denominator * right.denominator);
}

function multiplyFraction(value, quantity) {
  return fraction(value.numerator * BigInt(quantity), value.denominator);
}

function exactText(value) {
  return value.denominator === 1n ? String(value.numerator) : `${value.numerator}/${value.denominator}`;
}

function roundedMoney(value) {
  if (value.numerator > MAX_MONEY * value.denominator) throw new Error('The recipe cost exceeds the exact monetary range.');
  const whole = value.numerator / value.denominator;
  const remainder = value.numerator % value.denominator;
  return Number(whole + (remainder * 2n >= value.denominator ? 1n : 0n));
}

function previewInteger(input, label, maximum = Number.MAX_SAFE_INTEGER) {
  const text = input.value.trim();
  const value = Number(text);
  if (!/^\d+$/.test(text) || !Number.isSafeInteger(value) || value < 1 || value > maximum) throw new Error(`Enter a valid whole ${label}.`);
  return value;
}

function checkDraftCycle(id, lines, recipes) {
  if (!id) return;
  const heights = new Map();
  const visiting = new Set();
  const definitions = new Map(recipes.map(recipe => [recipe.id, recipe]));
  const visit = reference => {
    if (reference === id || visiting.has(reference)) throw new Error('A recipe cannot contain itself through a subrecipe.');
    if (heights.has(reference)) return heights.get(reference);
    visiting.add(reference);
    let height = 1;
    for (const line of definitions.get(reference)?.lines || []) if (line.recipeId) height = Math.max(height, 1 + visit(line.recipeId));
    visiting.delete(reference);
    heights.set(reference, height);
    return height;
  };
  for (const line of lines) if (line.recipeId && 1 + visit(line.recipeId) > 32) throw new Error('Recipe nesting cannot exceed 32 levels.');
}

function costFor(ctx, id) {
  return (ctx.state.recipeCosts || []).find(cost => cost.recipeId === id);
}

function ingredientCostIndex(ctx) {
  const costs = new Map((ctx.state.ingredientCosts || []).map(cost => [cost.productId, cost]));
  if ((ctx.state.recipes || []).length) return costs;
  // First-save estimates use the same actual-receipt history as activation.
  const purchases = new Map(ctx.state.purchases.map(purchase => [purchase.id, purchase]));
  for (const movement of ctx.state.movements) {
    if (movement.kind !== 'purchase.receipt' || movement.quantity <= 0) continue;
    if ((costs.get(movement.productId)?.receiptSequence || 0) >= movement.sequence) continue;
    const line = purchases.get(movement.reference)?.lines.find(item => item.productId === movement.productId);
    if (line) costs.set(movement.productId, { productId: movement.productId, unitCost: line.unitPrice, purchaseId: movement.reference, receiptSequence: movement.sequence, updatedAt: movement.at });
  }
  return costs;
}

function recipeForm(ctx, id) {
  const recipes = ctx.state.recipes || [];
  const existing = recipes.find(recipe => recipe.id === id);
  if (id && !existing) { ctx.toast('This recipe is no longer available. Refresh the records.', 'error'); return; }
  const receiptCosts = ingredientCostIndex(ctx);
  const code = field('Recipe code', { required: true, maxLength: 40, value: existing?.code || '', disabled: !!existing });
  const name = field('Recipe name', { required: true, maxLength: 120, value: existing?.name || '' });
  const yieldControl = field('Yield (portions)', { type: 'number', min: 1, max: 1000000, step: 1, required: true, value: existing?.yieldPortions || 1 });
  const boundElsewhere = new Set(recipes.filter(recipe => recipe.active && recipe.id !== id).map(recipe => recipe.menuProductId).filter(Boolean));
  const menu = field('Menu product (one unit = one portion)', {
    type: 'select', value: existing?.menuProductId || '',
    choices: [{ value: '', label: 'No menu binding — reusable subrecipe' }, ...ctx.state.products.map(product => ({ value: product.id, label: `${product.sku} · ${product.name}${!product.active ? ' (inactive)' : ''}${boundElsewhere.has(product.id) ? ' (already bound)' : ''}`, disabled: boundElsewhere.has(product.id) }))],
    hint: 'An active binding supplies future sale HPP. Each menu stock unit represents one recipe portion.',
  });
  const active = checkbox('Recipe is active', existing?.active ?? true);
  const list = h('div', { className: 'line-list' });
  const preview = h('div', { className: 'note', 'aria-live': 'polite' });
  const rows = [];
  function readLines(report = true) {
    if (!rows.length) throw new Error('Add at least one ingredient or subrecipe.');
    const seen = new Set();
    const lines = rows.map(row => {
      const reference = row.component.input.value;
      if (!reference || seen.has(reference)) throw new Error('Choose each ingredient or subrecipe once and combine duplicate quantities.');
      seen.add(reference);
      const [kind, referenceID] = reference.split(':');
      const quantity = report ? integerValue(row.quantity.input, 'Component quantity', { minimum: 1 }) : previewInteger(row.quantity.input, 'component quantity');
      return { ...(kind === 'product' ? { productId: referenceID } : { recipeId: referenceID }), quantity };
    });
    checkDraftCycle(id, lines, recipes);
    return lines;
  }
  function updatePreview() {
    try {
      const portions = previewInteger(yieldControl.input, 'yield', 1000000);
      let batch = fraction(0n);
      for (const line of readLines(false)) {
        let unit;
        if (line.productId) {
          const product = ctx.state.products.find(item => item.id === line.productId);
          const receipt = receiptCosts.get(line.productId);
          if (!product) throw new Error('Choose an existing ingredient.');
          unit = fraction(BigInt(receipt?.unitCost ?? product.cost));
        } else {
          const cost = costFor(ctx, line.recipeId);
          if (!cost) throw new Error('Choose a subrecipe with a current HPP estimate.');
          unit = parseFraction(cost.exactPortionCost);
        }
        batch = addFraction(batch, multiplyFraction(unit, line.quantity));
      }
      const portion = fraction(batch.numerator, batch.denominator * BigInt(portions));
      const batchCost = roundedMoney(batch);
      const portionCost = roundedMoney(portion);
      const selectedMenu = ctx.state.products.find(product => product.id === menu.input.value);
      preview.className = 'note';
      preview.replaceChildren(h('strong', {}, 'Current draft estimate'), keyValues([
        ['HPP per batch', amount(batchCost)], ['HPP per portion', amount(portionCost)],
        ['Exact batch', exactText(batch)], ['Exact portion', exactText(portion)],
        ...(selectedMenu ? [['Menu price', amount(selectedMenu.price)], ['Margin per portion', amount(selectedMenu.price - portionCost)]] : []),
      ]), h('small', {}, 'Exact nested fractions; final monetary values round to nearest whole unit, with halves rounded up. The server validates the saved result.'));
    } catch (error) {
      preview.className = 'note warning';
      preview.replaceChildren(h('strong', {}, 'Draft estimate needs attention'), h('p', {}, error.message));
    }
  }
  function addLine(value = {}) {
    const component = field(`Component ${rows.length + 1}`, {
      type: 'select', required: true, value: value.productId ? `product:${value.productId}` : value.recipeId ? `recipe:${value.recipeId}` : '',
      choices: [{ value: '', label: 'Choose ingredient or subrecipe' },
        ...ctx.state.products.map(product => ({ value: `product:${product.id}`, label: `Ingredient · ${product.sku} · ${product.name} (${product.unit})${!product.active ? ' (inactive)' : ''}` })),
        ...recipes.filter(recipe => recipe.id !== id).map(recipe => ({ value: `recipe:${recipe.id}`, label: `Subrecipe · ${recipe.code} · ${recipe.name} (portions)${!recipe.active ? ' (inactive)' : ''}` }))],
    });
    const quantity = field(`Quantity ${rows.length + 1}`, { type: 'number', min: 1, step: 1, required: true, value: value.quantity ?? 1 });
    const row = { component, quantity };
    const remove = button('Remove', () => {
      rows.splice(rows.indexOf(row), 1);
      row.node.remove();
      relabel();
      updatePreview();
    }, 'quiet small');
    row.node = h('div', { className: 'line-row' }, component.node, quantity.node, remove);
    rows.push(row);
    list.append(row.node);
    component.input.addEventListener('change', () => { relabel(); updatePreview(); });
    quantity.input.addEventListener('input', updatePreview);
    relabel();
    updatePreview();
  }
  const add = button('＋ Add component', () => addLine(), 'secondary small');
  function relabel() {
    add.disabled = rows.length >= 100;
    rows.forEach((row, index) => {
      const [kind, reference] = row.component.input.value.split(':');
      const unit = kind === 'recipe' ? 'portions' : ctx.state.products.find(product => product.id === reference)?.unit || 'base units';
      row.component.node.querySelector('label').textContent = `Component ${index + 1}`;
      row.quantity.node.querySelector('label').textContent = `Quantity ${index + 1} (${unit})`;
      row.node.querySelector('button').setAttribute('aria-label', `Remove component ${index + 1}`);
    });
  }
  for (const line of existing?.lines?.length ? existing.lines : [{}]) addLine(line);
  yieldControl.input.addEventListener('input', updatePreview);
  menu.input.addEventListener('change', updatePreview);
  ctx.commandForm({
    title: existing ? `Edit ${existing.code}` : 'New recipe',
    description: 'Quantities describe one complete batch. Ingredients use their product base units; subrecipes use portions, not batches.',
    body: [formGrid(code, name, yieldControl, menu), existing ? active.node : null,
      h('div', { className: 'line-editor' }, list, add), preview,
      note('Ingredient HPP only. List packaging or other direct components explicitly; labor, overhead and tax are not added automatically. Recipes estimate costs and do not manufacture stock or consume ingredient inventory on sale.')],
    action: existing ? 'recipe.update' : 'recipe.create', version: existing?.version,
    submitLabel: existing ? 'Save recipe' : 'Create recipe',
    read: () => ({ ...(existing ? { id: existing.id, active: active.input.checked } : { code: code.input.value.trim() }),
      name: name.input.value.trim(), yieldPortions: integerValue(yieldControl.input, 'Yield', { minimum: 1, maximum: 1000000 }),
      menuProductId: menu.input.value, lines: readLines() }),
    reopen: () => recipeForm(ctx, id), success: 'Recipe saved. Future sale HPP uses the active menu binding.',
  });
}

function recipeDetails(ctx, recipe) {
  const cost = costFor(ctx, recipe.id);
  const menu = ctx.state.products.find(product => product.id === recipe.menuProductId);
  ctx.showDialog({
    title: `${recipe.code} · HPP breakdown`,
    description: 'Current estimate. Posted sales retain the cost captured when they were posted.',
    body: [keyValues([
      ['Recipe', recipe.name], ['Yield', `${amount(recipe.yieldPortions)} portions`],
      ['HPP per batch', amount(cost?.batchCost)], ['HPP per portion', amount(cost?.portionCost)],
      ['Exact batch', cost?.exactBatchCost || '—'], ['Exact portion', cost?.exactPortionCost || '—'],
      ['Menu binding', menu ? `${menu.sku} · ${menu.name}` : 'Reusable subrecipe'],
      ...(menu ? [['Menu price', amount(cost?.menuPrice)], ['Margin per portion', amount(cost?.marginPerPortion)]] : []),
    ]), dataTable([
      { label: 'Component', key: 'name' }, { label: 'Type', key: 'kind' },
      { label: 'Quantity', numeric: true, render: line => `${amount(line.quantity)} ${line.unit}` },
      { label: 'Exact unit HPP', key: 'exactUnitCost', numeric: true },
      { label: 'Exact line HPP', key: 'exactTotalCost', numeric: true }, { label: 'Basis', key: 'costSource' },
    ], cost?.lines || []),
    note('Nested costs stay exact fractions. Only final batch and portion amounts round to nearest whole monetary unit, with halves rounded up. Margin is menu price less current ingredient HPP, before discounts, labor, overhead and tax.')],
  });
}

export function renderRecipes(ctx) {
  if (ctx.user.role === 'cashier' || (ctx.user.role === 'viewer' && ctx.user.locationId)) {
    return h('div', { className: 'page' }, heading('Cost controls', 'Recipes & HPP', 'This account does not have access to global recipe costing.'), note('Ask an administrator for the appropriate role and scope.'));
  }
  const recipes = ctx.state.recipes || [];
  const editable = ['admin', 'manager'].includes(ctx.user.role);
  const ingredients = [...ingredientCostIndex(ctx).values()].map(reference => ({ ...reference, product: ctx.state.products.find(product => product.id === reference.productId), purchase: ctx.state.purchases.find(purchase => purchase.id === reference.purchaseId) }));
  return h('div', { className: 'page' },
    heading('Cost controls', 'Recipes & HPP', 'Build complete batches, reuse subrecipes by portion, and review ingredient HPP before setting menu prices.', editable ? [button('＋ New recipe', () => recipeForm(ctx))] : []),
    h('div', { className: 'metrics' },
      metric('Recipes', amount(recipes.length), 'Reusable costing definitions'),
      metric('Active menu bindings', amount(recipes.filter(recipe => recipe.active && recipe.menuProductId).length), 'Supply future sale HPP snapshots'),
      metric('Receipt price references', amount(ingredients.length), 'Latest actual receipt per ingredient')),
    note('Posted sales keep the HPP captured at posting. Purchase receipts update future estimates only. Recipe HPP uses the latest actual receipt price across all locations, falling back to catalog unit cost when no receipt exists. It is not weighted-average inventory valuation.'),
    section('Recipes', 'Whole base-unit ingredients and subrecipe portions; one active recipe per menu product.', dataTable([
      { label: 'Recipe', render: recipe => h('div', { className: 'cell-title' }, h('strong', {}, recipe.name), h('small', {}, recipe.code)) },
      { label: 'Yield', numeric: true, render: recipe => `${amount(recipe.yieldPortions)} portions` },
      { label: 'Batch HPP', numeric: true, render: recipe => amount(costFor(ctx, recipe.id)?.batchCost) },
      { label: 'Portion HPP', numeric: true, render: recipe => amount(costFor(ctx, recipe.id)?.portionCost) },
      { label: 'Menu binding', render: recipe => ctx.state.products.find(product => product.id === recipe.menuProductId)?.name || 'Subrecipe' },
      { label: 'Margin / portion', numeric: true, render: recipe => recipe.menuProductId ? amount(costFor(ctx, recipe.id)?.marginPerPortion) : '—' },
      { label: 'Status', render: recipe => statusBadge(recipe.active ? 'active' : 'disabled') },
      { label: 'Review', render: recipe => h('div', { className: 'actions' }, button('View HPP', () => recipeDetails(ctx, recipe), 'quiet small'), editable ? button('Edit', () => recipeForm(ctx, recipe.id), 'quiet small', { 'aria-label': `Edit recipe ${recipe.code}` }) : null) },
    ], recipes, { search: recipe => `${recipe.code} ${recipe.name}`, emptyTitle: 'No recipes yet', emptyText: 'Create an ingredient batch or a reusable subrecipe to calculate HPP.' })),
    section('Latest actual receipt prices', 'The most recently recorded positive receipt sets the reference price. Purchase drafts and unreceived orders do not change HPP.', dataTable([
      { label: 'Ingredient', render: row => row.product ? `${row.product.sku} · ${row.product.name}` : row.productId },
      { label: 'Unit cost', numeric: true, render: row => `${amount(row.unitCost)} / ${row.product?.unit || 'base unit'}` },
      { label: 'Purchase', render: row => row.purchase?.number || row.purchaseId },
      { label: 'Received', render: row => when(row.updatedAt) },
    ], ingredients, { emptyTitle: 'Catalog costs are the fallback', emptyText: 'Creating the first recipe indexes existing actual receipts. New receipts then update these references without changing catalog cost.' })),
  );
}
