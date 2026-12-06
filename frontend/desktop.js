import { Call, Clipboard, Events, System, Window } from '/wails/runtime.js';
import { t } from './i18n.js';
import { el } from './ui.js';

export const call = (method, ...args) => Call.ByName('main.Desktop.' + method, ...args);
export const copyText = (text) => Clipboard.SetText(text);

export function paintMaximise() {
  const control = el('window-maximise');
  const label = t(control.dataset.maximised === 'true' ? 'restore' : 'maximise');
  control.setAttribute('aria-label', label);
  control.title = label;
}

System.Environment().then(({ OS }) => {
  if (OS !== 'windows') return;
  const maximise = el('window-maximise');
  const setMaximised = (maximised) => {
    maximise.dataset.maximised = maximised;
    paintMaximise();
  };
  Events.On(Events.Types.Common.WindowMaximise, () => setMaximised(true));
  Events.On(Events.Types.Common.WindowUnMaximise, () => setMaximised(false));
  Window.IsMaximised().then(setMaximised);
  el('window-minimise').addEventListener('click', () => Window.Minimise());
  maximise.addEventListener('click', () => Window.ToggleMaximise());
  el('titlebar-drag').addEventListener('dblclick', () => Window.ToggleMaximise());
  el('window-close').addEventListener('click', () => Window.Close());
  const titlebar = el('titlebar');
  titlebar.prepend(el('toggle-sidebar'));
  document.body.classList.add('custom-titlebar');
  titlebar.hidden = false;
});
