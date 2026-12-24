import { call, copyText } from './desktop.js';
import { sentences, t } from './i18n.js';
import { closeAfter, el, openDialog, setText } from './ui.js';

// Decides about another PC's request to sign in to this one.
export function createSSHApproval({ attempt, perform, notice, install }) {
  const dialog = el('ssh-approval-dialog');
  const grant = el('ssh-approve');
  const match = el('ssh-approve-existing');
  const command = el('ssh-authorize-command');
  let request = null;
  let administrator = false;
  let setupNeeded = false;

  // Some versions of Windows have no folder for the keys of administrators until
  // the server has started once. The command would fail, so the server comes first.
  function showStep() {
    setText(el('ssh-approval-setup'), setupNeeded && sentences(t('sshReviewSetup'), administrator && t('sshReviewKeyNext')));
    el('ssh-administrator').hidden = !administrator || setupNeeded;
    setText(match, administrator && t(setupNeeded ? 'setupSSH' : 'sshApproveExisting'));
    grant.hidden = administrator;
  }

  const approve = (control, alreadyAuthorized) => perform(control, async () => {
    const answered = request;
    const close = closeAfter(dialog);
    if (setupNeeded) {
      notice('sshSettingUp');
      const port = await install('OpenSSH');
      setupNeeded = false;
      if (alreadyAuthorized) {
        showStep();
        if (dialog.open) {
          notice('sshServerReady', { values: { port } });
          el('ssh-administrator').scrollIntoView({ block: 'nearest' }); // The next step.
        }
        return;
      }
    }
    await call('ApprovePeerSSH', ...answered, alreadyAuthorized);
    close();
    notice('sshApproved');
  });

  grant.addEventListener('click', () => approve(grant, false));
  match.addEventListener('click', () => approve(match, true));
  el('ssh-decline').addEventListener('click', ({ currentTarget }) => perform(currentTarget, async () => {
    const close = closeAfter(dialog);
    await call('DeclinePeerSSH', ...request);
    close();
  }));
  el('copy-ssh-authorize').addEventListener('click', () => attempt(async () => {
    await copyText(command.value);
    notice('sshAuthorizeCopied');
  }));

  return {
    open: (projectID, deviceID, name, project, control) => perform(control, async () => {
      const approval = await call('PeerSSHApproval', projectID, deviceID);
      if (!approval) {
        notice('sshRequestGone', { values: { name } });
        return;
      }
      request = [projectID, deviceID, approval.request_id];
      setupNeeded = approval.setup_needed;
      // Only an administrator of Windows adds keys to an administrator's
      // account. The app then connects a key that the account already accepts.
      administrator = approval.existing_only;
      setText(el('ssh-approval-title'), t('sshRequestFrom', { name }));
      setText(el('ssh-approval-device'), deviceID);
      setText(el('ssh-approval-check'), t('sshCheckDevice', { project }));
      setText(el('ssh-approval-details'), t(administrator ? 'sshGrantAdministrator' : 'sshGrant', { name, account: approval.account }));
      setText(el('ssh-approval-key-label'), t(administrator ? 'sshKeyFingerprint' : 'sshKeyAllowed'));
      setText(el('ssh-approval-key'), approval.fingerprint);
      command.value = approval.authorize_command ?? '';
      showStep();
      openDialog(dialog);
    }),
  };
}
