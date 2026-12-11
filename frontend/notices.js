import { t, translateError } from './i18n.js';
import { el } from './ui.js';

export function createNotices(getPage) {
  const pageNotices = { create: 'create-notice', join: 'join-notice', settings: 'settings-notice' };
  const dialogs = ['peer-shell', 'screen-setup', 'rename', 'git-folder', 'space', 'add-folder', 'remove-project', 'project-settings']
    .map((name) => ({ dialog: el(name + '-dialog'), notice: el(name + '-notice') }));
  const elements = [el('notice'), ...Object.values(pageNotices).map(el), ...dialogs.map(({ notice }) => notice)];
  let current = {};

  function render() {
    const { key, values, message, error = false } = current;
    const content = key ? t(key, values) : translateError(message);
    const target = dialogs.find(({ dialog }) => dialog.open)?.notice ?? el(pageNotices[getPage()] ?? 'notice');
    for (const element of elements) {
      element.textContent = element === target ? content || '' : '';
      element.hidden = !element.textContent;
      element.dataset.error = error;
    }
  }

  function show(key, options = {}) {
    current = { key, ...options };
    render();
  }

  return { show, render };
}
