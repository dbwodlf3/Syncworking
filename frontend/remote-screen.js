import { call } from './desktop.js';
import { t } from './i18n.js';
import { el, openDialog, setText } from './ui.js';

export function createRemoteScreen({ perform, notice, install }) {
  const dialog = el('screen-setup-dialog');
  let target = null;

  function render() {
    const { name, missing } = target;
    setText(el('screen-setup-title'), t('openNamedPeerDesktop', { name }));
    setText(el('screen-setup-help'), t(missing ? 'screenNeedsViewer' : 'screenNeedsPair', { name }));
    setText(el('screen-pair'), t(missing ? 'screenInstallConnect' : 'screenPair'));
    el('screen-stream').hidden = missing;
  }

  const status = ({ projectID, deviceID }) => call('PeerDesktopStatus', projectID, deviceID);

  async function launch(device, pair) {
    const { projectID, deviceID, name } = device;
    const viewer = await call(pair ? 'PairPeerDesktop' : 'OpenPeerDesktop', projectID, deviceID);
    if (device === target) dialog.close();
    notice(viewer.pairing ? 'screenEnterPIN' : viewer.reused ? 'peerDesktopAlreadyOpen' : 'peerDesktopRequested', { values: { name } });
  }

  el('screen-stream').addEventListener('click', ({ currentTarget }) => perform(currentTarget, () => launch(target, false)));
  el('screen-pair').addEventListener('click', ({ currentTarget }) => perform(currentTarget, async () => {
    const device = target;
    const waiting = () => dialog.open && device === target;
    let pair = true;
    if (device.missing) {
      notice('screenInstalling', { values: { tool: 'Moonlight' } });
      await install('Moonlight');
      if (!waiting()) return;
      device.missing = false;
      notice();
      render();
      pair = await status(device) !== 'ready';
    }
    if (waiting()) await launch(device, pair);
  }));

  return {
    open: ({ entry, peer, name }, control) => perform(control, async () => {
      const device = { projectID: entry.ID, deviceID: peer.id, name };
      notice('screenChecking', { values: { name } });
      const answer = await status(device);
      if (answer === 'ready') {
        await launch(device, false);
        return;
      }
      target = { ...device, missing: answer === 'install' };
      notice();
      render();
      openDialog(dialog);
    }),
  };
}
