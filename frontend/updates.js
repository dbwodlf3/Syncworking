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
    const text = ready ? t('updateReady', { version: ready }) : status ? t(status, { percent }) : '';
    const message = el('update-status');
    message.textContent = text;
    message.hidden = !text;
    checkButton.textContent = t(ready ? 'restartUpdate' : 'checkUpdate');
    el('update-banner-text').textContent = ready ? t('updateReady', { version: ready }) : '';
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
  laterButton.addEventListener('click', () => {
    dismissed = ready;
    render();
  });
  Events.On('wails:updater:download-progress', ({ data }) => {
    if (operation !== 'check' || !data?.total) return;
    percent = Math.min(100, Math.floor(100 * data.written / data.total));
    status = 'downloadingUpdate';
    render();
  });
  call('UpdateInfo').then((result) => {
    info = result;
    ready = info.ReadyVersion || '';
    render();
    onSupportChange();
    if (info.Supported) {
      check();
      window.setInterval(check, 6 * 60 * 60 * 1000);
    }
  }).catch(showError);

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
