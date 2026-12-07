import { Events } from '/wails/runtime.js';
import { call } from './desktop.js';
import { t } from './i18n.js';
import { el } from './ui.js';

export function createAppUpdates({ onSupportChange, refreshControls, showError }) {
  const checkButton = el('check-update');
  const banner = el('update-banner');
  const restartButton = el('restart-update');
  const laterButton = el('defer-update');
  let info;
  let ready = '';
  let dismissed = '';
  let operation = '';
  let status = '';
  let percent = 0;

  function render() {
    el('update-current-version').textContent = info?.Version ? t('currentUpdateVersion', { version: info.Version }) : '';
    const readyText = ready ? t(info?.Automatic && !info.Postponed ? 'updateAutoReady' : 'updateReady', { version: ready }) : '';
    const text = readyText || (status ? t(status, { percent }) : '');
    const message = el('update-status');
    message.textContent = text;
    message.hidden = !text;
    checkButton.textContent = t(ready ? 'restartUpdate' : 'checkUpdate');
    el('update-banner-text').textContent = readyText;
    laterButton.textContent = t(info?.Automatic ? 'deferAutoUpdate' : 'deferUpdate');
    banner.hidden = !ready || dismissed === ready || operation === 'restart';
  }

  async function check() {
    if (!info?.Supported || operation || ready) return;
    operation = 'check';
    status = 'checkingUpdate';
    refreshControls();
    render();
    try {
      ready = await call('CheckUpdate');
      status = ready ? '' : 'noNewerUpdate';
    } catch {
      status = 'updateCheckFailed';
    } finally {
      operation = '';
      refreshControls();
      render();
    }
  }

  async function restart() {
    if (!ready || operation) return;
    operation = 'restart';
    refreshControls();
    render();
    try {
      await call('ApplyUpdate', ready);
      // The native helper now owns the update and is waiting for shutdown.
    } catch (error) {
      operation = '';
      try {
        info = await call('UpdateInfo');
        ready = info.ReadyVersion || '';
      } catch {
        ready = '';
      }
      status = 'updateCheckFailed';
      refreshControls();
      render();
      showError(error);
    }
  }

  checkButton.addEventListener('click', () => ready ? restart() : check());
  restartButton.addEventListener('click', restart);
  laterButton.addEventListener('click', async () => {
    if (!ready || operation) return;
    const version = ready;
    try {
      await call('DeferUpdate', version);
      info.Postponed = true;
      dismissed = version;
      render();
    } catch (error) {
      showError(error);
    }
  });
  Events.On('wails:updater:download-progress', ({ data }) => {
    if (!data?.total) return;
    percent = Math.min(100, Math.floor(100 * data.written / data.total));
    status = 'downloadingUpdate';
    render();
  });
  async function refreshInfo() {
    info = await call('UpdateInfo');
    ready = info.ReadyVersion || '';
    if (info.Postponed) dismissed = ready;
    render();
    onSupportChange();
  }
  Events.On('wails:updater:update-ready', () => refreshInfo().catch(showError));
  Events.On('wails:updater:no-update', () => { status = 'noNewerUpdate'; render(); });
  Events.On('wails:updater:error', () => { status = 'updateCheckFailed'; render(); });
  refreshInfo().catch(showError);

  return {
    get supported() { return Boolean(info?.Supported); },
    render,
    updateControls(busy) {
      checkButton.disabled = busy || Boolean(operation);
      restartButton.disabled = busy || Boolean(operation);
      laterButton.disabled = busy;
    },
  };
}
