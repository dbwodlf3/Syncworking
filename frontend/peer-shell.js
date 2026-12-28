import { call, copyText, errorText } from './desktop.js';
import { t, translateError } from './i18n.js';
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
// A new request replaces an approval that may work, so the dialog warns first.
const approved = ['authenticated', 'client_missing', 'not_checked', 'permission_denied', 'login_failed'];
// The terminal can do more than the check: it waits longer for the server,
// offers to install a missing SSH client, asks for the passphrase of a key and
// shows what is wrong.
const usable = [...approved, 'host_key_mismatch', 'invalid_pairing'];

// Connects from this PC to another one, with an approved key or by hand.
export function createPeerShell({ perform, notice, report }) {
  const dialog = el('peer-shell-dialog');
  const form = el('peer-shell-form');
  const portField = el('ssh-port');
  const request = el('ssh-request');
  const choose = el('ssh-existing');
  const recheck = el('ssh-recheck');
  const open = el('open-ssh-terminal');
  const copy = el('copy-ssh-command');
  const approvals = new Map(); // The last answer of each device with one, so that its terminal opens without a wait.
  let target = null;
  let timer = 0;

  const manual = () => form.elements['ssh-mode'].value === 'manual';

  function render() {
    const { name, port, status, login, advertised, clientMissing, problem } = target;
    setText(el('peer-shell-title'), t('namedPeerShell', { name }));
    el('ssh-pairing').hidden = manual();
    el('ssh-account').hidden = el('ssh-account').disabled = !manual();
    setText(el('ssh-server-check'), problem ? translateError(problem) : status && t(serverTexts[status], { port }));
    // What is remembered about an approval is no answer of this check.
    const known = status !== 'checking' || login === 'awaiting_approval';
    setText(el('ssh-login-check'), status && t(loginTexts[known ? login : 'not_checked'] ?? 'sshLoginFailed'));
    el('ssh-checks').hidden = !status;
    const undelivered = advertised === false && unanswered.includes(login);
    const replaces = approved.includes(login);
    setText(el('ssh-next'), replaces ? t('sshRenewEffect', { name }) : undelivered && t('sshCheckVersion'));
    // One step is next: ask for the connection first and open the terminal then.
    setText(request, t(replaces ? 'sshRenew' : 'sshRequest'));
    request.classList.toggle('secondary', replaces);
    request.hidden = !login || login === 'awaiting_approval';
    choose.hidden = !login; // Another key replaces an approval too.
    // The check runs by itself at first, and until a request has its answer.
    recheck.hidden = login ? login === 'awaiting_approval' : status === 'checking';
    open.hidden = !manual() && !usable.includes(login);
    open.classList.toggle('secondary', !manual() && !replaces);
    copy.hidden = open.hidden || Boolean(clientMissing);
    el('ssh-client-hint').hidden = !clientMissing;
  }

  async function check() {
    const device = target;
    clearTimeout(timer);
    if (!device || document.hidden) return;
    const latest = ++device.checks;
    let result;
    try {
      result = await call('CheckPeerSSH', device.projectID, device.deviceID);
    } catch (error) {
      if (device !== target || latest !== device.checks) return;
      if (device.login === 'awaiting_approval') { // The request is still open, and the next check may work.
        device.problem = errorText(error);
        if (!document.hidden) timer = setTimeout(check, 4000);
      } else {
        device.status = device.login = '';
        report(error);
      }
      render();
      return;
    }
    if (device !== target || latest !== device.checks) return;
    const answer = { port: result.port, login: result.login, advertised: result.pairing_advertised };
    if (approved.includes(answer.login)) approvals.set(device.deviceID, answer);
    else approvals.delete(device.deviceID);
    Object.assign(device, answer, { status: result.status, clientMissing: result.client_missing, problem: '' });
    if (!device.edited) fill(portField, result.port);
    render();
    if (!document.hidden && device.login === 'awaiting_approval') timer = setTimeout(check, 4000);
  }

  document.addEventListener('visibilitychange', () => {
    if (document.hidden) clearTimeout(timer);
    else if (target?.login === 'awaiting_approval' || target?.status === 'checking') check();
  });

  // Installs a missing SSH client, which can take minutes. Returns whether the
  // person still waits here for what follows.
  async function clientReady() {
    const device = target;
    if (!device.clientMissing) return true;
    notice('sshClientInstalling');
    await call('SetupSSHClient');
    if (target) { // The dialog may have been opened again meanwhile.
      target.clientMissing = false;
      render();
    }
    if (device !== target) return false;
    notice();
    return true;
  }

  function connect(control, connected) {
    if (!form.reportValidity()) return;
    const { projectID, deviceID, login } = target;
    perform(control, () => connected(projectID, deviceID, {
      user: el('ssh-user').value.trim(), port: portField.valueAsNumber,
      powershell: el('ssh-shell').value === 'powershell', paired: !manual(),
      keep_open: login === 'login_failed',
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
  for (const [control, existing] of [[request, false], [choose, true]]) {
    control.addEventListener('click', () => perform(control, async () => {
      const device = target;
      const renew = !unanswered.includes(device.login);
      if (!await clientReady()) return;
      if (await call('RequestPeerSSH', device.projectID, device.deviceID, existing, renew) === 'requested') {
        approvals.delete(device.deviceID); // The request has replaced it.
        device.login = 'awaiting_approval';
      }
      if (target) await check();
    }));
  }
  recheck.addEventListener('click', () => perform(recheck, check));
  form.addEventListener('change', render);
  portField.addEventListener('input', () => { target.edited = true; });
  dialog.addEventListener('close', () => {
    clearTimeout(timer);
    target = null;
  });

  return {
    open({ entry, peer, name }) {
      target = {
        projectID: entry.ID, deviceID: peer.id, name, login: '', ...approvals.get(peer.id),
        port: peer.sshPort || 22, status: 'checking', checks: 0,
      };
      form.reset();
      fill(portField, target.port);
      render();
      openDialog(dialog);
      check();
    },
  };
}
