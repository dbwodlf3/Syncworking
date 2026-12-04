import { call, copyText } from './desktop.js';
import { renderFileConflicts, showFileConflicts } from './file-conflicts.js';
import { createGitFolderDialog } from './git-folders.js';
import { locale, setLocale, t, translateError, translatePage } from './i18n.js';
import { createNearbyView } from './nearby.js';
import { showProjectActivity } from './project-activity.js';
import { projectName, renderProjectList } from './project-list.js';
import { button, el, row, setMessage } from './ui.js';
import { createWorkspace } from './workspace.js';

const draft = [];
const codes = new Map();
const projectSettings = el('project-settings-dialog');
const spaceDialog = el('space-dialog');
const addFolderDialog = el('add-folder-dialog');
const removeDialog = el('remove-project-dialog');
const dialogNotices = [
  [el('git-folder-dialog'), 'git-folder-notice'],
  [spaceDialog, 'space-notice'],
  [addFolderDialog, 'add-folder-notice'],
  [removeDialog, 'remove-project-notice'],
  [projectSettings, 'project-settings-notice'],
];
let editingSpace = '';
let view = 'welcome';
let selected = '';
let state = null;
let busy = false;
let projects = null;
let projectListRequest = 0;
let managedFoldersKey = '';
let managedPeersKey = '';
let approvalRequest = '';
let lanKey = '';
let lanOverride = '';
let noticeState = {};
try { el('binary').value = localStorage.getItem('syncthing-binary') || ''; } catch { /* Use the bundled executable. */ }

function notice(key, { message, error = false } = {}) {
  noticeState = { key, message, error };
  paintNotice();
}

function paintNotice() {
  const { key, message, error } = noticeState;
  const content = key ? t(key) : translateError(message);
  const dialog = dialogNotices.find(([dialog]) => dialog.open);
  const pageNotice = workspace.settingsOpen ? 'settings-notice' : view === 'create' ? 'create-notice' : 'notice';
  const target = dialog?.[1] ?? pageNotice;
  for (const id of ['notice', 'create-notice', 'settings-notice', ...dialogNotices.map(([, id]) => id)]) {
    const element = el(id);
    element.textContent = id === target ? content || '' : '';
    element.hidden = !element.textContent;
    element.dataset.error = error;
  }
}

function controls() {
  for (const button of document.querySelectorAll('button:not(#toggle-sidebar, .settings-back, .settings-nav button, #clear-settings-query)')) {
    button.disabled = busy;
  }
  workspace.updateControls(busy);
  paintCreateSubmit();
  el('choose-folder').disabled ||= draft.length >= 12;
  const running = Boolean(state?.Sync.running);
  el('add-folder').disabled ||= !state?.Entry || state.Entry.Project.Folders?.length >= 12;
  for (const button of el('managed-folders').querySelectorAll('.dialog-icon-action')) {
    button.disabled ||= !running && !state?.Entry?.PendingFolderAdds?.includes(button.dataset.folderId);
  }
  const invitationBusy = Boolean(state?.Pending || state?.Sent);
  el('issue-button').disabled ||= invitationBusy || !el('lan').value;
  for (const button of el('direct-targets').querySelectorAll('button')) {
    button.disabled ||= invitationBusy || !state?.Entry?.Project.Folders?.length;
  }
  gitFolders.updateControls(state?.Entry, busy);
}

function paintCreateSubmit() {
  el('create-project').disabled = busy || !draft.length || !el('name').value.trim() || !el('create-space').value;
}

function draftFolders() {
  const list = el('selected-folders');
  list.replaceChildren(...draft.map(({ name, path }, index) => {
    const segments = path?.split(path.includes('/') ? '/' : '\\').filter(Boolean);
    const title = name || segments.at(-1) || path;
    const remove = button(t('removeFromList'), () => {
      draft.splice(index, 1);
      draftFolders();
      const remaining = list.querySelectorAll('button');
      (remaining[index] || remaining[index - 1] || el('choose-folder')).focus();
    });
    remove.setAttribute('aria-label', `${t('removeFromList')} · ${title}`);
    return row(title, name ? t('newSharedFolder') : path, remove);
  }));
  list.hidden = !draft.length;
  el('create-folders-empty').hidden = Boolean(draft.length);
  controls();
}

function binary() {
  const value = el('binary').value.trim();
  try { localStorage.setItem('syncthing-binary', value); } catch { /* Optional preference. */ }
  return value;
}

function show(next, id = '') {
  view = next;
  selected = id;
  lanOverride = '';
  state = null;
  showInviteOptions(false);
  notice();
  paint();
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
  if (view === 'create') refreshCreateStorage();
  paintProjectSpace();
  renderFileConflicts(projects, selected);
}

function paintProjects() {
  renderProjectList(projects, selected, {
    openProject: (id) => perform(async () => {
      show('project', id);
      await loadSelected();
    }),
    editSpace: openSpaceDialog,
    openConflicts: (id) => showFileConflicts(id, projects),
    refreshControls: controls,
  });
}

function paintProjectSpace() {
  const space = projects?.Spaces?.find((space) => space.ID === state?.Entry?.SpaceID);
  el('project-space-name').textContent = space?.Name || '';
}

el('show-project-activity').addEventListener('click', () => showProjectActivity(selected));
el('project-file-conflicts').addEventListener('click', () => showFileConflicts(selected, projects));

async function loadSelected() {
  const id = selected;
  if (!id) return;
  const result = await call('Status', id);
  if (selected !== id) return;
  const code = codes.get(id);
  const changed = JSON.stringify(result) !== JSON.stringify(state);
  state = result;
  if (changed || (code && Date.now() >= code.Expires * 1000)) paint();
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
  el('guest-approval').hidden = !state?.ApprovalCode;
  el('guest-approval-code').textContent = state?.ApprovalCode || '';
  el('project').hidden = !entry || waiting;
  el('project-settings-members').hidden = !isManager;
  el('toggle-invite').hidden = !isManager || !running;
  if (!isManager || !running) showInviteOptions(false);
  el('project-name').textContent = projectName(entry);
  paintProjectSpace();
  renderFileConflicts(projects, selected);
  el('sync-toggle').toggleAttribute('data-running', running);
  el('sync-toggle-label').textContent = t(running ? 'stopSync' : 'startSync');
  el('empty-members').hidden = peers.length > 0;
  el('empty-members').textContent = t(running ? 'noMembers' : 'startToSeeMembers');

  paintLAN();

  paintFolders(entry, running);
  el('peers').replaceChildren(...peers.map((peer) => row(peerName(peer), '', null, peerStatus(peer))));
  paintPeerManagement(peers, running);
  paintInvitations(isManager && running);
  controls();
}

function paintFolders(entry, running) {
  const folders = entry?.Project.Folders || [];
  const states = { idle: t('idle'), scanning: t('scanning'), syncing: t('syncing'), error: t('folderError') };
  el('empty-folders').hidden = folders.length > 0;
  el('active-folders').replaceChildren(...folders.map((folder, i) => {
    const disk = state?.Sync.folders?.[i];
    const git = entry.GitFolders?.[folder.ID];
    const details = disk ? [states[disk.State] || disk.State, t('remaining', { count: disk.Remaining })] : [];
    if (git) details.push(`Git ${git.Remote}/${git.RemoteBranch}`);
    return row(folder.Name, folder.Path, null, details.join(' · '));
  }));
  paintFolderManagement(folders, running);
}

function paintInvitations(canInvite) {
  const hasRequest = Boolean(canInvite && state?.Pending);
  el('pending').hidden = !hasRequest;
  const settingsButton = el('show-project-settings');
  settingsButton.toggleAttribute('data-pending-request', hasRequest);
  const settingsLabel = t(hasRequest ? 'projectSettingsWithRequest' : 'projectSettings');
  settingsButton.setAttribute('aria-label', settingsLabel);
  settingsButton.title = settingsLabel;
  el('request-name').textContent = state?.Pending ? state.Pending.Name + ' · ' + state.Pending.Address : '';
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
  const sentName = sent ? t('awaitingResponse', { name: sent.Name }) : '';
  if (el('sent-invitation-name').textContent !== sentName) el('sent-invitation-name').textContent = sentName;
  el('sent-invitation-expiry').textContent = sent ?
    t('sentExpiry', { time: new Date(sent.Expires * 1000).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' }) }) : '';

  const code = codes.get(selected);
  if (code && Date.now() >= code.Expires * 1000) codes.delete(selected);
  const liveCode = codes.get(selected);
  el('invitation').hidden = !liveCode;
  el('issued-code').value = liveCode?.Code || '';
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

let createStorageRequest = 0;
async function refreshCreateStorage() {
  paintCreateSubmit();
  const request = ++createStorageRequest;
  const name = el('name').value.trim();
  const space = el('create-space').value;
  el('create-storage-default').hidden = false;
  setMessage('create-storage-path', '');
  const path = name && space ? await call('ProjectStorage', '', space, name).catch(() => '') : '';
  if (request !== createStorageRequest) return;
  el('create-storage-default').hidden = Boolean(path);
  setMessage('create-storage-path', path);
}

let folderProject = '';
function openAddFolder(id = '') {
  folderProject = id;
  el('add-folder-form').reset();
  setMessage('folder-storage-path', el(id ? 'settings-storage-path' : 'create-storage-path').textContent);
  notice();
  addFolderDialog.showModal();
}

el('create-space').addEventListener('change', refreshCreateStorage);
el('name').addEventListener('input', refreshCreateStorage);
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
    if (draft.some((folder) => folder.name?.toLocaleLowerCase() === name.toLocaleLowerCase())) {
      throw new Error('프로젝트 저장 경로에 같은 이름의 폴더가 있습니다');
    }
    draft.push({ name });
    draftFolders();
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
    if (!draft.some((folder) => folder.path === path)) draft.push({ path });
    draftFolders();
    addFolderDialog.close();
  }
}));
el('choose-binary').addEventListener('click', () => perform(async () => {
  const path = await call('ChooseBinary', locale());
  if (path) el('binary').value = path;
}));
function openSpaceDialog(space) {
  editingSpace = space?.ID || '';
  el('space-dialog-title').textContent = t(space ? 'renameProjectSpace' : 'newProjectSpace');
  const name = el('space-name');
  name.value = space?.Name || '';
  notice();
  spaceDialog.showModal();
  name.select();
}

el('add-space').addEventListener('click', () => openSpaceDialog());
el('cancel-space').addEventListener('click', () => spaceDialog.close());
spaceDialog.addEventListener('close', () => notice());
submitAction('space-form', async () => {
  const space = await call('SaveProjectSpace', editingSpace, el('space-name').value);
  await loadProjects();
  if (!editingSpace) {
    el('create-space').value = space.ID;
    el('join-space').value = space.ID;
    refreshCreateStorage();
  }
  spaceDialog.close();
});
submitAction('host', async () => {
  const spaceID = el('create-space').value;
  const paths = draft.flatMap(({ path }) => path ? [path] : []);
  const names = draft.flatMap(({ name }) => name ? [name] : []);
  const created = await call('CreateProjectWithFolders', spaceID, el('name').value.trim(), paths, names, binary());
  draft.length = 0;
  el('host').reset();
  el('create-space').value = spaceID;
  refreshCreateStorage();
  draftFolders();
  show('project', created.Entry.ID);
  await update(created);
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
  codes.delete(selected);
  await loadSelected();
  await loadProjects();
}));
el('show-project-settings').addEventListener('click', () => {
  const project = state.Entry.Project;
  const field = el('rename-project-name');
  field.setCustomValidity('');
  field.value = projectName(state.Entry);
  el('project-settings-space').value = state.Entry.SpaceID;
  const id = selected;
  setMessage('settings-storage-path', '');
  projectSettings.showModal();
  call('ProjectStorage', id, '', '').then((path) => {
    if (selected === id && projectSettings.open) setMessage('settings-storage-path', path);
  }).catch(showError);
  paintFolderManagement(project.Folders || [], Boolean(state.Sync.running));
  paintPeerManagement(state.Sync.peers || [], Boolean(state.Sync.running));
  controls();
  paintNotice();
  field.select();
});
projectSettings.addEventListener('close', paintNotice);
el('rename-project-form').addEventListener('submit', (event) => {
  event.preventDefault();
  const field = el('rename-project-name');
  const name = field.value.trim();
  if (!name) {
    field.value = '';
    field.reportValidity();
    return;
  }
  const id = selected;
  const spaceID = el('project-settings-space').value;
  if (name === projectName(state.Entry) && spaceID === state.Entry.SpaceID) {
    projectSettings.close();
    return;
  }
  perform(async () => {
    await call('UpdateProject', id, spaceID, name);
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
    codes.delete(id);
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
  el('managed-folders').replaceChildren(...folders.map((folder) => {
    const item = el('managed-folder-row').content.firstElementChild.cloneNode(true);
    item.querySelector('strong').textContent = folder.Name;
    item.querySelector('small').textContent = folder.Path;
    const git = item.querySelector('.secondary');
    git.textContent = t('gitRepository');
    git.addEventListener('click', () => gitFolders.open(folder, state.Entry));
    const control = item.querySelector('.dialog-icon-action');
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
  return peer.name || peer.id.slice(0, 7);
}

function peerStatus(peer) {
  return t(peer.connected ? 'connected' : 'awaitingConnection');
}

function paintPeerManagement(peers, running) {
  if (!projectSettings.open || state?.Entry?.Role !== 'host') return;
  el('empty-managed-peers').hidden = peers.length > 0;
  const count = el('managed-peer-count');
  count.hidden = !running || !peers.length;
  count.textContent = `(${new Intl.NumberFormat(locale()).format(peers.length)})`;
  const key = JSON.stringify([locale(), selected, peers]);
  if (key === managedPeersKey) return;
  managedPeersKey = key;
  el('managed-peers').replaceChildren(...peers.map((peer) => {
    const revoke = button(t('revokeAccess'), async () => {
      await perform(async () => update(await call('RevokeGuest', selected, peer.id)));
      if (projectSettings.open && document.activeElement === document.body) {
        (revoke.isConnected ? revoke : el('close-project-settings')).focus();
      }
    });
    return row(peerName(peer), peerStatus(peer), revoke);
  }));
}

for (const [id, approve] of [['approve', true], ['deny', false]]) {
  el(id).addEventListener('click', () => {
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
  codes.set(selected, await call('CreateCode', selected, el('lan').value));
  paint();
});
el('cancel-direct-invitation').addEventListener('click', () => perform(async () => {
  await call('CancelDirectInvitation', selected);
  await loadSelected();
  notice('inviteCancelled');
}));
function paintLAN() {
  const select = el('lan');
  const addresses = state?.Sync.lan || [];
  const key = JSON.stringify(addresses);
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
  paintLAN();
  controls();
});
el('copy').addEventListener('click', () => perform(async () => {
  await copyText(el('issued-code').value);
  notice('codeCopied');
}));

function sendInvitation(peerID) {
  perform(async () => {
    const project = selected;
    codes.delete(project);
    paint();
    await call('SendDirectInvitation', project, peerID);
    await loadSelected();
  });
}

function respondToInvite(id, accept) {
  if (!id) return;
  perform(async () => {
    const projectID = await call('RespondDirectInvitation', id, accept, accept ? binary() : '');
    await nearby.load();
    if (accept) {
      show('project', projectID);
      await loadSelected();
      await loadProjects();
    }
  });
}

async function poll() {
  try {
    if (!busy) {
      if (selected) await loadSelected();
      if (!busy) await loadProjects();
    }
  } catch (error) { if (!busy) showError(error); }
  finally { setTimeout(poll, 1800); }
}

const workspace = createWorkspace({
  getView: () => view,
  navigate: show,
  onSettingsChange: paintNotice,
  refreshControls: controls,
  showError,
});
const gitFolders = createGitFolderDialog({ perform, notice, reloadProject: loadSelected, refreshControls: controls });
const nearby = createNearbyView({ sendInvitation, respondToInvite, refreshControls: controls });

const languageSelect = el('ui-language');
function paintLanguage() {
  translatePage();
  workspace.render();
  lanKey = '';
  paint();
  draftFolders();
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
  const restored = await call('RestoreLoginProject');
  if (restored.Entry) {
    show('project', restored.Entry.ID);
    await update(restored);
  }
}).then(poll);
nearby.poll();
