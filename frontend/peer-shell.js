import { call, copyText } from './desktop.js';
import { t } from './i18n.js';
import { closeAfter, el, fill, openDialog, setText } from './ui.js';

const serverTexts = {
  checking: 'sshChecking', ready: 'sshResponded', timeout: 'sshTimedOut',
  refused: 'sshRefused', unreachable: 'sshUnreachable', no_ssh_banner: 'sshNoBanner',
};
const loginTexts = {
  pairing_required: 'sshNeedsPair', awaiting_approval: 'sshWaiting', authenticated: 'sshAuthenticated',
  invalid_pairing: 'sshInvalidPair', login_failed: 'sshLoginFailed', client_missing: 'sshClientMissing',
  not_checked: 'sshNotChecked', permission_denied: 'sshDenied', host_key_mismatch: 'sshHostMismatch', revoked: 'sshRevoked',
};
const unanswered = ['pairing_required', 'awaiting_approval'];
// The terminal offers to install a missing SSH client, asks for the passphrase
// of a key, which the check cannot do, and shows why a sign-in failed.
const usable = ['authenticated', 'client_missing', 'permission_denied', 'login_failed'];
// A new request replaces an approval that may work, so the dialog warns first.
const approved = [...usable, 'not_checked'];

// Connects from this PC to another one, with an approved key or by hand.
export function createPeerShell({ perform, notice, report }) {
  const dialog = el('peer-shell-dialog');
  const form = el('peer-shell-form');
  const portField = el('ssh-port');
  const request = el('ssh-request');
  const open = el('open-ssh-terminal');
  const copy = el('copy-ssh-command');
  let target = null;
  let timer = 0;

  const manual = () => form.elements['ssh-mode'].value === 'manual';

  function render() {
    const { name, port, status, login, advertised, clientMissing } = target;
    setText(el('peer-shell-title'), t('namedPeerShell', { name }));
    el('ssh-pairing').hidden = manual();
    el('ssh-account').hidden = el('ssh-account').disabled = !manual();
    setText(el('ssh-server-check'), status && t(serverTexts[status], { port }));
    setText(el('ssh-login-check'), login && t(loginTexts[login] ?? 'sshLoginFailed'));
    el('ssh-checks').hidden = !status;
    const undelivered = advertised === false && unanswered.includes(login);
    const replaces = approved.includes(login);
    setText(el('ssh-next'), replaces ? t('sshRenewEffect', { name }) : undelivered && t('sshCheckVersion'));
    // One step is next: ask for the connection first and open the terminal then.
    setText(request, t(replaces ? 'sshRenew' : 'sshRequest'));
    request.classList.toggle('secondary', replaces);
    request.hidden = !login || login === 'awaiting_approval';
    open.hidden = copy.hidden = !manual() && !usable.includes(login);
    el('ssh-client-hint').hidden = !clientMissing;
  }

  async function check() {
    const device = target;
    clearTimeout(timer);
    const latest = ++device.checks;
    let result;
    try {
      result = await call('CheckPeerSSH', device.projectID, device.deviceID);
    } catch (error) {
      if (device !== target || latest !== device.checks) return;
      device.status = device.login = '';
      render();
      report(error);
      return;
    }
    if (device !== target || latest !== device.checks) return;
    Object.assign(device, {
      port: result.port, status: result.status, login: result.login,
      advertised: result.pairing_advertised, clientMissing: result.client_missing,
    });
    if (!device.edited) fill(portField, result.port);
    render();
    if (device.login === 'awaiting_approval') timer = setTimeout(check, 4000);
  }

  // Installs a missing SSH client, which can take minutes. Returns whether the
  // person still waits here for what follows.
  async function clientReady() {
    const device = target;
    if (device.clientMissing) {
      notice('sshClientInstalling');
      await call('SetupSSHClient');
      device.clientMissing = false;
      notice();
    }
    return device === target;
  }

  function connect(control, connected) {
    if (!form.reportValidity()) return;
    const { projectID, deviceID } = target;
    perform(control, () => connected(projectID, deviceID, {
      user: el('ssh-user').value.trim(), port: portField.valueAsNumber,
      powershell: el('ssh-shell').value === 'powershell', paired: !manual(),
    }));
  }

  form.addEventListener('submit', (event) => {
    event.preventDefault();
    const { name } = target;
    connect(open, async (...device) => {
      if (!await clientReady()) return;
      const close = closeAfter(dialog);
      await call('OpenPeerShell', ...device);
      close();
      notice('sshOpened', { values: { name } });
    });
  });
  copy.addEventListener('click', () => connect(copy, async (...device) => {
    await copyText(await call('PeerShellCommand', ...device));
    notice('sshCopied');
  }));
  for (const [control, existing] of [[request, false], [el('ssh-existing'), true]]) {
    control.addEventListener('click', () => perform(control, async () => {
      const renew = !unanswered.includes(target.login);
      if (!await clientReady()) return;
      await call('RequestPeerSSH', target.projectID, target.deviceID, existing, renew);
      if (target) await check();
    }));
  }
  el('ssh-recheck').addEventListener('click', ({ currentTarget }) => perform(currentTarget, check));
  form.addEventListener('change', render);
  portField.addEventListener('input', () => { target.edited = true; });
  dialog.addEventListener('close', () => {
    clearTimeout(timer);
    target = null;
  });

  return {
    open({ entry, peer, name }) {
      target = { projectID: entry.ID, deviceID: peer.id, name, port: peer.sshPort || 22, status: 'checking', login: '', checks: 0 };
      form.reset();
      fill(portField, target.port);
      render();
      openDialog(dialog);
      check();
    },
  };
}
