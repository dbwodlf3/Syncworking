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
  let timer;
  const loginKeys = {
    pairing_required: 'sshNeedsPair', awaiting_approval: 'sshWaiting', authenticated: 'sshAuthenticated',
    invalid_pairing: 'sshInvalidPair', login_failed: 'sshLoginFailed', client_missing: 'sshClientMissing',
    not_checked: 'sshNotChecked', permission_denied: 'sshDenied', host_key_mismatch: 'sshHostMismatch', revoked: 'sshRevoked',
  };

  function render() {
    if (!target) return;
    const manual = el('ssh-manual').open;
    portInput.disabled = !manual;
    el('ssh-user').disabled = !manual;
    el('peer-shell-title').textContent = t('namedPeerShell', { name: target.name });
    statusLine.hidden = el('ssh-manual').open && portInput.valueAsNumber !== target.port;
    statusLine.textContent = t(statusKeys[target.status], { port: target.port });
    let loginMessage = target.login ? t(loginKeys[target.login] || 'sshLoginFailed') : '';
    if (target.advertised === false && ['pairing_required','awaiting_approval'].includes(target.login)) loginMessage += ' '+t('sshCheckVersion');
    el('ssh-login-status').textContent = loginMessage;
    const approval = target.approval;
    el('ssh-approval').hidden = !approval;
    if (approval) {
      const values = { name: target.name, account: approval.account, fingerprint: approval.fingerprint };
      let message = 'sshReviewGrant';
      if (approval.existing_only) {
        message = approval.auto_match ? 'sshReviewMatch' : (approval.existing_selected ? 'sshReviewExisting' : 'sshNoExistingKey');
      }
      el('ssh-approval-details').textContent = t(message, values);
      el('ssh-approve').hidden = approval.existing_only;
      el('ssh-approve-existing').hidden = !approval.auto_match && !approval.existing_selected;
    }
    el('ssh-request').hidden = target.login === 'awaiting_approval';
    el('ssh-request').textContent = t(target.login === 'authenticated' ? 'sshRenew' : 'sshRequest');
  }

  function connect(copy) {
    if (!target || !form.reportValidity()) return;
    const { projectID, deviceID, name } = target;
    const options = {
      user: el('ssh-user').value.trim(),
      port: portInput.valueAsNumber,
      powershell: el('ssh-shell').value === 'powershell',
      paired: !el('ssh-manual').open,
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
  el('ssh-manual').addEventListener('toggle', render);
  dialog.addEventListener('close', () => { target = null; clearTimeout(timer); });

  async function check(selection) {
    if (!selection || target !== selection) return;
    clearTimeout(timer);
    const revision = ++selection.revision;
    const [probe, review] = await Promise.allSettled([
      call('CheckPeerSSH', selection.projectID, selection.deviceID),
      call('PeerSSHApproval', selection.projectID, selection.deviceID),
    ]);
    if (target !== selection || revision !== selection.revision) return;
    selection.approval = review.status === 'fulfilled' ? review.value : null;
    if (probe.status === 'fulfilled') {
      const result = probe.value;
      selection.port = result.port;
      selection.status = result.status;
      selection.login = result.login;
      selection.advertised = result.pairing_advertised;
      if (!selection.edited) portInput.value = result.port;
    } else {
      selection.status = 'unreachable';
      selection.login = 'not_checked';
    }
    render();
    if (selection.login === 'awaiting_approval') timer = setTimeout(() => check(selection), 4000);
  }

  function request(existing) {
    const selection = target;
    if (!selection) return;
    return perform(async () => {
      const renew = ['authenticated', 'invalid_pairing', 'host_key_mismatch', 'permission_denied', 'login_failed', 'revoked'].includes(selection.login);
      await call('RequestPeerSSH', selection.projectID, selection.deviceID, existing, renew);
      await check(selection);
    });
  }

  function approve(existing) {
    const selection = target;
    if (!selection?.approval) return;
    const id = selection.approval.request_id;
    return perform(async () => {
      await call('ApprovePeerSSH', selection.projectID, selection.deviceID, id, existing);
      if (target !== selection) return;
      notice('sshApproved');
      await check(selection);
    });
  }
  el('ssh-request').addEventListener('click', () => request(false));
  el('ssh-existing').addEventListener('click', () => request(true));
  el('ssh-approve').addEventListener('click', () => approve(false));
  el('ssh-approve-existing').addEventListener('click', () => approve(true));
  el('ssh-recheck').addEventListener('click', () => check(target));

  function open(projectID, deviceID, name, configuredPort) {
    const selection = { name, projectID, deviceID, port: configuredPort || 22, status: 'checking', revision: 0 };
    target = selection;
    form.reset();
    el('ssh-manual').open = false;
    portInput.value = selection.port;
    notice();
    render();
    dialog.showModal();
    check(selection);
  }

  function updateControls(busy) {
    el('setup-ssh-server').disabled = busy || Boolean(installing);
  }

  return { render, setup, open, updateControls };
}
