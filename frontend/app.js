import { call } from './desktop.js';
import { createAddFolderDialog } from './add-folder.js';
import { renderFileConflicts, showFileConflicts } from './file-conflicts.js';
import { createGitFolderDialog } from './git-folders.js';
import { locale, setLocale, t, translateError, translatePage } from './i18n.js';
import { createProjectForm } from './create-project.js';
import { createInvitations } from './invitations.js';
import { createNearbyView } from './nearby.js';
import { createNotices } from './notices.js';
import { createProjectFolders } from './project-folders.js';
import { showProjectActivity } from './project-activity.js';
import { renderProjectList } from './project-list.js';
import { createProjectHome, renderSyncSummary } from './project-home.js';
import { createProjectMembers } from './project-members.js';
import { projectItems, projectName } from './project.js';
import { createProjectRemoval } from './project-removal.js';
import { createRemoteScreen } from './remote-screen.js';
import { createPeerShell } from './peer-shell.js';
import { refreshProjectTasks, showProjectTasks, updateTaskDialog } from './project-tasks.js';
import { createRenameDialog } from './rename.js';
import { el, setMessage } from './ui.js';
import { createWorkspace } from './workspace.js';

const projectSettings = el('project-settings-dialog');
const spaceDialog = el('space-dialog');
let view = 'welcome';
let selected = '';
let state = null;
let busy = false;
let projects = null;
let projectListRequest = 0;
let projectStatusRequest = 0;
let catalogError = '';
let statusError = '';
const paintHome = createProjectHome({
  openProject: openListedProject,
  openConflicts: id => showFileConflicts(id, projects),
});
const { show: notice, render: paintNotice } = createNotices(() => workspace.settingsOpen ? 'settings' : view);
try { el('binary').value = localStorage.getItem('syncthing-binary') || ''; } catch { /* Use the bundled executable. */ }

function controls() {
  for (const button of document.querySelectorAll('button:not(#toggle-sidebar, .settings-back, .settings-nav button, #clear-settings-query, #copy-project-activity)')) {
    button.disabled = busy;
  }
  workspace.updateControls(busy);
  remoteScreen.updateControls(busy);
  peerShell.updateControls(busy);
  createForm.updateControls(busy);
  folderView.updateControls(state, busy);
  invitations.updateControls(state);
  rename.updateControls(busy);
  gitFolders.updateControls(state?.Entry, busy);
}

function binary() {
  const value = el('binary').value.trim();
  try { localStorage.setItem('syncthing-binary', value); } catch { /* Optional preference. */ }
  return value;
}

function show(next, id = '') {
  projectStatusRequest++;
  if (view !== next) createForm.resetValidation();
  view = next;
  selected = id;
  state = null;
  statusError = '';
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
  let result;
  try {
    result = await call('Projects');
  } catch (error) {
    if (request !== projectListRequest) return;
    catalogError = error?.message || String(error);
    paintReadStatus();
    return;
  }
  if (request !== projectListRequest) return;
  if (catalogError) {
    catalogError = '';
    paintReadStatus();
  }
  if (JSON.stringify(result) === JSON.stringify(projects)) return;
  projects = result;
  workspace.paintSettings();
  paintProjects();
  members.render(state, projects.CanOpenPeerDesktop, projects.CanOpenPeerShell);
  if (projectSettings.open && state?.Entry?.ID === selected) {
    folderView.renderManaged(state, projects);
  }
  if (view === 'create') createForm.refreshStorage();
  paintProjectSpace();
  renderFileConflicts(projects, selected);
}

async function openListedProject(id, panel = '') {
  if (busy) return;
  if (!panel || state?.Entry?.ID !== id) {
    await perform(async () => {
      show('project', id);
      await loadSelected();
    });
  }
  if (panel && state?.Entry?.ID === id) {
    el('sidebar-settings-' + id)?.focus({ preventScroll: true });
    if (panel === 'approval' && state.Pending) reviewJoin();
    else openProjectSettings();
  }
}

function paintProjects() {
  el('clean-local-copy').hidden = !projects?.LocalCleanup;
  if (!projects) return;
  const items = projectItems(projects, t('requestToJoin'));
  paintHome(items);
  renderProjectList(projects, items, selected, {
    openProject: openListedProject,
    editProject: (id) => openListedProject(id, 'settings'),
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
  const request = ++projectStatusRequest;
  let result;
  try {
    result = await call('Status', id);
  } catch (error) {
    if (request !== projectStatusRequest) return;
    statusError = error?.message || String(error);
    paintReadStatus();
    return;
  }
  if (request !== projectStatusRequest) return;
  const changed = statusError || JSON.stringify(result) !== JSON.stringify(state);
  statusError = '';
  state = result;
  if (changed || invitations.expired(id)) paint();
}

function paintReadStatus() {
  function warning(id, message) {
    const box = el(id);
    const text = box.querySelector('span');
    if (text.textContent !== message) text.textContent = message;
    box.hidden = !message;
  }
  warning('catalog-error', catalogError ? t('catalogError', { error: translateError(catalogError) }) : '');
  let message = '';
  if (selected) {
    if (statusError) message = t('statusError', { error: translateError(statusError) });
    else if (state?.Sync.error) message = translateError(state.Sync.error);
    else if (state && !state.Entry && !state.WaitingID) message = t('missingProject');
  }
  warning('project-error', message);
  const retry = el('project-error').querySelector('button');
  retry.hidden = !statusError && Boolean(state?.Entry || state?.WaitingID);
  retry.textContent = t(statusError ? 'retryRead' : 'backToProjects');
  el('project-loading').hidden = !selected || Boolean(state || statusError);
}

el('catalog-error').querySelector('button').addEventListener('click', () => perform(loadProjects));
el('project-error').querySelector('button').addEventListener('click', () => {
  if (statusError) perform(loadSelected);
  else show('welcome');
});

function paint() {
  paintReadStatus();
  const entry = state?.Entry;
  const running = Boolean(state?.Sync.running);
  const waiting = Boolean(state?.WaitingID);
  el('welcome').hidden = view !== 'welcome';
  el('create-panel').hidden = view !== 'create';
  el('join-panel').hidden = view !== 'join';
  workspace.paintDock();
  el('waiting').hidden = !waiting;
  el('waiting-id').textContent = state?.WaitingID || '';
  el('project').hidden = !entry || waiting;
  el('project-name').textContent = projectName(entry);
  el('settings-project-name').textContent = projectName(entry);
  updateTaskDialog(entry, running);
  paintProjectSpace();
  renderFileConflicts(projects, selected);
  el('sync-toggle').toggleAttribute('data-running', running);
  el('sync-toggle-label').textContent = t(running ? 'stopSync' : 'startSync');
  renderSyncSummary(state);

  folderView.render(state, projects);
  members.render(state, projects?.CanOpenPeerDesktop, projects?.CanOpenPeerShell);
  invitations.render(selected, state);
  nearby.paintDirectTargets();
  controls();
}

async function update(next) {
  projectStatusRequest++;
  statusError = '';
  state = next;
  paint();
  await loadProjects();
}

async function perform(action) {
  if (busy) return;
  projectStatusRequest++;
  projectListRequest++;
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
  el('project-settings-space').value = state.Entry.SpaceID;
  setMessage('settings-storage-path', '');
  projectSettings.showModal();
  projectSettings.querySelector('.project-dialog-body').scrollTop = 0;
  refreshSettingsStorage().catch(showError);
  folderView.renderManaged(state, projects);
  members.renderSettings(state);
  controls();
  paintNotice();
}
el('show-project-settings').addEventListener('click', openProjectSettings);
function reviewJoin() {
  openProjectSettings();
  el('pending').scrollIntoView({ block: 'nearest' });
  if (state.Pending?.RequiresCode) el('host-approval-code').focus();
}
el('review-join').addEventListener('click', reviewJoin);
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

const removal = createProjectRemoval({
  perform, notice,
  disconnected(id) {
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
    show('welcome');
    paintProjects();
  },
});
el('remove-project').addEventListener('click', () => perform(() => removal.openProject(state.Entry)));
el('cancel').addEventListener('click', () => perform(async () => {
  await call('StopProject', selected);
  show('join');
  await loadProjects();
}));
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
    if (!busy) await Promise.all([loadSelected(), loadProjects()]);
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
const folderView = createProjectFolders({
  perform, notice, update, openGit: (folder) => gitFolders.open(folder, state.Entry),
});
const createForm = createProjectForm({
  openFolderButton: folderView.openFolderButton, perform, notice, showError, binary,
  async onCreated(created) {
    show('project', created.Entry.ID);
    await update(created);
  },
});
const addFolder = createAddFolderDialog({ perform, submitAction, notice, createForm, update });
el('choose-folder').addEventListener('click', () => addFolder.open());
el('add-folder').addEventListener('click', () => addFolder.open(selected));

const workspace = createWorkspace({
  getView: () => view,
  canOpenPeerDesktop: () => Boolean(projects?.CanOpenPeerDesktop),
  canOpenPeerShell: () => Boolean(projects?.CanOpenPeerShell),
  navigate: show,
  onSettingsChange: paintNotice,
  refreshControls: controls,
  showError,
});
const gitFolders = createGitFolderDialog({ perform, notice, reloadProject: loadSelected, refreshControls: controls });
const remoteScreen = createRemoteScreen({ perform, notice, showError, refreshControls: controls });
const peerShell = createPeerShell({ perform, notice, refreshControls: controls, showError });
const members = createProjectMembers({
  revokeAccess: (projectID, deviceID) => perform(async () => update(await call('RevokeGuest', projectID, deviceID))),
  openDesktop: remoteScreen.open,
  openShell: peerShell.open,
  revokeShell: (projectID, deviceID, name) => perform(async () => {
    if (window.confirm(t('sshConfirmRevoke', { name }))) {
      await call('RevokePeerSSH', projectID, deviceID);
      await loadSelected();
    }
  }),
});
const invitations = createInvitations({
  getProject: () => ({ id: selected, state }), perform, submitAction, notice, update,
  reloadProject: loadSelected, refreshControls: controls,
});
const nearby = createNearbyView({ getProjectState: () => state, sendInvitation: invitations.sendInvitation, respondToInvite, refreshControls: controls });

const languageSelect = el('ui-language');
function paintLanguage() {
  translatePage();
  removal.render();
  rename.render();
  remoteScreen.render();
  peerShell.render();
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
  try {
    const restored = await call('RestoreStartupProjects');
    if (restored.Entry) {
      show('project', restored.Entry.ID);
      state = restored;
      paint();
    }
  } finally {
    await loadProjects();
  }
}).then(async () => {
  const tools = await call('TakeRemoteInstallSelection');
  if (!tools?.length) return;
  workspace.openSettings('settings-device');
  for (const tool of tools) {
    if (tool === 'OpenSSH') await peerShell.setup().catch(showError);
    else await remoteScreen.install(tool).catch(showError);
  }
}).catch(showError);
poll();
nearby.poll();
