import { t, translate } from './i18n.js';

export const el = (id) => document.getElementById(id);

// Writing only a changed text keeps a selection inside it, and a screen reader
// does not repeat it.
export function setText(node, text) {
  text ||= '';
  if (node.textContent !== text) node.textContent = text;
  if (node.hidden !== !text) node.hidden = !text;
}

// The end of a path tells folders apart. The whole one is in the tooltip.
export function setPath(node, path) {
  const [start] = path.match(/^[\\/]*[^\\/]+/) ?? [''];
  const separator = path.includes('\\') ? '\\' : '/';
  const parts = path.slice(start.length).split(separator).filter(Boolean);
  setText(node, parts.length > 3 ? [start, '…', ...parts.slice(-2)].join(separator) : path);
  if (node.title !== path) node.title = path;
}

export function setMessage(id, message, error = false) {
  const node = el(id);
  setText(node, message);
  node.dataset.error = error;
}

export function setLabel(control, label, target = '') {
  if (control.title !== label) control.title = label;
  const text = target ? `${label} · ${target}` : label;
  if (control.getAttribute('aria-label') !== text) control.setAttribute('aria-label', text);
}

export function setState(node, state, label) {
  if (node.dataset.state !== state) node.dataset.state = state;
  setText(node, label);
}

// Screen readers read a description even while it is hidden, so a field has one
// only as long as something is wrong with it.
export function setProblem(field, problem, wrong) {
  problem.hidden = !wrong;
  if (wrong) {
    field.setAttribute('aria-invalid', 'true');
    field.setAttribute('aria-describedby', problem.id);
  } else {
    field.removeAttribute('aria-invalid');
    field.removeAttribute('aria-describedby');
  }
}

// What changes by itself is spoken once, wherever the window shows it.
export function announce(text) {
  const line = document.createElement('p');
  line.textContent = text;
  el('announcements').append(line);
  setTimeout(() => line.remove(), 10000);
}

export function setCurrent(control, current) {
  if (current) {
    if (control.getAttribute('aria-current') !== 'page') control.setAttribute('aria-current', 'page');
  } else control.removeAttribute('aria-current');
}

// What someone then types differs from the field's default value.
export function fill(field, value) {
  field.defaultValue = field.value = value;
}

export function hasTypedText() {
  const fields = document.querySelectorAll('form :is(input:not([type="radio"], [type="checkbox"], [readonly]), textarea:not([readonly]))');
  return [...fields].some((field) => field.value !== field.defaultValue && field.closest('dialog')?.open !== false);
}

export function setOptions(select, options) {
  const key = JSON.stringify(options);
  if (select.dataset.options === key) return;
  select.dataset.options = key;
  const previous = select.value;
  select.replaceChildren(...options.map(([value, label]) => new Option(label, value)));
  if (options.some(([value]) => value === previous)) select.value = previous;
}

export function fromTemplate(id) {
  const node = el(id).content.firstElementChild.cloneNode(true);
  translate(node);
  return node;
}

// Rows stay in place while their item exists. A refresh then takes away neither
// the focus nor a text selection, an open detail or a click in progress.
export function updateRows(list, items, template, setup, paint) {
  const focused = document.activeElement;
  const position = Array.from(list.children).findIndex((row) => row.contains(focused));
  const ids = new Set(items.map((item) => item.id));
  const rows = new Map();
  for (const row of [...list.children]) {
    if (ids.has(row.dataset.id)) rows.set(row.dataset.id, row);
    else row.remove();
  }
  items.forEach((item, index) => {
    let row = rows.get(item.id);
    if (!row) {
      row = fromTemplate(template);
      row.dataset.id = item.id;
      row.item = item;
      setup(row);
    }
    row.item = item;
    if (list.children[index] !== row) list.insertBefore(row, list.children[index] ?? null);
    paint(row, item);
  });
  if (position < 0 || document.activeElement !== document.body) return;
  // The focused row has moved or is gone, and no list inside it has gone on
  // already. Continue there or beside it. A new row can also hold what was focused,
  // such as a task of a device whose ID has only become known now.
  const id = focused.closest('[data-id]')?.dataset.id;
  const inner = [...list.children].filter((row) => !rows.has(row.dataset.id)).flatMap((row) => [...row.querySelectorAll('[data-id]')]);
  const next = inner.find((row) => row.dataset.id === id) ?? list.children[Math.min(position, items.length - 1)];
  const neighbor = [...next?.querySelectorAll('button') ?? []].find((button) => button.checkVisibility());
  if (focused.isConnected) focused.focus({ preventScroll: true });
  else if (neighbor) neighbor.focus({ preventScroll: true });
  else recoverFocus(list.closest('section, dialog, nav'));
}

// Tells whether the section has a heading to go to.
export function focusHeading(section) {
  const heading = [...section.querySelectorAll('h1, h2, h3')].find((node) => node.checkVisibility());
  if (!heading) return false;
  heading.tabIndex = -1;
  heading.focus({ preventScroll: true });
  return true;
}

// The focused control can disappear with what it changed. The keyboard then
// continues in the same section and not at the top of the window.
export function recoverFocus(section) {
  const focused = document.activeElement;
  if (focused !== document.body && focused.checkVisibility()) return;
  const places = [section, topDialog(), ...document.querySelectorAll('main')];
  places.some((place) => place?.checkVisibility() && focusHeading(place));
}

// Buttons that repeat in every row need its name to be told apart by ear.
export function nameActions(row, name) {
  for (const control of row.querySelectorAll('[data-action]')) {
    control.setAttribute('aria-label', `${control.textContent} · ${name}`);
  }
}

export function toggleDetails(control, details, open = details.hidden) {
  details.hidden = !open;
  control.setAttribute('aria-expanded', String(open));
}

// Disabling a focused button would send the keyboard back to the top of the
// page. A blocked one keeps the focus and ignores clicks instead.
export function setBlocked(control, blocked) {
  if (blocked) control.setAttribute('aria-disabled', 'true');
  else control.removeAttribute('aria-disabled');
}

document.addEventListener('click', (event) => {
  if (!event.target.closest('[aria-disabled="true"]')) return;
  event.preventDefault();
  event.stopImmediatePropagation();
}, true);

// A list opens and changes before any click.
for (const type of ['mousedown', 'keydown']) {
  document.addEventListener(type, (event) => {
    if (event.target.closest('select[aria-disabled="true"]') && !['Tab', 'Escape'].includes(event.key)) event.preventDefault();
  }, true);
}

const openDialogs = new Set();
const visits = new WeakMap();

export function openDialog(dialog) {
  const section = document.activeElement.closest('section, dialog');
  openDialogs.delete(dialog);
  openDialogs.add(dialog);
  visits.set(dialog, {});
  dialog.showModal();
  for (const part of [dialog, ...dialog.querySelectorAll('.dialog-body')]) part.scrollTop = 0;
  // A screen reader hears nothing from outside the open dialog.
  dialog.append(el('announcements'));
  dialog.addEventListener('close', () => {
    (topDialog() ?? document.body).append(el('announcements'));
    // What opened the dialog may have disappeared behind it.
    recoverFocus(section);
  }, { once: true });
}

// A change can take a while. Returns what closes its dialog afterwards, unless
// the person has closed it by then or opened it for something else.
export function closeAfter(dialog) {
  const visit = visits.get(dialog);
  return () => {
    const same = dialog.open && visits.get(dialog) === visit;
    if (same) dialog.close();
    return same;
  };
}

export function topDialog() {
  return [...openDialogs].findLast((dialog) => dialog.open);
}

let lastQuestion = Promise.resolve();

// Asks before a change that affects other people or removes access. One answer
// must never count for two changes, so the next question waits for it.
export function confirmChange(change) {
  return lastQuestion = lastQuestion.then(() => ask(change));
}

// Red means that something is deleted, ends or loses its access, or that nobody
// knows the device yet. The way out has another name if "Cancel" could be taken
// for the action.
function ask({ action, name, identifier = '', effect, danger = false, dismiss = t('cancel') }) {
  const dialog = el('confirm-dialog');
  el('confirm-title').textContent = action;
  el('confirm-name').textContent = name;
  setText(el('confirm-id'), identifier);
  el('confirm-effect').textContent = effect;
  dialog.querySelector('.dialog-footer [value="cancel"]').textContent = dismiss;
  const confirm = dialog.querySelector('[value="confirm"]');
  confirm.textContent = action;
  confirm.classList.toggle('danger', danger);
  dialog.returnValue = '';
  openDialog(dialog);
  return new Promise((resolve) => {
    dialog.addEventListener('close', () => resolve(dialog.returnValue === 'confirm'), { once: true });
  });
}
