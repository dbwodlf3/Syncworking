import { call, copyText } from './desktop.js';
import { locale, t } from './i18n.js';
import { el } from './ui.js';

export function createInvitations({ getProject, perform, submitAction, notice, update, reloadProject, refreshControls }) {
  const codes = new Map();
  let approvalRequest = '';
  let lanOverride = '';
  let lanKey = '';

  function render(selected, state) {
    const canInvite = state?.Entry?.Role === 'host' && Boolean(state?.Sync.running);
    // A code belongs to the running invitation server, including when the
    // engine exits without the user pressing Stop.
    if (state && !canInvite) codes.delete(selected);
    el('toggle-invite').hidden = !canInvite;
    if (!canInvite) showInviteOptions(false);
    el('guest-approval').hidden = !state?.ApprovalCode;
    el('guest-approval-code').textContent = state?.ApprovalCode || '';
    paintLAN(state?.Sync.lan || []);

    const hasRequest = Boolean(canInvite && state?.Pending);
    el('pending').hidden = !hasRequest;
    const settingsButton = el('show-project-settings');
    settingsButton.toggleAttribute('data-pending-request', hasRequest);
    const settingsLabel = t(hasRequest ? 'projectSettingsWithRequest' : 'projectSettings');
    settingsButton.setAttribute('aria-label', settingsLabel);
    settingsButton.title = settingsLabel;
    el('request-name').textContent = state?.Pending?.Name || '';
    el('request-address').textContent = state?.Pending?.Address || '';
    el('request-id').textContent = state?.Pending?.DeviceID || '';
    const request = state?.Pending;
    const requestKey = request ? `${selected}/${request.DeviceID}` : '';
    if (requestKey !== approvalRequest) {
      approvalRequest = requestKey;
      el('host-approval-code').value = '';
    }
    el('host-approval').hidden = !request?.RequiresCode;
    const sent = !canInvite || state?.Pending ? null : state?.Sent;
    el('sent-invitation').hidden = !sent;
    const sentName = sent?.Name || '';
    if (el('sent-invitation-name').textContent !== sentName) el('sent-invitation-name').textContent = sentName;
    const expiry = sent ?
      t('inviteAwaitingUntil', { time: new Date(sent.Expires * 1000).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' }) }) : '';
    if (el('sent-invitation-expiry').textContent !== expiry) el('sent-invitation-expiry').textContent = expiry;

    renderCode(selected);
  }

  function expired(id) {
    const code = codes.get(id);
    return Boolean(code && Date.now() >= code.Expires * 1000);
  }

  function renderCode(id) {
    if (expired(id)) codes.delete(id);
    const code = codes.get(id);
    el('invitation').hidden = !code;
    el('issued-code').value = code?.Code || '';
  }

  function updateControls(state) {
    const invitationBusy = Boolean(state?.Pending || state?.Sent);
    el('issue-button').disabled ||= invitationBusy || !el('lan').value;
    for (const button of el('direct-targets').querySelectorAll('button')) {
      button.disabled ||= invitationBusy || !state?.Entry?.Project.Folders?.length;
    }
  }

  for (const [id, approve] of [['approve', true], ['deny', false]]) {
    el(id).addEventListener('click', () => {
      const { id: selected, state } = getProject();
      const request = state?.Pending;
      if (!request) return;
      const field = el('host-approval-code');
      const requiresCode = approve && request.RequiresCode;
      if (requiresCode && !/^[0-9]{2}$/.test(field.value)) {
        notice('enterApprovalCode', { error: true });
        field.focus();
        return;
      }
      perform(async () => {
        const next = requiresCode ? await call('ApproveGuestWithCode', selected, request.DeviceID, field.value) :
          await call('DecideGuest', selected, request.DeviceID, approve);
        codes.delete(selected);
        await update(next);
      });
    });
  }

  el('host-approval-code').addEventListener('keydown', (event) => {
    if (event.key === 'Enter') el('approve').click();
  });

  function showInviteOptions(open) {
    el('invite').hidden = !open;
    el('toggle-invite').setAttribute('aria-expanded', String(open));
  }

  el('toggle-invite').addEventListener('click', () => showInviteOptions(el('invite').hidden));
  submitAction('issue', async () => {
    const { id } = getProject();
    codes.set(id, await call('CreateCode', id, el('lan').value));
    renderCode(getProject().id);
  });
  el('cancel-direct-invitation').addEventListener('click', () => perform(async () => {
    await call('CancelDirectInvitation', getProject().id);
    await reloadProject();
    notice('inviteCancelled');
  }));

  function paintLAN(addresses) {
    const select = el('lan');
    const key = JSON.stringify([locale(), addresses]);
    if (key !== lanKey) {
      lanKey = key;
      const options = addresses.map(address => {
        const adapter = address.adapter;
        const status = address.linkLocal ? t('autoAssigned') : address.recommended ? t('recommended') : '';
        const label = [adapter, address.ip, status].filter(Boolean).join(' · ');
        return new Option(label, address.ip);
      });
      if (!options.length) options.push(new Option(t('noLan'), ''));
      select.replaceChildren(...options);
    }
    select.disabled = !addresses.length;
    if (!addresses.some(address => address.ip === lanOverride)) lanOverride = '';
    select.value = lanOverride || addresses[0]?.ip || '';
  }

  el('lan').addEventListener('change', () => {
    lanOverride = el('lan').value;
    paintLAN(getProject().state?.Sync.lan || []);
    refreshControls();
  });
  el('copy').addEventListener('click', () => perform(async () => {
    await copyText(el('issued-code').value);
    notice('codeCopied');
  }));

  function sendInvitation(peerID) {
    perform(async () => {
      const { id: project } = getProject();
      await call('SendDirectInvitation', project, peerID);
      codes.delete(project);
      renderCode(project);
      await reloadProject();
      if (getProject().id === project) {
        showInviteOptions(false);
        el('sent-invitation').focus({ preventScroll: true });
      }
    });
  }

  function reset() {
    lanOverride = '';
    showInviteOptions(false);
    el('code-invite').open = false;
  }

  function clearCode(id) {
    codes.delete(id);
  }

  return { render, updateControls, expired, clearCode, reset, sendInvitation };
}
