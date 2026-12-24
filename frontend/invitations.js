import { call, copyText } from './desktop.js';
import { clock, t } from './i18n.js';
import { canManage } from './project.js';
import { el, focusHeading, setLabel, setOptions, setProblem, setText, toggleDetails, updateRows } from './ui.js';

const outcomes = { declined: 'inviteDeclined', expired: 'inviteExpired', unanswered: 'inviteUnanswered' };

// Everything between a Manager and a PC that is not part of the project yet:
// the options to invite one, an invitation on its way and a request to join.
export function createInvitations({ getProject, attempt, perform, notice, nearby }) {
  const pending = el('pending');
  const options = el('invite');
  const toggle = el('toggle-invite');
  let chosenAddress = '';
  let request = '';
  let offered = ''; // The project that showed the options because nobody has joined it.
  const code = el('host-approval-code');
  const problem = el('host-approval-error');

  function renderRequest(id, offer) {
    pending.hidden = !offer;
    const next = offer ? `${id}/${offer.DeviceID}` : '';
    if (next !== request) {
      pending.reset();
      setProblem(code, problem, false);
    }
    request = next;
    code.disabled = !offer;
    if (!offer) return;
    // Only the person at the other PC can read these characters there. Typing
    // them proves which PC is asking, which a look at two long IDs does not.
    const { RequiresCode: digits } = offer;
    setText(el('request-name'), offer.Name);
    setText(el('request-address'), offer.Address);
    setText(el('request-id'), offer.DeviceID);
    code.dataset.invalid = digits ? 'enterApprovalCode' : 'enterDeviceId';
    setText(pending.querySelector('label'), t(code.dataset.invalid));
    code.pattern = digits ? '[0-9]{2}' : '[A-Z2-7]{7}';
    code.maxLength = digits ? 2 : 7;
    pending.querySelector('details').hidden = !digits;
    code.inputMode = digits ? 'numeric' : 'text';
  }

  const matches = ({ DeviceID, RequiresCode }) => RequiresCode || DeviceID.startsWith(code.value);

  function renderSent(sent) {
    el('sent-invitation').hidden = !sent;
    if (!sent) return;
    setText(el('sent-invitation-name'), sent.Name);
    setText(el('sent-invitation-state'), t(outcomes[sent.Outcome] ?? 'inviteAwaitingUntil', { time: clock(sent.Expires) }));
    setText(el('cancel-direct-invitation'), t(sent.Outcome ? 'close' : 'cancelInvite'));
  }

  function renderAddresses(addresses) {
    const select = el('lan');
    setOptions(select, addresses.length ? addresses.map(({ ip, adapter, linkLocal, recommended }) => {
      const quality = linkLocal ? t('autoAssigned') : recommended ? t('recommended') : '';
      return [ip, [adapter, ip, quality].filter(Boolean).join(' · ')];
    }) : [['', t('noLan')]]);
    select.value = addresses.some(({ ip }) => ip === chosenAddress) ? chosenAddress : addresses[0]?.ip ?? '';
    el('issue-button').disabled = !addresses.length;
  }

  function renderCode(code) {
    const expired = code && Date.now() >= code.Expires * 1000;
    el('invitation').hidden = !code;
    el('issued-code').parentElement.hidden = Boolean(expired);
    if (!code) return;
    if (el('issued-code').value !== code.Code) el('issued-code').value = code.Code;
    setText(el('code-expiry'), t(expired ? 'codeExpired' : 'codeExpiry', { time: clock(code.Expires) }));
  }

  function setupTarget(row) {
    const send = row.querySelector('button');
    send.addEventListener('click', () => {
      const { id } = getProject();
      perform(send, () => call('SendDirectInvitation', id, row.item.id));
    });
  }

  function paintTarget(row, { id, Name, NameConflict, problem }) {
    const send = row.querySelector('button');
    setText(row.querySelector('strong'), Name);
    setText(row.querySelector('.device-id'), id.slice(0, 12));
    row.querySelector('.record-problem').hidden = !NameConflict;
    setText(row.querySelector('.target-note'), problem);
    send.hidden = Boolean(problem);
    setLabel(send, t('sendInvite'), Name);
  }

  // A project without other PCs does nothing yet, so inviting one is what comes
  // next. The options close again once somebody has joined, and not because the
  // state has changed otherwise: the code in them may be on its way already.
  function offerInvitation(id, state) {
    if (offered === id && state?.Sync.peers?.length) {
      toggleDetails(toggle, options, false);
      offered = '';
    } else if (offered !== id && !toggle.hidden && state.State === 'alone') {
      toggleDetails(toggle, options, true);
      offered = id;
    }
  }

  function render({ id, state }) {
    const canInvite = canManage(state?.Entry) && state.Sync.running && state.State !== 'unknown';
    const offer = canInvite && state.Pending;
    const sent = canInvite && !offer && state.Sent;
    const inviting = options.contains(document.activeElement);
    renderRequest(id, offer);
    renderSent(sent);
    // One invitation at a time: until it is answered there is nothing to choose.
    toggle.hidden = !canInvite || Boolean(offer || (sent && !sent.Outcome));
    if (toggle.hidden) toggleDetails(toggle, options, false);
    // The answer to the code that somebody has just passed on takes its place.
    if (inviting && offer) focusHeading(pending);
    offerInvitation(id, state);
    if (options.hidden) return;
    renderAddresses(state.Sync.lan ?? []);
    renderCode(state.Code);
    const { problem, targets } = nearby.inviteTargets(state.Sync.peers);
    setText(el('direct-status'), problem);
    updateRows(el('direct-targets'), targets, 'direct-target', setupTarget, paintTarget);
  }

  toggle.addEventListener('click', () => {
    toggleDetails(toggle, options);
    render(getProject());
  });
  el('lan').addEventListener('change', ({ target }) => { chosenAddress = target.value; });
  el('issue').addEventListener('submit', (event) => {
    event.preventDefault();
    const { id } = getProject();
    perform(el('issue-button'), () => call('CreateCode', id, el('lan').value));
  });
  el('copy').addEventListener('click', () => attempt(async () => {
    await copyText(el('issued-code').value);
    notice('codeCopied');
  }));
  pending.addEventListener('submit', (event) => {
    event.preventDefault();
    const { id, state: { Pending: offer } } = getProject();
    setProblem(code, problem, !matches(offer));
    if (!matches(offer)) return code.select();
    perform(el('approve'), () => offer.RequiresCode
      ? call('ApproveGuestWithCode', id, offer.DeviceID, code.value)
      : call('DecideGuest', id, offer.DeviceID, true));
  });
  code.addEventListener('input', () => setProblem(code, problem, false));
  // Input methods for Japanese and Chinese may write wide letters and digits.
  code.addEventListener('change', () => { code.value = code.value.normalize('NFKC').toUpperCase(); });
  el('deny').addEventListener('click', ({ currentTarget }) => {
    const { id, state: { Pending: offer } } = getProject();
    perform(currentTarget, () => call('DecideGuest', id, offer.DeviceID, false));
  });
  el('cancel-direct-invitation').addEventListener('click', ({ currentTarget }) => {
    const { id } = getProject();
    perform(currentTarget, () => call('CancelDirectInvitation', id));
  });

  return {
    render,
    reset() {
      chosenAddress = offered = '';
      toggleDetails(toggle, options, false);
    },
    choose() {
      if (toggle.hidden) return;
      toggleDetails(toggle, options, true);
      render(getProject());
      options.scrollIntoView({ block: 'nearest' });
      focusHeading(options);
    },
    // Leads to the request behind a list entry that asks for a review.
    review() {
      if (pending.hidden) return;
      pending.scrollIntoView({ block: 'center' });
      code.focus({ preventScroll: true });
    },
  };
}
