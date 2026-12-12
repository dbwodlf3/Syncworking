import { renderAgentConnections } from './agent-connections.js';
import { call } from './desktop.js';
import { locale, t } from './i18n.js';
import { maxProjectFolders } from './project.js';
import { bindIconAction, confirmSharingChange, el } from './ui.js';

export function createProjectFolders({ perform, notice, update, openGit }) {
  const projectSettings = el('project-settings-dialog');
  let managedFoldersKey = '';
  let activeFoldersKey = '';

  function openFolderButton(title, path, planned = false) {
    const open = el('open-folder-action').content.firstElementChild.cloneNode(true);
    open.title = t(planned ? 'openStorageLocation' : 'openInFileManager');
    open.setAttribute('aria-label', `${open.title} · ${title}`);
    open.dataset.path = path;
    open.addEventListener('click', () => perform(async () => {
      const target = open.dataset.path;
      const opened = await call('OpenFolder', target, planned);
      if (planned && opened !== target) notice('openedParentFolder', { values: { path: opened } });
    }));
    return open;
  }

  function render(state, projects) {
    renderManaged(state, projects);
    const entry = state?.Entry;
    const folders = entry?.Project.Folders || [];
    const key = JSON.stringify([locale(), entry?.ID, folders, entry?.GitFolders, entry?.PendingFolderAdds, state?.Sync.folders]);
    if (key === activeFoldersKey) return;
    activeFoldersKey = key;
    const list = el('active-folders');
    const focus = list.contains(document.activeElement) ? document.activeElement.id : '';
    const states = { idle: t('idle'), scanning: t('scanning'), syncing: t('syncing'), error: t('folderError') };
    el('empty-folders').hidden = folders.length > 0;
    list.replaceChildren(...folders.map((folder, i) => {
      const disk = state?.Sync.folders?.[i];
      const git = entry.GitFolders?.[folder.ID];
      const details = disk ? [states[disk.State] || disk.State] : [];
      if (entry.PendingFolderAdds?.includes(folder.ID)) details.push(t('shareOnStart'));
      if (disk?.Remaining > 0) details.push(t('remaining', { count: disk.Remaining }));
      if (git) details.push(`Git ${git.Remote}/${git.RemoteBranch}`);
      const item = el('active-folder-row').content.firstElementChild.cloneNode(true);
      item.dataset.status = disk?.State || '';
      const name = item.querySelector('strong');
      name.textContent = folder.Name;
      if (folder.Path) {
        const open = openFolderButton(folder.Name, folder.Path);
        open.id = 'open-folder-' + folder.ID;
        name.after(open);
        const path = item.querySelector('.folder-path');
        path.textContent = folder.Path;
        path.hidden = false;
      }
      const status = item.querySelector('.record-status');
      status.textContent = details.filter(Boolean).join(' · ');
      status.hidden = !status.textContent;
      return item;
    }));
    if (focus) el(focus)?.focus({ preventScroll: true });
  }

  function renderManaged(state, projects) {
    if (!projectSettings.open) return;
    const projectID = state?.Entry?.ID || '';
    const folders = state?.Entry?.Project.Folders || [];
    const running = Boolean(state?.Sync.running);
    el('folders-sync-status').hidden = running;
    el('folder-add-sync-hint').hidden = running;
    const connections = projects?.AgentConnections?.[projectID] || {};
    const pendingAdds = state?.Entry?.PendingFolderAdds || [];
    const key = JSON.stringify([locale(), projectID, folders, pendingAdds]);
    const list = el('managed-folders');
    const paintClients = (item, folder) => renderAgentConnections(
      item.querySelector('.agent-connections'), connections[folder.ID], projects?.AgentSetupUnavailable);
    if (key === managedFoldersKey) {
      folders.forEach((folder, index) => paintClients(list.children[index], folder));
      return;
    }
    managedFoldersKey = key;
    list.replaceChildren(...folders.map((folder) => {
      const item = el('managed-folder-row').content.firstElementChild.cloneNode(true);
      item.querySelector('strong').textContent = folder.Name;
      const path = item.querySelector('small');
      path.textContent = path.title = folder.Path;
      paintClients(item, folder);
      bindIconAction(item.querySelector('[data-folder-action="git"]'), t('gitRepository'), folder.Name,
        () => openGit(folder));
      const instructions = item.querySelector('[data-folder-action="instructions"]');
      bindIconAction(instructions, t('addAgentInstructions'), folder.Name, () => perform(async () => {
        const added = await call('AddAgentInstructions', projectID, folder.ID);
        notice(added ? 'agentInstructionsAdded' : 'agentInstructionsPresent', { values: { name: folder.Name } });
      }));
      const control = item.querySelector('[data-folder-action="unshare"]');
      control.dataset.folderId = folder.ID;
      control.setAttribute('aria-label', t('unshareNamedFolder', { name: folder.Name }));
      control.title = t('unshareFolder');
      if (!pendingAdds.includes(folder.ID)) control.setAttribute('aria-haspopup', 'dialog');
      control.addEventListener('click', async () => {
        if (!pendingAdds.includes(folder.ID) &&
            !await confirmSharingChange(t('unshareFolder'), folder.Name, folder.Path, t('unshareEffect'))) return;
        if (!control.isConnected || control.disabled) return;
        await perform(async () => update(await call('ChangeFolder', projectID, '', folder.ID)));
        if (projectSettings.open && document.activeElement === document.body) {
          (control.isConnected ? control : el('close-project-settings')).focus();
        }
      });
      return item;
    }));
  }

  function updateControls(state, busy) {
    const running = Boolean(state?.Sync.running);
    el('add-folder').disabled = busy || !state?.Entry || state.Entry.Project.Folders?.length >= maxProjectFolders;
    for (const button of el('managed-folders').querySelectorAll('[data-folder-action="unshare"]')) {
      const pending = state?.Entry?.PendingFolderAdds?.includes(button.dataset.folderId);
      button.disabled = busy || (!running && !pending);
    }
  }

  return { openFolderButton, render, renderManaged, updateControls };
}
