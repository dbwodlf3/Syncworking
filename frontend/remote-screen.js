import { call } from './desktop.js';
import { t, translateError } from './i18n.js';
import { el, setMessage } from './ui.js';

export function createRemoteScreen({ perform, notice, showError, refreshControls }) {
  const dialog = el('screen-setup-dialog');
  const progress = new Map();
  const installs = new Map();
  let target;

  function render() {
    for (const [tool, result] of progress) {
      const text = result.error ? translateError(result.error) : t(result.key, { tool });
      setMessage(tool.toLowerCase() + '-status', text);
    }
    if (!target) return;
    el('screen-setup-title').textContent = t('openNamedPeerDesktop', { name: target.name });
    el('screen-setup-help').textContent = t(target.missing ? 'screenNeedsViewer' : 'screenNeedsPair', { name: target.name });
    el('screen-pair').textContent = t(target.missing ? 'screenInstallConnect' : 'screenPair');
    el('screen-stream').hidden = target.missing;
  }

  async function installTool(tool) {
    progress.set(tool, { key: 'screenInstalling' });
    render();
    try {
      await call('InstallScreenTool', tool);
      progress.set(tool, { key: tool === 'Sunshine' ? 'screenHostOpened' : 'screenViewerReady' });
    } catch (error) {
      progress.set(tool, { error: error?.message || String(error) });
      throw error;
    } finally {
      render();
    }
  }

  function install(tool) {
    if (installs.has(tool)) return installs.get(tool);
    const pending = installTool(tool).finally(() => {
      installs.delete(tool);
      refreshControls();
    });
    installs.set(tool, pending);
    refreshControls();
    return pending;
  }

  async function launch(peer, pair) {
    const viewer = await call(pair ? 'PairPeerDesktop' : 'OpenPeerDesktop', peer.projectID, peer.deviceID);
    if (dialog.open) dialog.close();
    const key = viewer.pairing ? 'screenEnterPIN' : viewer.reused ? 'peerDesktopAlreadyOpen' : 'peerDesktopRequested';
    notice(key, { values: { name: peer.name } });
  }

  el('install-moonlight').addEventListener('click', () => install('Moonlight').catch(showError));
  el('setup-sunshine').addEventListener('click', () => install('Sunshine').catch(showError));
  el('close-screen-setup').addEventListener('click', () => dialog.close());
  el('screen-stream').addEventListener('click', () => perform(() => launch(target, false)));
  el('screen-pair').addEventListener('click', () => perform(async () => {
    const peer = target;
    let pair = true;
    if (peer.missing) {
      notice('screenInstalling', { values: { tool: 'Moonlight' } });
      await install('Moonlight');
      if (!dialog.open || target !== peer) return;
      peer.missing = false;
      render();
      pair = (await call('PeerDesktopStatus', peer.projectID, peer.deviceID)) !== 'ready';
    }
    if (dialog.open && target === peer) await launch(peer, pair);
  }));
  dialog.addEventListener('close', () => { target = null; });

  return {
    render, install,
    updateControls(busy) {
      el('install-moonlight').disabled = busy || installs.has('Moonlight');
      el('setup-sunshine').disabled = busy || installs.has('Sunshine');
    },
    open: (projectID, deviceID, name) => perform(async () => {
      notice('screenChecking', { values: { name } });
      const status = await call('PeerDesktopStatus', projectID, deviceID);
      const peer = { projectID, deviceID, name, missing: status === 'install' };
      if (status === 'ready') {
        await launch(peer, false);
        return;
      }
      target = peer;
      notice();
      render();
      dialog.showModal();
      el('screen-pair').focus();
    }),
  };
}
