import { call, errorText, onWindows } from './desktop.js';
import { translateError } from './i18n.js';
import { el, setMessage } from './ui.js';

// Whether Windows starts the app when somebody signs in. It can also be switched
// off in Windows, so ask each time that the settings open.
export function createLoginStart({ perform }) {
  const control = el('login-start');

  async function load() {
    if (!await onWindows) return;
    try {
      control.checked = await call('LoginStart');
      setMessage('login-start-status', '');
    } catch (error) {
      setMessage('login-start-status', translateError(errorText(error)), true);
    }
  }

  control.addEventListener('change', () => perform(control, async () => {
    try { await call('SetLoginStart', control.checked); } finally { await load(); }
  }));

  return { load };
}
