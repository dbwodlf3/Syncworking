import { call, errorText } from './desktop.js';
import { locale, sentences, t, translateError } from './i18n.js';
import { allowsSignIn, canManage, missingAt, projectName } from './project.js';
import { closeAfter, el, openDialog, setText } from './ui.js';

// The project is gone even if another PC can still sign in to this one. That is
// returned as the problem that remains.
export async function disconnectProject(id) {
  try {
    await call('RemoveProject', id);
  } catch (error) {
    if (error?.cause?.code !== 'ssh-key-remains') throw error;
    return errorText(error);
  }
  return '';
}

// Disconnects a project from this PC and, on request, moves its local copy to
// the Recycle Bin. A copy that was kept can be moved there later.
export function createProjectRemoval({ perform, paintControls, notice, leave }) {
  const dialog = el('remove-project-dialog');
  const option = el('recycle-after-disconnect');
  const confirm = el('confirm-project-removal');
  let view = null; // The question in the dialog and what has become of it.

  const recycles = () => Boolean(view.copy?.Path && (!view.entry || option.checked));
  // Another change can hold up a disconnect for minutes, so nobody has to wait for
  // it in the dialog. Files on their way to the Recycle Bin keep it open, because
  // it tells what is in their way.
  const stays = () => view.working && recycles();

  function render() {
    const { entry, copy, leavesMembers, signIn, lends, blocked, moved, working, disconnected } = view;
    const recycle = recycles();
    setText(el('remove-project-title'), t(entry ? 'removeProject' : 'cleanLocalCopy'));
    setText(el('remove-project-description'), entry && t(working && !recycle ? 'removing' : 'confirmRemove', { name: projectName(entry) }));
    setText(el('remove-project-effect'), disconnected ? t('removed') : entry && effect());
    setText(el('remove-project-manager'), entry && leavesMembers && t('removalEffectManager'));
    setText(el('remove-project-ssh'), entry && signIn && t('removalSSH'));
    setText(el('remove-project-commands'), entry && lends && t('removalCommands'));
    el('recycle-choice').hidden = !entry || !copy?.Path;
    option.disabled = working;
    setText(el('recycle-project-path'), recycle ? copy.Path : '');
    setText(el('recycle-project-scope'), t(recycle ? 'recycleScope' : 'removalKeepsFiles'));
    setText(el('recycle-project-result'), blocked && [
      t('recyclePartial', { count: moved, path: blocked.BlockedPath }),
      blocked.Apps?.length ? t('recycleApps', { apps: blocked.Apps.join(', ') }) : translateError(blocked.Detail),
    ].join('\n'));
    const action = blocked ? 'recycleRetry' : !entry ? 'recycleCopy' : recycle ? 'disconnectRecycle' : 'disconnect';
    setText(confirm, t(working ? 'recycleProgress' : action));
    setText(el('cancel-remove-project'), stays() ? '' : t(working || disconnected || blocked ? 'close' : 'cancel'));
    dialog.querySelector('.icon-action').hidden = stays();
    // Chromium lets a repeated Escape close a dialog that only refuses the first one.
    dialog.closedBy = stays() ? 'none' : 'closerequest';
  }

  function effect() {
    const { entry, members, leavesMembers, onlyHere } = view;
    const back = !canManage(entry) || members ? t('removalReturn') : leavesMembers && t('removalMayReturn');
    return sentences(t('removalEffect'), back, onlyHere);
  }

  // What no connected device has can be on this PC alone. A guest is connected to
  // the Manager only.
  function changesOnlyHere(state, now) {
    const { running, peers, folders } = state.Sync ?? {};
    const connected = (running && peers || []).filter((peer) => peer.connected);
    if (!connected.length) return t('removalUnknown');
    // One device that has everything is enough. What is not known sorts last.
    const [unsent] = connected.map((peer) => missingAt(peer, state, now)).sort((one, other) => one - other);
    // The engine counts only what it has found. It still reads a folder, no longer
    // looks into one that has stopped, cannot read a file or looks only every hour.
    const complete = (folders ?? []).every((folder) => !folder.Error && !folder.Warning && ['idle', 'syncing'].includes(folder.State));
    if (!unsent) return unsent === 0 && complete ? '' : t('removalUncounted');
    return sentences(t('removalUnsent', { count: unsent.toLocaleString(locale()) }), !complete && t('removalMore'));
  }

  function open(copy, state = {}, now = {}, lends = false) {
    const { Entry: entry, Sync } = state;
    // Only a running project knows its members, and only once its engine has answered.
    const silent = state.State === 'unknown';
    const members = Boolean(Sync?.peers?.length);
    const leavesMembers = canManage(entry) && (members || !Sync.running || silent);
    view = {
      entry, copy, members, leavesMembers, lends,
      signIn: silent || allowsSignIn(state),
      onlyHere: entry && (leavesMembers || !canManage(entry)) && changesOnlyHere(state, now),
      moved: 0, working: false,
    };
    option.checked = false;
    confirm.dataset.changes = entry?.ID ?? 'cleanup';
    render();
    openDialog(dialog);
    paintControls(); // Another project may be on its way out.
  }

  // The dialog may ask about another project when it is done.
  async function disconnect({ entry }) {
    const close = closeAfter(dialog);
    const prefix = projectName(entry);
    const remaining = await disconnectProject(entry.ID);
    leave(entry.ID);
    close();
    if (remaining) notice('', { message: remaining, error: true, prefix });
    else notice('removed', { prefix });
  }

  async function recycle() {
    const tellRemaining = () => notice('', { message: view.remaining, error: true });
    if (view.entry) {
      const { ID } = view.entry;
      Object.assign(view, { remaining: await disconnectProject(ID), entry: null, disconnected: true });
      leave(ID);
      if (view.remaining) tellRemaining();
      render();
    }
    const result = await call('RecycleLocalCopy', view.copy);
    view.moved += result.Moved;
    if (result.BlockedPath) {
      view.blocked = result;
      return;
    }
    dialog.close();
    if (view.remaining) tellRemaining();
    else notice('recycleDone', { values: { count: view.moved } });
  }

  option.addEventListener('change', render);
  el('cancel-remove-project').addEventListener('click', () => dialog.close());
  dialog.addEventListener('cancel', (event) => { if (stays()) event.preventDefault(); });
  // Closing takes nothing back. The page of the project has no use any more.
  dialog.addEventListener('close', () => {
    const { entry, working } = view;
    if (!entry || !working) return;
    leave(entry.ID);
    notice('stillRemoving', { prefix: projectName(entry) });
  });
  el('remove-project-form').addEventListener('submit', (event) => {
    event.preventDefault();
    const current = view;
    perform(confirm, async () => {
      current.working = true;
      render();
      try {
        await (recycles() ? recycle() : disconnect(current));
      } finally {
        current.working = false;
        render();
      }
    });
  });
  el('clean-local-copy').addEventListener('click', ({ currentTarget }) => perform(currentTarget, async () => {
    const target = await call('ChooseLocalCopy');
    if (target?.Path) open(target);
  }));

  return { open };
}
