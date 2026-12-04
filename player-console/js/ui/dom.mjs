export function node(tag, className = '', text) {
  const el = document.createElement(tag); el.className = className;
  if (text != null) el.textContent = text;
  return el;
}
export function button(text, action, className = '') {
  const el = node('button', className, text); el.type = 'button'; el.addEventListener('click', action); return el;
}
export function status() { const el = node('p', 'feedback'); el.setAttribute('role', 'status'); el.setAttribute('aria-live', 'polite'); return el; }
export function field(label, input) { const el = node('label', 'field'); el.append(node('span', '', label), input); return el; }
export function numberInput(value = '', min = 0, max) { const el = node('input'); el.type = 'number'; el.min = String(min); if (max != null) el.max = String(max); el.step = '1'; el.value = String(value); return el; }
export function errorMessage(e) {
  const fields = e?.data?.errors;
  const validation = fields && typeof fields === 'object'
    ? Object.entries(fields).map(([field, message]) => field + ': ' + message).join('; ') : '';
  return e?.data?.error || validation || e?.message || 'Request failed. Try again.';
}

let nextHelpId = 0;
export function helpPin(label, text, { document = globalThis.document, attribute = 'data-help', prefix = 'console-help' } = {}) {
  const wrapper = document.createElement('span'), help = document.createElement('button'), tooltip = document.createElement('span');
  wrapper.className = 'supplier-help-wrapper'; help.className = 'supplier-help'; tooltip.className = 'supplier-help-tooltip';
  help.type = 'button'; help.textContent = '?'; help.setAttribute(attribute, ''); help.setAttribute('aria-label', label);
  tooltip.id = prefix + '-' + ++nextHelpId; tooltip.hidden = true; tooltip.setAttribute('role', 'tooltip');
  if (Array.isArray(text)) {
    const list = document.createElement('ul'); list.className = 'help-explanations';
    for (const [title, explanation] of text) {
      const item = document.createElement('li'), heading = document.createElement('strong');
      heading.textContent = title + ':'; item.append(heading, document.createTextNode(' ' + explanation)); list.append(item);
    }
    tooltip.append(list);
  } else tooltip.textContent = text;
  help.setAttribute('aria-describedby', tooltip.id); help.setAttribute('aria-expanded', 'false');
  let pinned = false;
  const show = () => { tooltip.hidden = false; help.setAttribute('aria-expanded', 'true'); };
  const hide = () => { if (!pinned) { tooltip.hidden = true; help.setAttribute('aria-expanded', 'false'); } };
  wrapper.addEventListener('pointerenter', show); wrapper.addEventListener('pointerleave', hide);
  help.addEventListener('focus', show); help.addEventListener('blur', hide);
  help.addEventListener('click', () => { pinned = !pinned; help.setAttribute('aria-pressed', String(pinned)); pinned ? show() : hide(); });
  help.addEventListener('keydown', event => {
    if (event.key !== 'Escape') return;
    pinned = false; help.setAttribute('aria-pressed', 'false'); hide(); event.preventDefault(); event.stopPropagation();
  });
  wrapper.append(help, tooltip); return wrapper;
}

export function dockCollapse(dock, header, content, { label, attribute, document = globalThis.document, onChange = () => {} }) {
  const control = document.createElement('button'); control.type = 'button'; control.className = 'dock-collapse';
  control.setAttribute(attribute, '');
  let collapsed = false;
  const update = () => {
    dock.classList.toggle('is-collapsed', collapsed);
    control.textContent = collapsed ? label : '−';
    control.setAttribute('aria-label', (collapsed ? 'Expand ' : 'Collapse ') + label.toLowerCase() + ' panel');
    control.setAttribute('aria-expanded', String(!collapsed));
    for (const node of content) node.hidden = collapsed;
    for (const node of header.children) if (node !== control) node.hidden = collapsed;
    onChange(collapsed);
  };
  control.addEventListener('click', () => { collapsed = !collapsed; update(); }); header.append(control); update();
  return control;
}
