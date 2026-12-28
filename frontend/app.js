import { Events } from '/wails/runtime.js';
import { createAddFolderDialog } from './add-folder.js';
import { createProjectForm } from './create-project.js';
import { call, errorText, onWindows } from './desktop.js';
import { createFileConflicts } from './file-conflicts.js';
import { createGitFolderDialog } from './git-folders.js';
import { locale, sentences, setLocale, t, translateError, translatePage } from './i18n.js';
import { createInvitations } from './invitations.js';
import { createLastRunning } from './last-running.js';
import { createModelReview } from './model-review.js';
import { createNearby } from './nearby.js';
import { createNotices } from './notices.js';
import { createOperations } from './operations.js';
import { createPeerCommands } from './peer-commands.js';
import { createPeerShell } from './peer-shell.js';
import { createProjectActivity } from './project-activity.js';
import { createCluster } from './project-cluster.js';
import { createRecentChanges } from './project-changes.js';
import { createProjectFolders } from './project-folders.js';
import { createProjectHome } from './project-home.js';
import { createProjectList } from './project-list.js';
import { createProjectMembers } from './project-members.js';
import { createProjectRemoval } from './project-removal.js';
import { createProjectNow } from './project-now.js';
import { createProjectSettings } from './project-settings.js';
import { createProjectTasks } from './project-tasks.js';
import { createProjectView } from './project-view.js';
import { isStopped, isSyncing, maxProjectFolders, projectItems, projectNeeds } from './project.js';
import { createRemoteScreen } from './remote-screen.js';
import { createRequests } from './requests.js';
import { createSetupTools } from './setup-tools.js';
import { createSpaceDialog } from './space-dialog.js';
import { createSSHApproval } from './ssh-approval.js';
import { confirmChange, el, recoverFocus, setOptions, setText, topDialog } from './ui.js';
import { createAppUpdates } from './updates.js';
import { countWork } from './work.js';
import { createWorkspace } from './workspace.js';
import { createZoom } from './zoom.js';

const main = el('main');
const landings = { welcome: 'home-title', create: 'name', join: 'code', project: 'project-name' };
let view = 'welcome';
let selected = '';
let catalog = null; // All projects on this PC.
let state = null; // The last status of the selected project.
let items = [];
let catalogError = '';
let statusError = '';
let catalogReading;
let statusReading = null; // The one under way for the open project.
let nextReading = 0; // The timer for the state of the open project.
let stateDue = 0; // The timer for a state that is late.
let visits = 0;
let restored = false; // Whether the app has started what it starts by itself.
let looks = 0; // How often the window was shown or hidden.
let outdated = false; // Whether the projects are still being read again after the window was hidden.
let trayStatus = '';

const { render: renderNotices, show: notice } = createNotices(() => workspace.settingsOpen ? 'settings' : view);
const { paint: paintControls, perform, isRunning } = createOperations({
  selected: () => selected, clearNotice: () => notice(), refresh, report,
});

function getProject() {
  return {
    id: selected, state, catalog, error: statusError, item: items.find((item) => item.id === selected), now: now.get(selected),
  };
}

// Reads and actions outside the app change nothing here, so nothing has to wait.
async function attempt(action, target = selected) {
  notice();
  try { await action(); } catch (error) { report(error, target); }
}

function report(error, target = selected) {
  if (error?.cause?.code === 'engine-missing') workspace.openSettings('settings-sync');
  // The person may have moved on to another project in the meantime. A target
  // can also be a part of a project.
  const [project] = target.split('/');
  const elsewhere = project === selected ? null : items.find((item) => item.id === project);
  notice('', { message: errorText(error), prefix: elsewhere?.name, error: true });
}

// A page that changes by itself leaves the settings over it open, and what a
// message tells.
function show(next, id = '', byItself = false) {
  visits++;
  view = next;
  selected = id;
  state = null;
  statusError = '';
  if (byItself) workspace.resetPage();
  else workspace.closeSettings(false);
  invitations.reset();
  createForm.resetValidation();
  if (byItself) renderNotices();
  else notice();
  main.scrollTop = 0;
  main.scrollIntoView();
  paint();
  if (!topDialog()) moveFocus();
  if (view === 'welcome') now.loadAll();
  clearTimeout(stateDue);
  stateDue = setTimeout(goOnWithoutAnswer, 2000);
  return loadSelected();
}

// What takes a project away can take a while. Whoever has gone on to another page
// or to the settings meanwhile stays there.
function leaveProject(id, page = 'welcome') {
  if (id === selected) show(page, '', true);
}

// Another change of a project can hold back its state, for minutes with a busy
// engine. Somebody who opens the page then can still end a command.
function goOnWithoutAnswer() {
  if (document.hidden || !selected || state || statusError) return;
  state = stateWithoutAnswer();
  paint();
  now.load();
}

// A control that stays on screen keeps the focus. Forms start at their first field.
function moveFocus() {
  const focused = document.activeElement;
  if (view === 'create' || view === 'join' || focused === document.body || !focused.checkVisibility()) {
    el(landings[view]).focus({ preventScroll: true });
  }
}

// A change can take a while. The project it leads to opens by itself only if
// the person is still where they asked for it.
function openResult() {
  const visit = visits;
  return (id) => { if (visit === visits && !topDialog()) show('project', id); };
}

async function openProject(id, intent = '') {
  if (id !== selected) await show('project', id);
  else {
    workspace.closeSettings(false);
    // The list can tell of a request before the page shows it.
    if (intent && el(answers[intent]).hidden) await (statusReading ?? loadSelected());
  }
  if (id !== selected) return;
  if (intent === 'join') invitations.review();
  if (intent === 'deletions') projectView.reviewRequest();
  paint(); // The strip leaves out what is in view now.
}

// Leads from Home to the agent tasks that somebody here can settle. The list
// knows enough of their project, so they do not wait for its state. That can be
// late, and then the tasks would open over something else.
function openIssues(id) {
  openProject(id);
  tasks.open({ ...getProject(), state: state ?? stateWithoutAnswer() }, { filter: 'issue' });
}

async function startAgain(control, ids) {
  await perform(control, async () => {
    const failures = [];
    for (const id of ids) await call('OpenProject', id, binary()).catch((error) => failures.push(error));
    if (failures.length) throw failures[0];
  });
}

// Ends once the latest answer is on the page, also if another reading overtook
// this one.
function loadProjects() {
  const complete = restored;
  const reading = readProjects();
  catalogReading = reading;
  return reading;

  async function readProjects() {
    let result = catalog;
    let failure = '';
    try { result = await call('Projects'); } catch (error) { failure = errorText(error); }
    if (reading !== catalogReading) return catalogReading;
    if (complete) lastRunning.begin();
    const first = !catalog && result;
    catalog = result;
    if (catalog && !failure) now.retain((catalog.Projects ?? []).map(({ ID }) => ID));
    catalogError = failure;
    if (statusError || state?.State === 'unknown') state = stateWithoutAnswer();
    if (document.hidden) paintTray();
    else paint();
    if (first) now.loadAll();
    else now.loadNewWork();
  }
}

// An engine can be too busy to answer, such as in its first scan of a large
// project. The list still knows the project, and whether its engine runs. The
// last state holds only if it is about the same.
function stateWithoutAnswer() {
  const Entry = catalog?.Projects?.find(({ ID }) => ID === selected);
  if (!Entry) return state;
  const running = Boolean(catalog.Devices?.[selected]);
  if (state?.Entry && state.Sync.running === running) return { ...state, Entry };
  return { State: 'unknown', Sequence: null, Entry, Sync: { running, deviceId: state?.Sync.deviceId } };
}

// Ends like loadProjects. Otherwise a review could begin before its request is
// on the page. The next reading follows the answer about the open project. One
// about a project that somebody has left can take minutes and delays nothing.
function loadSelected() {
  clearTimeout(nextReading);
  const id = selected;
  const reading = id && !document.hidden ? readSelected() : null;
  statusReading = reading;
  return reading;

  async function readSelected() {
    let result = null;
    let failure = '';
    try { result = await call('Status', id); } catch (error) { failure = errorText(error); }
    if (reading !== statusReading) return id === selected ? statusReading : null;
    statusReading = null;
    nextReading = setTimeout(loadSelected, 1800);
    const first = !state;
    state = result ?? stateWithoutAnswer();
    statusError = failure;
    paint();
    // This reading also updated the state in the list, so the sidebar follows at once.
    if (result && catalog && (catalog.States?.[selected] ?? 'stopped') !== result.State) loadProjects();
    if (first && state) now.load();
  }
}

// The controls of a change wait until the page shows what has become of it. Only
// a change to the open project itself shows in its state, which can be late. The
// list tells of any other one, such as one to the commands of a device.
function refresh(target) {
  const reading = loadSelected();
  return Promise.all([loadProjects(), nearby.load(), target === selected && reading]);
}

// Work, recent files and delivery counts often arrive together. Paint them
// once before the next frame, leaving user actions and navigation synchronous.
let pendingFrame = 0;
function readingsChanged() {
  if (document.hidden) return paintTray();
  if (!pendingFrame) pendingFrame = requestAnimationFrame(paint);
}

function paintTray() {
  if (!catalog) return;
  items = projectItems(catalog, t('joiningProject'), t('unreadableProject'), now.get);
  paintOverview(catalog.Spaces ?? [], true);
}

function paint() {
  if (pendingFrame) cancelAnimationFrame(pendingFrame);
  pendingFrame = 0;
  const focused = document.activeElement;
  for (const [name, id] of [['welcome', 'welcome'], ['create', 'create-panel'], ['join', 'join-panel'], ['project', 'project-view']]) {
    el(id).hidden = view !== name;
  }
  workspace.render();
  setText(el('catalog-error').querySelector('p'), catalogError && t('catalogError', { error: translateError(catalogError) }));
  el('catalog-error').hidden = !catalogError;
  if (catalog) {
    const spaces = (catalog.Spaces ?? []).map(({ ID, Name }) => [ID, Name]);
    items = projectItems(catalog, t('joiningProject'), t('unreadableProject'), now.get);
    for (const id of ['create-space', 'join-space', 'project-settings-space']) setOptions(el(id), spaces);
    for (const field of document.querySelectorAll('.space-field')) field.hidden = spaces.length < 2;
    if (view === 'create') createForm.render();
  } else {
    setText(el('home-title'), t(catalogError ? 'projects' : 'loadingProject'));
  }
  const project = getProject();
  projectView.render(project);
  renderFolders(project);
  renderMembers(project);
  renderChanges(project);
  invitations.render(project);
  projectSettings.render(project);
  gitFolders.render(project);
  conflicts.render(project);
  tasks.render(project);
  if (catalog) paintOverview(catalog.Spaces ?? []);
  else nearby.renderInvitations(); // They arrive also while the projects cannot be read.
  paintControls();
  // An answer can take away what somebody was about to press.
  if (!focused.checkVisibility()) recoverFocus(focused.closest('section'));
}

function middleOf(part) {
  const { top, bottom } = part.getBoundingClientRect();
  return (top + bottom) / 2;
}

const isAbove = (part) => middleOf(part) <= main.getBoundingClientRect().top;

// Whether somebody sees this part of the page, or has just worked in it.
function isInView(part) {
  return (!isAbove(part) && middleOf(part) < main.getBoundingClientRect().bottom) || part.contains(document.activeElement);
}

// The part of a project's page that has the answer to such a request.
const answers = { join: 'pending', deletions: 'waiting' };

// How the page itself shows the requests.
function requestsOnPage() {
  const onPage = !workspace.settingsOpen;
  return {
    home: onPage && view === 'welcome', isAbove,
    answering: ({ ProjectID, Kind }) => onPage && ProjectID === selected && Kind in answers && isInView(el(answers[Kind])),
  };
}

// A request runs out after minutes, so the strip tells of it while its place on
// the page is out of view. What somebody reads below stays where it is. Returns
// how many requests wait.
function paintRequests() {
  const { scrollTop } = main;
  const pageEnd = () => main.getBoundingClientRect().top + main.scrollHeight - main.scrollTop;
  const before = pageEnd();
  const waiting = requests.render(catalog, items, requestsOnPage());
  if (scrollTop) main.scrollTop += pageEnd() - before;
  return waiting;
}

// What the strip tells goes as soon as it comes into view. Later it would push
// away what somebody is about to press. It only comes with the next reading:
// if it followed the page both ways, it would flicker under a held scroll bar.
main.addEventListener('scroll', () => {
  if (!requests.isRepeated(requestsOnPage())) return;
  const focused = document.activeElement;
  paintRequests();
  if (!focused.checkVisibility()) recoverFocus();
}, { passive: true });

// Home, the sidebar and the strip agree on what needs somebody.
function paintOverview(spaces, trayOnly = false) {
  const waiting = trayOnly ? (catalog.Requests?.length ?? 0) + nearby.pendingInvitations() : paintRequests();
  const open = projectNeeds(items, (id) => countWork(now.get(id).work, 'issue'));
  const status = renderHome({
    projects: trayOnly ? items : projectList.sort(spaces, items), open, requests: waiting, stopped: lastRunning.update(items), nowOf: now.get, trayOnly,
    outdated: outdated || Boolean(catalogError), searching: catalog.SearchingConflicts,
  });
  if (status !== trayStatus) call('SetTrayStatus', trayStatus = status).catch(report);
  if (trayOnly) return;
  const counts = new Map();
  for (const { item, kind } of open) {
    if (kind !== 'error') counts.set(item.id, (counts.get(item.id) ?? 0) + 1);
  }
  projectList.render(spaces, items.map((item) => ({ ...item, needs: item.requests + (counts.get(item.id) ?? 0) })), selected);
}

const binaryField = el('binary');
const binary = () => binaryField.value.trim();
function saveBinary() {
  try { localStorage.setItem('syncthing-binary', binary()); } catch { /* Keep it for this session. */ }
}
try { binaryField.value = localStorage.getItem('syncthing-binary') ?? ''; } catch { /* Use the bundled executable. */ }
binaryField.addEventListener('change', saveBinary);
el('choose-binary').addEventListener('click', ({ currentTarget }) => perform(currentTarget, async () => {
  const path = await call('ChooseBinary');
  if (!path) return;
  binaryField.value = path;
  saveBinary();
}));

const setupTools = createSetupTools({ perform, notice });
const modelReview = createModelReview({ perform });
const remoteScreen = createRemoteScreen({ perform, notice, install: setupTools.install });
const peerShell = createPeerShell({ perform, notice, report });
const sshApproval = createSSHApproval({ attempt, perform, notice, install: setupTools.install });
const nearby = createNearby({
  perform, onChange: readingsChanged,
  accept: (control, offer) => accept(control, offer.id, () => call('RespondDirectInvitation', offer.id, true, binary()), () => confirmInvitation(offer)),
});
const conflicts = createFileConflicts({ attempt, report });
const gitFolders = createGitFolderDialog({ attempt, perform, notice });
const createForm = createProjectForm({ attempt, perform, notice, binary, openResult });
const addFolder = createAddFolderDialog({ attempt, perform, createForm });
const spaceDialog = createSpaceDialog({
  perform,
  async onCreated(id) {
    await loadProjects();
    el('create-space').value = el('join-space').value = id;
  },
});
const removal = createProjectRemoval({ perform, paintControls, notice, leave: leaveProject });
const projectSettings = createProjectSettings({ attempt, perform, notice, report, removal });
const tasks = createProjectTasks({ perform, notice });
const cluster = createCluster({ getProject, tasks, perform, notice, attempt });
const activity = createProjectActivity({ attempt, notice });
const now = createProjectNow({ getProject, onChange: readingsChanged, getRunning: () => items.filter(isSyncing).map(({ id }) => id) });
const renderChanges = createRecentChanges({ showHistory: activity.showHistory });
const invitations = createInvitations({ getProject, attempt, perform, notice, nearby });
const openConflicts = (id) => conflicts.open(id, catalog);
const requests = createRequests({
  openProject, reviewShell: sshApproval.open, showHome: () => show('welcome'), renderInvitations: nearby.renderInvitations,
});
const lastRunning = createLastRunning();
const renderHome = createProjectHome({
  openProject, openConflicts, openIssues, startAgain, nearby,
  leaveStopped() {
    lastRunning.dismiss();
    paint();
  },
});
const projectList = createProjectList({ openProject, editSpace: spaceDialog.open });
const projectView = createProjectView({ perform, notice, isRunning, leave: leaveProject, binary, onTakeOver: () => invitations.choose() });
const renderFolders = createProjectFolders({
  attempt, perform, notice,
  openGit(item) {
    gitFolders.open(item);
    paintControls();
  },
});
const renderMembers = createProjectMembers({
  perform, openDesktop: remoteScreen.open, openShell: peerShell.open, reviewShell: sshApproval.open,
  openTask: (wanted) => tasks.open(getProject(), { wanted }), openFinished: () => tasks.open(getProject(), { filter: 'finished' }),
  ownName: nearby.ownName, canInvite: nearby.canInvite, commands: createPeerCommands({ attempt, perform, notice }),
});
const updates = createAppUpdates({
  perform, report, onChange: () => workspace.render(),
  hasDraft: () => createForm.folderCount() > 0,
});
const workspace = createWorkspace({
  getView: () => view, navigate: show,
  onSettingsChange() {
    visits++;
    renderNotices();
    if (catalog) paint();
    if (workspace.settingsOpen) modelReview.load();
  },
  isSupported({ id, dataset }) {
    if ('screenTool' in dataset) return Boolean(catalog?.CanOpenPeerDesktop);
    if ('sshServer' in dataset) return Boolean(catalog?.CanOpenPeerShell);
    if ('localCleanup' in dataset) return Boolean(catalog?.LocalCleanup);
    return id !== 'app-update-settings' || updates.supported();
  },
});

el('catalog-error').querySelector('button').addEventListener('click', loadProjects);
el('add-space').addEventListener('click', () => spaceDialog.open());
el('project-file-conflicts').addEventListener('click', () => openConflicts(selected));
el('show-project-activity').addEventListener('click', () => activity.open(state));
el('show-project-tasks').addEventListener('click', () => tasks.open(getProject()));
el('show-cluster').addEventListener('click', cluster.open);
el('show-project-settings').addEventListener('click', () => projectSettings.open(getProject()));
el('open-guide').addEventListener('click', () => attempt(() => call('OpenGuide')));

function roomForFolder(count) {
  if (count < maxProjectFolders) return true;
  notice('folderLimit', { values: { count: maxProjectFolders }, error: true });
  return false;
}
el('choose-folder').addEventListener('click', () => {
  if (roomForFolder(createForm.folderCount())) addFolder.open({ directory: createForm.directory() });
});
el('add-folder').addEventListener('click', () => {
  const { Entry } = state;
  if (roomForFolder(Entry.Project.Folders?.length ?? 0)) addFolder.open({ projectID: Entry.ID, stopped: isStopped(state) });
});

// An invitation is a connection code or the ID of a direct one. Its project can
// already be on this PC. Connecting then shares the files that are here, and
// what one side has deleted disappears from the other one too. A person confirms
// that first, unless the two PCs are connected anyway.
async function accept(control, invitation, join, review) {
  const open = openResult();
  let known, id;
  let agreed = false;
  await perform(control, async () => {
    known = await call('InvitedProject', invitation);
    agreed = known ? known.Connected : !review;
  });
  if (known === undefined) return false;
  if (!agreed) agreed = await (known ? confirmReconnect(known) : review());
  if (agreed) await perform(control, async () => open(id = await (known ? call('ReconnectProject', invitation, binary()) : join())));
  return Boolean(id);
}

// Joining lets the other PCs edit files and run programs here, so a person sees
// who asks, what follows and where the files go.
async function confirmInvitation({ Project, Sender, SenderID, NameConflict }) {
  const path = await call('ProjectStorage', '', 'default', Project).catch(() => '');
  const effects = [
    NameConflict && sentences(t('nameConflict'), t('compareSender')),
    t('acceptEffect', { project: Project, name: Sender }),
    t('trustedProjectAccess'),
    path && t('filesArriveIn', { path }),
  ];
  return confirmChange({
    action: t('acceptInvite'), name: Sender, identifier: SenderID.slice(0, 12),
    effect: effects.filter(Boolean).join('\n\n'), danger: NameConflict,
  });
}

function confirmReconnect({ Name, Inviter, DeviceID, Current, Recorded, Manages, SignsIn }) {
  const guest = Current ? 'reconnectCurrent' : 'reconnectEffect';
  const effects = [
    t(Manages ? 'reconnectManagers' : guest, { project: Name }),
    SignsIn && t('removalSSH'),
    // This PC knows the device ID of its own Manager.
    !Current && t(Recorded ? 'reconnectCheck' : 'reconnectUnrecorded'),
  ];
  return confirmChange({
    action: t('reconnectProject'), name: Inviter || t('unnamedDevice'), identifier: DeviceID, effect: effects.filter(Boolean).join('\n\n'), danger: !Current && !Recorded,
  });
}

el('join').addEventListener('submit', async (event) => {
  event.preventDefault();
  const code = el('code').value;
  const accepted = await accept(event.submitter, code, () => call('JoinInSpace', el('join-space').value, code, binary()));
  if (accepted && el('code').value === code) el('code').value = '';
});

// The browser would explain an empty or wrong field in the language of the
// system. A message set here stays until the next attempt to submit.
document.addEventListener('invalid', ({ target }) => target.setCustomValidity(t(target.dataset.invalid ?? 'requiredField')), true);
document.addEventListener('input', ({ target }) => target.setCustomValidity?.(''), true);
document.addEventListener('click', ({ target }) => {
  for (const field of target.closest('button')?.form?.elements ?? []) field.setCustomValidity('');
}, true);

const language = el('ui-language');
function paintLanguage() {
  translatePage();
  nearby.render();
  setupTools.render();
  modelReview.load();
  updates.render();
  paint();
  renderNotices();
  call('SetNativeLanguage', locale()).catch(report);
}
language.value = locale();
language.addEventListener('change', () => {
  setLocale(language.value);
  paintLanguage();
});
paintLanguage();
createZoom({ report });
onWindows.then((windows) => { el('tray-help').hidden = !windows; });

async function continueSetup() {
  const tools = await call('TakeRemoteInstallSelection');
  if (!tools?.length) return;
  workspace.openSettings('settings-device');
  await setupTools.offer(tools);
}
Events.On('remote-setup', () => continueSetup().catch(report));
continueSetup().catch(report);
call('RestoreStartupProjects').catch(report).finally(() => {
  restored = true;
  loadProjects();
});

// People open the window from the tray for a short look. It must not show them
// what was true when they closed it.
document.addEventListener('visibilitychange', async () => {
  const look = ++looks;
  outdated = !document.hidden && items.length > 0;
  now.forget();
  paint();
  if (document.hidden) {
    clearTimeout(nextReading);
    statusReading = null; // A late answer must not restart polling in the tray.
    return;
  }
  const projects = loadProjects();
  const work = now.loadAllWork();
  loadSelected();
  if (selected && !state) {
    clearTimeout(stateDue);
    stateDue = setTimeout(goOnWithoutAnswer, 2000);
  }
  nearby.load();
  now.load();
  tasks.load();
  cluster.load();
  if (view === 'welcome') now.loadAll(work);
  await Promise.all([projects, work]);
  if (look !== looks) return;
  outdated = false;
  paint();
});

// Hidden windows only maintain the tray. Native notifications keep running
// independently. On return, resume the normal cadence after the fresh reads above.
function repeat(action, delay, hiddenDelay = 0) {
  let timer, running = false;
  function schedule() {
    clearTimeout(timer);
    const wait = document.hidden ? hiddenDelay : delay;
    if (wait && !running) timer = setTimeout(run, wait);
  }
  async function run() {
    if (document.hidden && !hiddenDelay) return;
    running = true;
    try { await action(); } finally {
      running = false;
      schedule();
    }
  }
  document.addEventListener('visibilitychange', schedule);
  run();
}
repeat(loadProjects, 1800, 10000);
repeat(nearby.load, 2000, 10000);
repeat(updates.reportInput, 1800);
repeat(tasks.load, 1800);
repeat(cluster.load, 4000);
repeat(now.loadWork, 3000);
repeat(now.loadNext, 3000, 3000);
repeat(now.loadUnsent, 5000);
repeat(now.loadChanges, 1000);
