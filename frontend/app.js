import { call } from './desktop.js';
import { renderFileConflicts, showFileConflicts } from './file-conflicts.js';
import { createGitFolderDialog } from './git-folders.js';
import { locale, setLocale, t, translateError, translatePage } from './i18n.js';
import { createProjectForm } from './create-project.js';
import { createInvitations } from './invitations.js';
import { createNearbyView } from './nearby.js';
import { showProjectActivity } from './project-activity.js';
import { projectName, renderProjectList } from './project-list.js';
import { refreshProjectTasks, showProjectTasks, updateTaskDialog } from './project-tasks.js';
import { createRenameDialog } from './rename.js';
import { bindIconAction, el, row, setMessage } from './ui.js';
import { createWorkspace } from './workspace.js';

const projectSettings = el('project-settings-dialog');
const spaceDialog = el('space-dialog');
const addFolderDialog = el('add-folder-dialog');
const removeDialog = el('remove-project-dialog');
const formNotices = { create: 'create-notice', join: 'join-notice' };
const dialogNotices = [
  [el('rename-dialog'), 'rename-notice'],
  [el('git-folder-dialog'), 'git-folder-notice'],
  [spaceDialog, 'space-notice'],
  [addFolderDialog, 'add-folder-notice'],
  [removeDialog, 'remove-project-notice'],
  [projectSettings, 'project-settings-notice'],
];
let view = 'welcome';
let selected = '';
let state = null;
let busy = false;
let projects = null;
let projectListRequest = 0;
let managedFoldersKey = '';
let managedPeersKey = '';
let noticeState = {};
try { el('binary').value = localStorage.getItem('syncthing-binary') || ''; } catch { /* Use the bundled executable. */ }

function notice(key, { values, message, error = false } = {}) {
  noticeState = { key, values, message, error };
  paintNotice();
}

function paintNotice() {
  const { key, values, message, error } = noticeState;
  const content = key ? t(key, values) : translateError(message);
  const dialog = dialogNotices.find(([dialog]) => dialog.open);
  const pageNotice = workspace.settingsOpen ? 'settings-notice' : formNotices[view] ?? 'notice';
  const target = dialog?.[1] ?? pageNotice;
  for (const id of ['notice', ...Object.values(formNotices), 'settings-notice', ...dialogNotices.map(([, id]) => id)]) {
    const element = el(id);
    element.textContent = id === target ? content || '' : '';
    element.hidden = !element.textContent;
    element.dataset.error = error;
  }
}

function controls() {
  for (const button of document.querySelectorAll('button:not(#toggle-sidebar, .settings-back, .settings-nav button, #clear-settings-query, #copy-project-activity)')) {
    button.disabled = busy;
  }
  workspace.updateControls(busy);
  createForm.updateControls(busy);
  const running = Boolean(state?.Sync.running);
  el('add-folder').disabled ||= !state?.Entry || state.Entry.Project.Folders?.length >= 12;
  for (const button of el('managed-folders').querySelectorAll('[data-folder-action="unshare"]')) {
    button.disabled ||= !running && !state?.Entry?.PendingFolderAdds?.includes(button.dataset.folderId);
  }
  invitations.updateControls(state);
  rename.updateControls(busy);
  gitFolders.updateControls(state?.Entry, busy);
}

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

function binary() {
  const value = el('binary').value.trim();
  try { localStorage.setItem('syncthing-binary', value); } catch { /* Optional preference. */ }
  return value;
}

function show(next, id = '') {
  if (view !== next) createForm.resetValidation();
  view = next;
  selected = id;
  state = null;
  invitations.reset();
  notice();
  paint();
  if (next === 'create') createForm.refreshStorage();
  window.scrollTo(0, 0);
  for (const control of el('projects').querySelectorAll('button')) {
    if (control.dataset.id === id) control.setAttribute('aria-current', 'page');
    else control.removeAttribute('aria-current');
  }
}

async function loadProjects() {
  const request = ++projectListRequest;
  const result = await call('Projects');
  if (request !== projectListRequest) return;
  if (JSON.stringify(result) === JSON.stringify(projects)) return;
  projects = result;
  paintProjects();
  if (view === 'create') createForm.refreshStorage();
  paintProjectSpace();
  renderFileConflicts(projects, selected);
}

async function openListedProject(id, withSettings = false) {
  if (busy) return;
  if (!withSettings || state?.Entry?.ID !== id) {
    await perform(async () => {
      show('project', id);
      await loadSelected();
    });
  }
  if (withSettings && state?.Entry?.ID === id) {
    el('sidebar-settings-' + id)?.focus({ preventScroll: true });
    openProjectSettings();
  }
}

function paintProjects() {
  renderProjectList(projects, selected, {
    openProject: openListedProject,
    editProject: (id) => openListedProject(id, true),
    editSpace: (space) => rename.open('space', space.Name, (name) => call('SaveProjectSpace', space.ID, name)),
    openConflicts: (id) => showFileConflicts(id, projects),
    refreshControls: controls,
  });
}

function paintProjectSpace() {
  const space = projects?.Spaces?.find((space) => space.ID === state?.Entry?.SpaceID);
  el('project-space-name').textContent = space?.Name || '';
}

el('show-project-activity').addEventListener('click', () => showProjectActivity(state?.Entry));
el('show-project-tasks').addEventListener('click', () => showProjectTasks(state?.Entry, Boolean(state?.Sync.running)));
el('project-file-conflicts').addEventListener('click', () => showFileConflicts(selected, projects));

async function loadSelected() {
  const id = selected;
  if (!id) return;
  const result = await call('Status', id);
  if (selected !== id) return;
  const changed = JSON.stringify(result) !== JSON.stringify(state);
  state = result;
  if (changed || invitations.expired(id)) paint();
  if (result.Sync.error) notice(null, { message: result.Sync.error, error: true });
}

function paint() {
  const entry = state?.Entry;
  const running = Boolean(state?.Sync.running);
  const isManager = entry?.Role === 'host';
  const waiting = Boolean(state?.WaitingID);
  const peers = state?.Sync.peers || [];
  el('welcome').hidden = view !== 'welcome';
  el('create-panel').hidden = view !== 'create';
  el('join-panel').hidden = view !== 'join';
  workspace.paintDock();
  el('waiting').hidden = !waiting;
  el('waiting-id').textContent = state?.WaitingID || '';
  el('project').hidden = !entry || waiting;
  el('project-settings-members').hidden = !isManager;
  el('project-name').textContent = projectName(entry);
  el('settings-project-name').textContent = projectName(entry);
  updateTaskDialog(entry, running);
  paintProjectSpace();
  renderFileConflicts(projects, selected);
  el('sync-toggle').toggleAttribute('data-running', running);
  el('sync-toggle-label').textContent = t(running ? 'stopSync' : 'startSync');
  el('empty-members').hidden = peers.length > 0;
  el('empty-members').textContent = t(running ? 'noMembers' : 'startToSeeMembers');

  paintFolders(entry, running);
  el('peers').replaceChildren(...peers.map(peer => projectPeerRow(peer)));
  paintPeerManagement(peers, running);
  invitations.render(selected, state);
  nearby.paintDirectTargets();
  controls();
}

function paintFolders(entry, running) {
  const folders = entry?.Project.Folders || [];
  const states = { idle: t('idle'), scanning: t('scanning'), syncing: t('syncing'), error: t('folderError') };
  el('empty-folders').hidden = folders.length > 0;
  el('active-folders').replaceChildren(...folders.map((folder, i) => {
    const disk = state?.Sync.folders?.[i];
    const git = entry.GitFolders?.[folder.ID];
    const details = disk ? [states[disk.State] || disk.State] : [];
    if (disk?.Remaining > 0) details.push(t('remaining', { count: disk.Remaining }));
    if (git) details.push(`Git ${git.Remote}/${git.RemoteBranch}`);
    const item = el('active-folder-row').content.firstElementChild.cloneNode(true);
    const name = item.querySelector('strong');
    name.textContent = folder.Name;
    if (folder.Path) {
      name.after(openFolderButton(folder.Name, folder.Path));
      const path = item.querySelector('.folder-path');
      path.textContent = folder.Path;
      path.hidden = false;
    }
    const status = item.querySelector('.record-status');
    status.textContent = details.filter(Boolean).join(' · ');
    status.hidden = !status.textContent;
    return item;
  }));
  paintFolderManagement(folders, running);
}

async function update(next) {
  state = next;
  paint();
  await loadProjects();
}

async function perform(action) {
  if (busy) return;
  busy = true;
  controls();
  notice();
  try { await action(); } catch (error) { showError(error); }
  finally { busy = false; controls(); }
}

function submitAction(id, action) {
  el(id).addEventListener('submit', (event) => {
    event.preventDefault();
    perform(action);
  });
}

function showError(error) {
  const message = error?.message || String(error);
  if (message.includes('Syncthing 2.x를 설치') && !workspace.settingsOpen) workspace.openSettings('settings-sync');
  notice(null, { message, error: true });
}

let folderProject = '';
function openAddFolder(id = '') {
  folderProject = id;
  el('add-folder-form').reset();
  const path = el(id ? 'settings-storage-path' : 'create-storage-path').textContent;
  setMessage('folder-storage-path', path);
  el('folder-storage-default').hidden = Boolean(path);
  notice();
  addFolderDialog.showModal();
}

el('choose-folder').addEventListener('click', () => openAddFolder());
el('add-folder').addEventListener('click', () => openAddFolder(selected));
el('cancel-add-folder').addEventListener('click', () => addFolderDialog.close());
addFolderDialog.addEventListener('close', () => notice());
submitAction('add-folder-form', async () => {
  const name = el('new-folder-name').value.trim();
  if (!name) throw new Error('폴더 이름을 1~100자로 입력하세요');
  if (folderProject) {
    const result = await call('AddProjectFolder', folderProject, name);
    setMessage('settings-storage-path', await call('ProjectStorage', folderProject, '', ''));
    addFolderDialog.close();
    await update(result);
  } else {
    createForm.addNamedFolder(name);
    addFolderDialog.close();
  }
});
el('link-existing-folder').addEventListener('click', () => perform(async () => {
  const path = await call('ChooseProjectFolder', locale(), el('folder-storage-path').textContent);
  if (!path) return;
  if (folderProject) {
    const result = await call('ChangeFolder', folderProject, path, '');
    addFolderDialog.close();
    await update(result);
  } else {
    createForm.linkFolder(path);
    addFolderDialog.close();
  }
}));
el('choose-binary').addEventListener('click', () => perform(async () => {
  const path = await call('ChooseBinary', locale());
  if (path) el('binary').value = path;
}));
function openSpaceDialog() {
  const name = el('space-name');
  name.value = '';
  name.setCustomValidity('');
  notice();
  spaceDialog.showModal();
  name.select();
}

el('add-space').addEventListener('click', () => openSpaceDialog());
el('cancel-space').addEventListener('click', () => spaceDialog.close());
spaceDialog.addEventListener('close', () => notice());
submitAction('space-form', async () => {
  const space = await call('SaveProjectSpace', '', el('space-name').value);
  await loadProjects();
  el('create-space').value = space.ID;
  el('join-space').value = space.ID;
  createForm.refreshStorage();
  spaceDialog.close();
});
submitAction('join', async () => {
  const id = await call('JoinInSpace', el('join-space').value, el('code').value, binary());
  el('code').value = '';
  show('project', id);
  await loadSelected();
  await loadProjects();
});
el('sync-toggle').addEventListener('click', () => perform(async () => {
  if (!state?.Sync.running) {
    await update(await call('OpenProject', selected, binary()));
    return;
  }
  await call('StopProject', selected);
  invitations.clearCode(selected);
  await loadSelected();
  await loadProjects();
}));
async function refreshSettingsStorage() {
  const id = selected;
  const path = await call('ProjectStorage', id, '', '');
  if (selected === id && projectSettings.open) setMessage('settings-storage-path', path);
}
function openProjectSettings() {
  const project = state.Entry.Project;
  el('project-settings-space').value = state.Entry.SpaceID;
  setMessage('settings-storage-path', '');
  projectSettings.showModal();
  projectSettings.querySelector('.project-dialog-body').scrollTop = 0;
  refreshSettingsStorage().catch(showError);
  paintFolderManagement(project.Folders || [], Boolean(state.Sync.running));
  paintPeerManagement(state.Sync.peers || [], Boolean(state.Sync.running));
  controls();
  paintNotice();
}
el('show-project-settings').addEventListener('click', openProjectSettings);
projectSettings.addEventListener('close', paintNotice);
el('edit-project-name').addEventListener('click', () => {
  const entry = state.Entry;
  rename.open('project', projectName(entry), (name) => call('RenameProject', entry.ID, name));
});
el('project-settings-form').addEventListener('submit', (event) => {
  event.preventDefault();
  const id = selected;
  const spaceID = el('project-settings-space').value;
  if (spaceID === state.Entry.SpaceID) {
    projectSettings.close();
    return;
  }
  perform(async () => {
    await call('MoveProjectToSpace', id, spaceID);
    projectSettings.close();
    await loadSelected();
    await loadProjects();
  });
});

let projectToRemove = '';
el('remove-project').addEventListener('click', () => {
  projectToRemove = state.Entry.ID;
  el('remove-project-description').textContent = t('confirmRemove', { name: projectName(state.Entry) });
  projectSettings.close();
  notice();
  removeDialog.showModal();
});
el('cancel-remove-project').addEventListener('click', () => removeDialog.close());
removeDialog.addEventListener('cancel', (event) => {
  if (busy) event.preventDefault();
});
el('remove-project-form').addEventListener('submit', (event) => {
  event.preventDefault();
  const id = projectToRemove;
  perform(async () => {
    await call('RemoveProject', id);
    projectListRequest++;
    if (projects) {
      projects = {
        ...projects,
        Projects: (projects.Projects || []).filter((entry) => entry.ID !== id),
        Open: (projects.Open || []).filter((projectID) => projectID !== id),
        Waiting: (projects.Waiting || []).filter((projectID) => projectID !== id),
      };
    }
    invitations.clearCode(id);
    removeDialog.close();
    show('welcome');
    paintProjects();
    notice('removed');
    await loadProjects();
  });
});
el('cancel').addEventListener('click', () => perform(async () => {
  await call('StopProject', selected);
  show('join');
  await loadProjects();
}));
function paintFolderManagement(folders, running) {
  if (!projectSettings.open) return;
  el('folders-sync-status').hidden = running;
  el('folder-add-sync-hint').hidden = running;
  const key = JSON.stringify([locale(), selected, folders]);
  if (key === managedFoldersKey) return;
  managedFoldersKey = key;
  const projectID = selected;
  el('managed-folders').replaceChildren(...folders.map((folder) => {
    const item = el('managed-folder-row').content.firstElementChild.cloneNode(true);
    item.querySelector('strong').textContent = folder.Name;
    const path = item.querySelector('small');
    path.textContent = path.title = folder.Path;
    bindIconAction(item.querySelector('[data-folder-action="git"]'), t('gitRepository'), folder.Name,
      () => gitFolders.open(folder, state.Entry));
    const instructions = item.querySelector('[data-folder-action="instructions"]');
    bindIconAction(instructions, t('addAgentInstructions'), folder.Name, () => perform(async () => {
      const added = await call('AddAgentInstructions', projectID, folder.ID);
      notice(added ? 'agentInstructionsAdded' : 'agentInstructionsPresent', { values: { name: folder.Name } });
    }));
    const control = item.querySelector('[data-folder-action="unshare"]');
    control.dataset.folderId = folder.ID;
    control.setAttribute('aria-label', t('unshareNamedFolder', { name: folder.Name }));
    control.title = t('unshareFolder');
    control.addEventListener('click', async () => {
      await perform(async () => update(await call('ChangeFolder', selected, '', folder.ID)));
      if (projectSettings.open && document.activeElement === document.body) {
        (control.isConnected ? control : el('close-project-settings')).focus();
      }
    });
    return item;
  }));
}

function peerName(peer) {
  return peer.displayName || peer.name || peer.id.slice(0, 7);
}

function projectPeerRow(peer, action) {
  const item = row(peerName(peer), '', action, t(peer.connected ? 'connected' : 'awaitingConnection'));
  item.dataset.connected = String(peer.connected);
  const name = item.querySelector('strong');
  name.title = peer.id;
  if (peer.name && peer.displayName && peer.name !== peer.displayName) {
    const computer = document.createElement('span');
    computer.className = 'peer-computer-name';
    computer.textContent = peer.name;
    item.querySelector('.record-status').after(computer);
  }
  return item;
}

function paintPeerManagement(peers, running) {
  if (!projectSettings.open || state?.Entry?.Role !== 'host') return;
  el('empty-managed-peers').hidden = peers.length > 0 || Boolean(running && (state.Pending || state.Sent));
  el('empty-managed-peers').textContent = t(running ? 'noMembers' : 'startToSeeMembers');
  const count = el('managed-peer-count');
  count.hidden = !running || !peers.length;
  count.textContent = `(${new Intl.NumberFormat(locale()).format(peers.length)})`;
  const key = JSON.stringify([locale(), selected, peers]);
  if (key === managedPeersKey) return;
  managedPeersKey = key;
  el('managed-peers').replaceChildren(...peers.map((peer) => {
    const revoke = el('revoke-peer-action').content.firstElementChild.cloneNode(true);
    bindIconAction(revoke, t('revokeAccess'), peerName(peer), async () => {
      await perform(async () => update(await call('RevokeGuest', selected, peer.id)));
      if (projectSettings.open && document.activeElement === document.body) {
        (revoke.isConnected ? revoke : el('close-project-settings')).focus();
      }
    });
    return projectPeerRow(peer, revoke);
  }));
}

function respondToInvite(id, accept) {
  if (!id) return;
  perform(async () => {
    const projectID = await call('RespondDirectInvitation', id, accept, accept ? binary() : '');
    await nearby.load();
    if (accept) {
      workspace.closeSettings(false);
      show('project', projectID);
      await loadSelected();
      await loadProjects();
      if (state?.WaitingID) el('waiting').querySelector('h1').focus();
    }
  });
}

async function poll() {
  void refreshProjectTasks();
  try {
    if (!busy) {
      if (selected) await loadSelected();
      if (!busy) await loadProjects();
    }
  } catch (error) { if (!busy) showError(error); }
  finally { setTimeout(poll, 1800); }
}

const rename = createRenameDialog({
  perform, clearNotice: () => notice(),
  async refresh() {
    await loadSelected();
    await loadProjects();
    if (projectSettings.open) await refreshSettingsStorage();
  },
});
const createForm = createProjectForm({
  openFolderButton, perform, notice, showError, binary,
  async onCreated(created) {
    show('project', created.Entry.ID);
    await update(created);
  },
});
const workspace = createWorkspace({
  getView: () => view,
  navigate: show,
  onSettingsChange: paintNotice,
  refreshControls: controls,
  showError,
});
const gitFolders = createGitFolderDialog({ perform, notice, reloadProject: loadSelected, refreshControls: controls });
const invitations = createInvitations({
  getProject: () => ({ id: selected, state }), perform, submitAction, notice, update,
  reloadProject: loadSelected, refreshControls: controls,
});
const nearby = createNearbyView({ getProjectState: () => state, sendInvitation: invitations.sendInvitation, respondToInvite, refreshControls: controls });

const languageSelect = el('ui-language');
function paintLanguage() {
  translatePage();
  rename.render();
  workspace.render();
  paint();
  createForm.render();
  paintProjects();
  nearby.renderLanguage();
  paintNotice();
  call('SetTrayLanguage', locale()).catch(showError);
}

for (const field of document.querySelectorAll('input[required], select[required]')) {
  field.addEventListener('invalid', () => {
    if (field.validity.valueMissing) field.setCustomValidity(t('requiredField'));
  });
  field.addEventListener('input', () => field.setCustomValidity(''));
}

languageSelect.value = locale();
languageSelect.addEventListener('change', () => {
  setLocale(languageSelect.value);
  for (const field of document.querySelectorAll(':invalid')) {
    if (field.validity?.customError) field.setCustomValidity('');
  }
  paintLanguage();
});
paintLanguage();
perform(async () => {
  const restored = await call('RestoreStartupProjects');
  if (restored.Entry) {
    show('project', restored.Entry.ID);
    await update(restored);
  }
}).then(poll);
nearby.poll();
