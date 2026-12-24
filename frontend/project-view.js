import { call } from './desktop.js';
import { locale, sentences, t, translateError, translates } from './i18n.js';
import { lendsCommands, runsCommands } from './peer-commands.js';
import { allowsSignIn, canManage, missingAt, projectName, syncState } from './project.js';
import { disconnectProject } from './project-removal.js';
import { announce, confirmChange, el, focusHeading, setState, setText } from './ui.js';

// The parts of the project page around its folders and devices: the name, what
// is wrong with the project, its sync state and this PC's request to join it.
export function createProjectView({ perform, notice, isRunning, leave, binary, onTakeOver }) {
  const problem = el('project-error');
  const wayOn = problem.querySelector('button');
  const toggle = el('sync-toggle');
  let project;

  const count = (number) => number.toLocaleString(locale());

  async function removeUnreadable({ id, name, file }) {
    const effect = sentences(t('removalEffect'), lendsCommands(project.catalog, id) && t('removalCommands'), t('removalKeepsFiles'));
    if (!await confirmChange({ action: t('removeProject'), name, identifier: file, effect, danger: true })) return;
    perform(wayOn, async () => {
      await call('RemoveProject', id);
      leave(id);
      notice('removed', { prefix: name });
    });
  }

  // Leads to the first folder with a problem, where it can be solved.
  function showFolder() {
    const row = el('folders').querySelector('li:has([data-state="error"])');
    row.scrollIntoView({ block: 'center' });
    row.querySelector('.record-actions button:not([hidden])').focus({ preventScroll: true });
  }

  // Returns what is wrong, with a label and an action that lead on from there.
  function problemOf({ id, state, error, item }) {
    if (item?.file) {
      return [[translateError(item.reason), t('unreadableHelp'), item.file].join('\n'), 'removeProject', () => removeUnreadable(item)];
    }
    if (error) return [t('statusError', { error: translateError(error) }), 'retryRead', () => perform(wayOn, () => {})];
    if (!state) return [];
    const reason = translateError(state.Sync.error || state.JoinError);
    if (reason && !state.Sync.error && !state.WaitingID) return [reason, 'close', () => perform(wayOn, () => call('CancelReconnect', id))];
    const errors = new Map(state.Sync.folders?.map(({ ID, Error }) => [ID, translateError(Error)]));
    const failed = state.Entry?.Project.Folders?.filter(({ ID }) => errors.get(ID)) ?? [];
    if (failed.length) {
      const lines = failed.map(({ ID, Name }) => `${Name}: ${errors.get(ID)}`);
      return [[reason, ...lines].filter(Boolean).join('\n'), 'reviewFolder', showFolder];
    }
    if (state.Entry || state.WaitingID) return [reason];
    if (!reason) return [t('missingProject'), 'backToProjects', () => perform(wayOn, () => leave(id))];
    return [reason, 'removeFromList', () => perform(wayOn, async () => {
      await call('StopProject', id);
      leave(id);
    })];
  }

  wayOn.addEventListener('click', () => problemOf(project)[2]());
  // The old entry of a PC that joined again is no further device.
  const devicesOf = ({ peers }) => peers?.filter((peer) => !peer.replaced) ?? [];
  const connectedTo = (sync) => devicesOf(sync).filter((peer) => peer.connected).length;

  // The others exchange their changes only through the Manager.
  const servesOthers = ({ Entry, Sync }) => canManage(Entry) && devicesOf(Sync).length > 1;

  // Stopping can be taken back with one click, but not the end of a command.
  const endsCommands = ({ id, state, catalog }) => state.Sync.running && runsCommands(catalog, id);

  toggle.addEventListener('click', async () => {
    const { id, state } = project;
    const { Entry, Sync } = state;
    if (endsCommands(project)) {
      const effect = sentences(servesOthers(state) && t('stopManagerHint'), t('stopSyncCommands'), t('commandsLeave'));
      if (!await confirmChange({ action: t('stopSync'), name: projectName(Entry), effect, danger: true })) return;
    }
    perform(toggle, () => Sync.running ? call('StopProject', id) : call('OpenProject', id, binary()));
  });
  el('cancel-join').addEventListener('click', ({ currentTarget }) => perform(currentTarget, async () => {
    const { id, state } = project;
    await call(state.Entry ? 'CancelReconnect' : 'StopProject', id);
    if (!state.Entry) leave(id, 'join');
  }));
  el('keep-deleted').addEventListener('click', ({ currentTarget }) => perform(currentTarget, async () => {
    const { id, state: { Entry } } = project;
    const remaining = await disconnectProject(id);
    leave(id);
    notice('askForInvite', { prefix: projectName(Entry), ...(remaining && { key: '', message: remaining, error: true }) });
  }));
  el('confirm-reconnect').addEventListener('click', async ({ currentTarget }) => {
    const { id, state: { Entry, JoinDeletions } } = project;
    const effect = [el('reconnect-folders').textContent, t('applyDeletionsEffect')].filter(Boolean).join('\n\n');
    if (!await confirmChange({ action: t('applyDeletions'), name: projectName(Entry), effect, danger: true })) return;
    perform(currentTarget, () => call('ConfirmReconnect', id, JoinDeletions));
  });
  el('take-over-project').addEventListener('click', async ({ currentTarget }) => {
    const { Entry, Sync } = project.state;
    let deletions;
    await perform(currentTarget, async () => { deletions = await call('UnsentDeletions', Entry.ID); });
    if (!deletions) return;
    const { Count, Unchecked } = deletions;
    const effects = [
      t('takeOverEffect'),
      t('takeOverOnce'),
      Sync.remaining && t('takeOverRemaining', { count: count(Sync.remaining) }),
      Count && t('takeOverDeletions', { count: count(Count) }),
      Unchecked && t('takeOverUnchecked', { folders: Unchecked.join(', ') }),
    ];
    const change = { action: t('takeOver'), name: projectName(Entry), effect: effects.filter(Boolean).join('\n\n'), danger: Boolean(Count || Unchecked) };
    if (!await confirmChange(change)) return;
    await perform(currentTarget, () => call('TakeOverProject', Entry.ID));
    // The other PCs sync again once this one has invited them.
    if (project.id === Entry.ID) onTakeOver();
  });

  // This PC asks a Manager for admission. A project that is already here stays
  // usable meanwhile, and what was deleted in it is settled before it connects.
  function renderRequest(state) {
    const { Entry, WaitingID, ApprovalCode, JoinError, JoinChecking, JoinDeletions, JoinDeletionFolders, ManagerCanReturn } = state;
    el('waiting').hidden = !WaitingID;
    if (!WaitingID) return;
    if (JoinDeletions) setState(el('waiting-state'), 'request', t('reconnectReview'));
    else if (JoinChecking) setState(el('waiting-state'), 'scanning', t('reconnectChecking'));
    else setState(el('waiting-state'), 'waiting', t(JoinError ? 'requestUnanswered' : 'state-waiting'));
    // The Manager types what stands here: two digits after a direct invitation,
    // the start of the device ID after a connection code.
    el('guest-approval').hidden = Boolean(JoinChecking);
    setText(el('guest-approval-code'), ApprovalCode || WaitingID.slice(0, 7));
    setText(el('guest-approval-help'), t(ApprovalCode ? 'giveApprovalCode' : 'giveDeviceId'));
    el('waiting-device').hidden = Boolean(JoinChecking || ApprovalCode);
    setText(el('waiting-id'), WaitingID);
    el('approval-opens').hidden = Boolean(Entry);
    el('reconnect-choice').hidden = !JoinDeletions;
    setText(el('cancel-join-effect'), JoinDeletions && t('cancelJoinEffect'));
    if (!JoinDeletions) return;
    const deleted = Entry.Project.Folders?.filter(({ ID }) => JoinDeletionFolders?.[ID]) ?? [];
    setText(el('reconnect-deletions'), t('reconnectDeletions', { count: count(JoinDeletions) }));
    setText(el('reconnect-folders'), deleted.map(({ ID, Name }) => t('folderItems', { folder: Name, count: count(JoinDeletionFolders[ID]) })).join(' · '));
    el('reconnect-manager-first').hidden = !ManagerCanReturn;
    // A paragraph for each, to compare them with the other choice.
    const effects = [
      t('keepDeletedEffect'),
      canManage(Entry) && t('keepDeletedManager'),
      allowsSignIn(state) && t('removalSSH'),
      lendsCommands(project.catalog, Entry.ID) && t('removalCommands'),
    ];
    setText(el('keep-deleted-effect'), effects.filter(Boolean).join('\n\n'));
  }

  // A PC that takes part is connected to the Manager only. The state says it
  // already if nobody is connected.
  function connections({ Entry, Sync }) {
    const connected = Sync.running ? connectedTo(Sync) : 0;
    if (!connected) return '';
    return canManage(Entry) ? t('peerCount', { connected: count(connected), total: count(devicesOf(Sync).length) }) : t('managerConnected');
  }

  function renderSync({ id, state, now, error }) {
    const { running, remaining } = state.Sync;
    const known = error ? 'unknown' : syncState(state.State, now); // The last state may be over.
    // Agents write files all the time. A screen reader says how that goes only
    // after somebody has asked for it here.
    const routine = ['current', 'scanning', 'syncing'].includes(known) && !isRunning(id);
    el('sync-state').setAttribute('aria-live', routine ? 'off' : 'polite');
    setState(el('sync-state'), known, t('state-' + known));
    setText(el('sync-remaining'), remaining && !error ? t('remaining', { count: count(remaining) }) : '');
    setText(el('sync-peers'), error ? '' : connections(state));
    // A start that nobody asked for here, such as after an update, has no
    // running operation that would block the button.
    toggle.disabled = state.State === 'starting' && !running && !isRunning(id);
    toggle.classList.toggle('text-action', running);
    if (endsCommands(project)) toggle.setAttribute('aria-haspopup', 'dialog');
    else toggle.removeAttribute('aria-haspopup');
    toggle.querySelector('use').setAttribute('href', running ? '#icon-stop' : '#icon-start');
    setText(toggle.querySelector('span'), t(running ? 'stopSync' : 'startSync'));
    toggle.title = running && servesOthers(state) ? t('stopManagerHint') : '';
    setText(el('sync-about'), error ? '' : aboutSync(state, now));
  }

  // What the state means for the person here, and what follows from it. This PC
  // knows what the connected devices have and need, but nothing of the others.
  function aboutSync(state, now) {
    const { State, ManagerAway, Entry, Sync } = state;
    if (ManagerAway) return t('about-manager-away');
    if (State === 'stopped' && canManage(Entry)) return t('about-stopped-manager');
    // Only the previous Manager is known to a PC that took over.
    if (State === 'offline' && Entry?.Manages && Sync.peers.length < 2) return t('about-took-over');
    if (State !== 'current') return translates('about-' + State) ? t('about-' + State) : '';
    const devices = devicesOf(Sync);
    const missing = devices.filter((peer) => peer.connected).map((peer) => missingAt(peer, state, now));
    const slow = Sync.folders?.some((folder) => folder.Warning);
    let exchange = 'about-current';
    if (missing.some(Boolean)) exchange = 'about-sending';
    else if (!slow && missing.length && missing.every((items) => items === 0)) exchange = 'about-exchanged';
    return sentences(t(exchange), slow && t('about-slow'), missing.length < devices.length && t('about-absent'));
  }

  function render(next) {
    const { id, state, error, item } = next;
    const entry = state?.Entry;
    if (entry && project?.id === id && project.state?.WaitingID && !project.state.Entry) announce(t('joinApproved'));
    project = next;
    setText(el('project-name'), projectName(entry) || item?.name);
    setText(el('project-space-name'), item?.space);
    el('project-tools').hidden = !entry;
    const [message, label] = problemOf(project);
    setText(problem.querySelector('p'), message);
    problem.hidden = !message;
    setText(wayOn, label && t(label));
    el('project-loading').hidden = Boolean(state || error);
    renderRequest(state ?? {});
    el('project').hidden = !entry;
    if (entry) renderSync(project);
  }

  return {
    render,
    reviewRequest() {
      const waiting = el('waiting');
      if (waiting.hidden) return;
      waiting.scrollIntoView({ block: 'nearest' });
      focusHeading(waiting);
    },
  };
}
