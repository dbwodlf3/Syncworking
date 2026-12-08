import { call, copyText } from './desktop.js';
import { t } from './i18n.js';
import { el } from './ui.js';

export function createPeerShell({ perform, notice, refreshControls, showError }) {
  const dialog = el('peer-shell-dialog');
  const form = el('peer-shell-form');
  let target;
  let installing;

  function render() {
    if (target) el('peer-shell-title').textContent = t('namedPeerShell', { name: target.name });
  }

  function connect(copy) {
    if (!target || !form.reportValidity()) return;
    const { projectID, deviceID, name } = target;
    const options = {
      user: el('ssh-user').value.trim(),
      port: el('ssh-port').valueAsNumber,
      powershell: el('ssh-shell').value === 'powershell',
    };
    return perform(async () => {
      if (copy) {
        await copyText(await call('PeerShellCommand', projectID, deviceID, options));
        notice('sshCopied');
      } else {
        await call('OpenPeerShell', projectID, deviceID, options);
        dialog.close();
        notice('sshOpened', { values: { name } });
      }
    });
  }

  function setup() {
    if (installing) return installing;
    notice('sshSettingUp');
    installing = call('SetupSSHServer').then(() => notice('sshServerReady')).finally(() => {
      installing = null;
      refreshControls();
    });
    refreshControls();
    return installing;
  }

  form.addEventListener('submit', (event) => {
    event.preventDefault();
    connect(false);
  });
  el('copy-ssh-command').addEventListener('click', () => connect(true));
  el('cancel-peer-shell').addEventListener('click', () => dialog.close());
  el('setup-ssh-server').addEventListener('click', () => setup().catch(showError));
  dialog.addEventListener('close', () => { target = null; });

  function open(projectID, deviceID, name) {
    target = { projectID, deviceID, name };
    form.reset();
    notice();
    render();
    dialog.showModal();
    el('ssh-user').focus();
  }

  function updateControls(busy) {
    el('setup-ssh-server').disabled = busy || Boolean(installing);
  }

  return { render, setup, open, updateControls };
}
