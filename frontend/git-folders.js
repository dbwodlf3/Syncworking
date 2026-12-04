import { call } from './desktop.js';
import { locale, t } from './i18n.js';
import { el } from './ui.js';

export function createGitFolderDialog({ perform, notice, reloadProject, refreshControls }) {
  const gitDialog = el('git-folder-dialog');
  let gitFolder = null;
  let gitCheckout = null;
  let projectID = '';

  function updateControls(entry, busy) {
    const binding = entry?.GitFolders?.[gitFolder?.ID];
    const remote = el('git-remote');
    const branch = el('git-remote-branch');
    const ready = Boolean(gitCheckout && remote.value && branch.value.trim());
    el('save-git-folder').disabled ||= !ready;
    el('remove-git-folder').hidden = !binding;
    el('git-transfer').hidden = !binding;
    const configured = ready && binding?.Path === gitCheckout.Path && binding.Remote === remote.value &&
      binding.RemoteBranch === branch.value.trim() && binding.LocalBranch === gitCheckout.Branch;
    el('git-pull').disabled ||= !configured;
    el('git-push').disabled ||= !configured;
    remote.disabled = busy || !gitCheckout?.Remotes?.length;
    branch.disabled = busy || !gitCheckout;
  }

  async function inspectGitFolder(path, binding) {
    gitCheckout = null;
    el('git-checkout-path').value = path;
    el('git-remote').replaceChildren();
    el('git-remote-branch').value = '';
    el('git-local-branch').textContent = '';
    gitCheckout = await call('InspectGitCheckout', path);
    el('git-checkout-path').value = gitCheckout.Path;
    el('git-local-branch').textContent = t('gitLocalBranch', { branch: gitCheckout.Branch });
    const remotes = gitCheckout.Remotes || [];
    el('git-remote').replaceChildren(...remotes.map((remote) => new Option(remote, remote)));
    if (remotes.includes(binding?.Remote)) el('git-remote').value = binding.Remote;
    else if (remotes.includes('origin')) el('git-remote').value = 'origin';
    el('git-remote-branch').value = binding?.RemoteBranch || gitCheckout.Branch;
    if (!remotes.length) notice('gitNoRemotes');
  }

  function open(folder, entry) {
    projectID = entry.ID;
    gitFolder = folder;
    gitCheckout = null;
    const binding = entry.GitFolders?.[folder.ID];
    el('git-folder-name').textContent = folder.Name;
    gitDialog.showModal();
    perform(() => inspectGitFolder(binding?.Path || folder.Path, binding));
  }

  el('choose-git-checkout').addEventListener('click', () => perform(async () => {
    const path = await call('ChooseFolder', locale());
    if (path) await inspectGitFolder(path);
  }));
  el('git-remote').addEventListener('change', refreshControls);
  el('git-remote-branch').addEventListener('input', refreshControls);
  el('git-folder-form').addEventListener('submit', (event) => {
    event.preventDefault();
    perform(async () => {
      await call('SaveGitFolder', projectID, gitFolder.ID, gitCheckout.Path,
        el('git-remote').value, el('git-remote-branch').value);
      await reloadProject();
      notice('gitSaved');
    });
  });
  el('remove-git-folder').addEventListener('click', () => perform(async () => {
    await call('RemoveGitFolder', projectID, gitFolder.ID);
    await reloadProject();
    notice('gitDisconnected');
  }));
  for (const [id, method, done] of [['git-pull', 'PullGitFolder', 'gitPulled'], ['git-push', 'PushGitFolder', 'gitPushed']]) {
    el(id).addEventListener('click', () => perform(async () => {
      notice('gitWorking');
      await call(method, projectID, gitFolder.ID);
      notice(done);
    }));
  }
  gitDialog.addEventListener('close', () => notice());

  return { open, updateControls };
}
