import { t, translateError } from './i18n.js';
import { el, setText, topDialog } from './ui.js';

const pages = { create: 'create-notice', join: 'join-notice', settings: 'settings-notice' };

// How much of a control can be seen: its start, its middle and its end.
function seen(node) {
  const { left, top, width, height } = node.getBoundingClientRect();
  return [1, height / 2, height - 1].filter((y) => node.contains(document.elementFromPoint(left + width / 2, top + y))).length;
}

// Messages appear where the person is working: in the dialog on top or on the
// current page. A new one takes the place of the last. Those that name a project
// or folder elsewhere keep a line each, because changes to several can end at the
// same time, and the result of one must not hide that another one has failed. The
// newest comes first, so that it is in view beside a long one.
export function createNotices(getPage) {
  let messages = [];
  let place = null; // In the dialog that was on top.

  const textOf = ({ key, values, message, prefix }) => [prefix, key ? t(key, values) : translateError(message)].filter(Boolean).join(': ');

  function render() {
    const target = place ?? el(pages[getPage()] ?? 'notice');
    const text = messages.map(textOf).join('\n');
    const isNew = text && target.textContent !== text;
    const used = isNew && document.activeElement.closest('dialog *');
    const before = used && seen(used);
    for (const node of document.querySelectorAll('.notice')) {
      node.dataset.error = messages.some(({ error }) => error);
      setText(node, node === target ? text : '');
      // WebKit lets the keyboard scroll a long one only if it can have the focus.
      if (node.scrollHeight > node.clientHeight) node.tabIndex = 0;
      else node.removeAttribute('tabindex');
    }
    if (isNew) target.scrollTop = 0;
    // It takes room in its dialog, which must not push away what was just used.
    if (used && seen(used) < before) used.scrollIntoView({ block: 'nearest' });
  }
  addEventListener('resize', render); // A long one may fit now, or no longer.

  document.addEventListener('close', (event) => {
    if (!event.target.contains(place)) return;
    messages = [];
    place = null;
    render();
  }, true);

  return {
    render,
    // Without a text it takes all of them away.
    show(key, { prefix = '', ...options } = {}) {
      const others = messages.filter((other) => other.prefix && other.prefix !== prefix);
      messages = key || options.message ? [{ key, prefix, ...options }, ...others] : [];
      place = topDialog()?.querySelector('.notice') ?? null;
      render();
    },
  };
}
