import { t, translateError } from './i18n.js';
import { el, setText, topDialog } from './ui.js';

const pages = { create: 'create-notice', join: 'join-notice', settings: 'settings-notice' };

// Messages appear where the person is working: in the dialog on top or on the
// current page. A new one takes the place of the last. Those that name a project
// or folder elsewhere keep a line each, because changes to several can end at the
// same time, and the result of one must not hide that another one has failed.
export function createNotices(getPage) {
  let messages = [];
  let place = null; // In the dialog that was on top.

  const textOf = ({ key, values, message, prefix }) => [prefix, key ? t(key, values) : translateError(message)].filter(Boolean).join(': ');

  function render() {
    const target = place ?? el(pages[getPage()] ?? 'notice');
    for (const node of document.querySelectorAll('.notice')) {
      node.dataset.error = messages.some(({ error }) => error);
      setText(node, node === target ? messages.map(textOf).join('\n') : '');
    }
  }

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
      messages = key || options.message ? [...others, { key, prefix, ...options }] : [];
      place = topDialog()?.querySelector('.notice') ?? null;
      render();
    },
  };
}
