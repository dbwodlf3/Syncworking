import { call, errorText } from './desktop.js';
import { t } from './i18n.js';
import { el, fill, openDialog, setOptions, setText } from './ui.js';

export function createGitFolderDialog({ attempt, perform, notice }) {
  const dialog = el('git-folder-dialog');
  const choose = el('choose-git-checkout');
  const save = el('save-git-folder');
  const remote = el('git-remote');
  const branch = el('git-remote-branch');
  const cancel = el('cancel-git-transfer');
  const transfers = new Set(); // Folders. A transfer goes on when the dialog is closed.
  let entry = null;
  let folder = null;
  let checkout = null; // The repository in the chosen folder.
  let latest = 0;

  const binding = () => entry.GitFolders?.[folder.ID];
  const routeOf = ({ LocalBranch, Remote, RemoteBranch }) => ({ local: LocalBranch, remote: `${Remote}/${RemoteBranch}` });

  // Whether a pull changes shared files: the checkout can hold the folder, be
  // the folder or lie in it.
  function isShared() {
    const [one, other] = [checkout?.Path ?? '', folder.Path].map((path) => path.replaceAll('\\', '/').replace(/\/*$/, '/').toLowerCase());
    return Boolean(checkout) && (one.startsWith(other) || other.startsWith(one));
  }

  function paint() {
    const saved = binding();
    const same = checkout && saved?.Path === checkout.Path && saved.LocalBranch === checkout.Branch &&
      saved.Remote === remote.value && saved.RemoteBranch === branch.value.trim();
    el('git-target').hidden = !checkout;
    setText(el('git-local-branch'), checkout && t('gitLocalBranch', { branch: checkout.Branch }));
    // Pull and push follow the saved connection, so they wait until it is on screen.
    cancel.hidden = !transfers.has(folder.ID);
    el('git-transfer').hidden = !same && cancel.hidden;
    setText(el('git-difference'), saved && checkout && !same ? t('gitDifference', routeOf(saved)) : '');
    setText(el('git-route'), saved && t('gitRoute', routeOf(saved)));
    el('git-reach').hidden = !isShared();
    save.hidden = !checkout || same;
    save.disabled = !remote.value || !branch.value.trim();
    el('remove-git-folder').hidden = !saved;
  }

  // Shows the repository in a folder and returns whether there is one. Looking
  // again changes nothing if its drive is away, and keeps what somebody has
  // typed meanwhile.
  async function inspect(path, again = false) {
    const request = ++latest;
    const found = await call('InspectGitCheckout', path);
    if (request !== latest) return true; // The dialog shows another folder by now.
    if (again && !found.Path) return false;
    const typed = again && !save.hidden;
    checkout = found.Path ? found : null;
    if (checkout) {
      const saved = binding();
      const wanted = typed ? remote.value : saved?.Remote;
      const remotes = found.Remotes ?? [];
      setOptions(remote, remotes.map((name) => [name, name]));
      remote.value = [wanted, 'origin', remotes[0]].find((name) => remotes.includes(name)) ?? '';
      if (!typed) fill(branch, saved?.RemoteBranch ?? found.Branch);
      if (!remotes.length) notice('gitNoRemotes');
    }
    el('git-checkout-path').value = found.Path;
    paint();
    return Boolean(checkout);
  }

  choose.addEventListener('click', () => perform(choose, async () => {
    const path = await call('ChooseFolder', '');
    if (path && !await inspect(path)) notice('gitNoRepository', { error: true });
  }));
  remote.addEventListener('change', paint);
  branch.addEventListener('input', paint);
  el('git-folder-form').addEventListener('submit', (event) => {
    event.preventDefault();
    perform(save, async () => {
      await call('SaveGitFolder', entry.ID, folder.ID, checkout.Path, remote.value, branch.value.trim());
      notice('gitSaved');
    });
  });
  el('remove-git-folder').addEventListener('click', ({ currentTarget }) => perform(currentTarget, async () => {
    await call('RemoveGitFolder', entry.ID, folder.ID);
    notice('gitDisconnected');
  }));

  // The result names the folder once the dialog no longer shows it.
  function transfer(control, method, done) {
    const project = entry.ID;
    const { ID: id, Name: name } = folder;
    const tell = (key, options) => notice(key, { ...options, prefix: dialog.open && folder.ID === id ? '' : name });
    perform(control, async () => {
      transfers.add(id);
      paint();
      try {
        const changed = await call(method, project, id);
        tell(changed ? done : 'gitUpToDate');
      } catch (error) {
        const cancelled = error?.cause?.code === 'git-cancelled';
        tell('', { message: errorText(error), error: !cancelled });
        // Another branch in the checkout may be the cause. It can be saved then.
        const shown = !cancelled && dialog.open && folder.ID === id && binding();
        if (shown && !await inspect(shown.Path, true)) tell('gitCheckoutMissing', { error: true });
      } finally {
        transfers.delete(id);
        paint();
      }
    });
  }
  el('git-pull').addEventListener('click', ({ currentTarget }) => transfer(currentTarget, 'PullGitFolder', 'gitPulled'));
  el('git-push').addEventListener('click', ({ currentTarget }) => transfer(currentTarget, 'PushGitFolder', 'gitPushed'));
  cancel.addEventListener('click', () => attempt(() => call('CancelGitFolder', entry.ID, folder.ID)));

  return {
    open(item) {
      ({ entry, folder } = item);
      checkout = null;
      for (const control of dialog.querySelectorAll('[data-changes]')) control.dataset.changes = 'git/' + folder.ID;
      setText(el('git-folder-name'), folder.Name);
      const saved = binding()?.Path ?? '';
      el('git-checkout-path').value = saved;
      paint();
      openDialog(dialog);
      attempt(async () => {
        // The shared folder itself is only a guess. It is usually no checkout.
        if (await inspect(saved || folder.Path) || !saved) return;
        el('git-checkout-path').value = saved;
        notice('gitCheckoutMissing', { error: true });
      });
    },
    render({ catalog }) {
      const saved = dialog.open && catalog?.Projects?.find(({ ID }) => ID === entry.ID);
      if (!saved) return;
      entry = saved;
      paint();
    },
  };
}
