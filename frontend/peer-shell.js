import { call, copyText } from './desktop.js';
import { t } from './i18n.js';
import { el } from './ui.js';

export function createPeerShell({ perform, notice, refreshControls, showError }) {
  const dialog = el('peer-shell-dialog');
  const form = el('peer-shell-form');
  const portInput = el('ssh-port');
  const statusLine = el('peer-shell-status');
  const statusKeys = {
    checking: 'sshChecking', ready: 'sshResponded', timeout: 'sshTimedOut',
    refused: 'sshRefused', unreachable: 'sshUnreachable', no_ssh_banner: 'sshNoBanner',
  };
  let target;
  let installing;

  function render() {
    if (!target) return;
    el('peer-shell-title').textContent = t('namedPeerShell', { name: target.name });
    statusLine.hidden = portInput.valueAsNumber !== target.port;
    statusLine.textContent = t(statusKeys[target.status], { port: target.port });
  }

  function connect(copy) {
    if (!target || !form.reportValidity()) return;
    const { projectID, deviceID, name } = target;
    const options = {
      user: el('ssh-user').value.trim(),
      port: portInput.valueAsNumber,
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
    installing = call('SetupSSHServer').then((port) => notice('sshServerReady', { values: { port } })).finally(() => {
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
  portInput.addEventListener('input', () => {
    if (target) target.edited = true;
    render();
  });
  dialog.addEventListener('close', () => { target = null; });

  function open(projectID, deviceID, name, configuredPort) {
    const selection = { name, projectID, deviceID, port: configuredPort || 22, status: 'checking' };
    target = selection;
    form.reset();
    portInput.value = selection.port;
    notice();
    render();
    dialog.showModal();
    el('ssh-user').focus();
    call('CheckPeerSSH', projectID, deviceID).then((result) => {
      if (target !== selection) return;
      selection.port = result.port;
      selection.status = result.status;
      if (!selection.edited) portInput.value = result.port;
      render();
    }).catch(() => {
      if (target !== selection) return;
      selection.status = 'unreachable';
      render();
    });
  }

  function updateControls(busy) {
    el('setup-ssh-server').disabled = busy || Boolean(installing);
  }

  return { render, setup, open, updateControls };
}
