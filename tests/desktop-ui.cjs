// Optional browser test of the window. Every resource comes from this checkout
// and the Wails bridge is a fake, so this never launches a sync engine or opens
// a user's files.
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');

const runtime = `
  const handlers = {};
  window.emit = name => handlers[name]?.forEach(handle => handle({}));
  export const Browser = { OpenURL: async url => { window.opened = url; } };
  export const Events = { On(name, handle) { (handlers[name] ||= []).push(handle); } };
  export const System = { Environment: async () => ({ OS: 'windows' }) };
  export const Window = { SetZoom: async size => { window.zoom = size; } };
  export const Clipboard = { SetText: async text => { window.clipboard = text; } };
  export const Call = { ByName: async (name, ...args) => structuredClone(await window.desktop(name.split('.').pop(), args)) };
`;

function fixtures(language) {
  // The app has run here before, and what is stopped now was stopped by somebody.
  if (!localStorage.length) localStorage.setItem('running-projects', '[]');
  localStorage.setItem('ui-language', language);
  const entry = (ID, Name, SpaceID, folders) => ({
    ID, Role: 'host', HostID: 'THIS-PC', SpaceID,
    Project: { ID, Name, Folders: folders.map((name, i) => ({ ID: ID + i, Name: name, Path: '/projects/' + name })) },
  });
  const catalog = {
    CanOpenPeerDesktop: true, CanOpenPeerShell: true, CanAllowCommands: true, LocalCleanup: true,
    AgentConnections: { a: { a0: [{ client: 'codex', state: 'configured', mcp: true, hook: true }, { client: 'claude', state: 'not-found' }] } },
    Spaces: [{ ID: 'one', Name: 'Design' }, { ID: 'two', Name: 'Studio' }, { ID: 'three', Name: 'Archive' }],
    Projects: [
      entry('a', 'Product workspace', 'one', ['Design system', 'Documents']),
      entry('b', 'Illustrations', 'one', ['Artwork']),
      entry('c', 'Material library', 'two', ['Textures', 'Resources']),
      entry('d', 'Reference', 'two', ['Archives']),
    ],
    States: { a: 'syncing', b: 'offline', c: 'error', e: 'error' },
    Reasons: { c: '동기화 엔진이 예기치 않게 종료됐습니다. 동기화를 다시 시작하세요' }, Devices: { a: { Connected: 1, Total: 2 }, b: { Connected: 0, Total: 2 } },
    Joins: [{ ID: 'e', SpaceID: 'two', Name: '', Reason: '연결 코드가 만료됐습니다' }],
    Requests: [{ Kind: 'join', ProjectID: 'a', DeviceID: 'NEW-PC', Name: 'New PC' }],
    Unreadable: [{ ID: 'f', File: '/library/f.json', Reason: '프로젝트 정보 파일이 손상됐습니다' }],
    FileConflicts: { b: [{ Original: 'C:\\projects\\Artwork\\draft.md', Copies: ['C:\\projects\\Artwork\\draft.sync-conflict-20261222-101500-NOTEBOO.md'] }] },
  };
  const peers = [
    { id: 'STUDIO-PC', name: 'Studio PC', connected: true, directLan: true, nearbyId: 'studio' },
    { id: 'NOTEBOOK', name: 'Notebook', connected: false, nearbyId: 'notebook' },
  ];
  const nearby = {
    Self: { Name: 'My PC', ID: 'this' }, Listening: true, DirectReady: true, Invitations: [],
    Devices: [{ ID: 'office', Name: 'Office PC', CanInvite: true }, { ID: 'studio', Name: 'Studio PC', CanInvite: true }],
  };
  const find = id => catalog.Projects.find(project => project.ID === id);
  find('a').GitFolders = { a1: { Path: '/projects/Documents', Remote: 'origin', LocalBranch: 'main', RemoteBranch: 'main' } };
  const hoursAgo = hours => new Date(Date.now() - hours * 3600000).toISOString();
  const work = {
    tasks: [
      { id: 't1', title: 'Polish the texts', agent: 'Claude Code', device: 'My PC', scope: '.', status: 'working', revision: 2, updated_at: hoursAgo(1), can_complete: true },
      { id: 't2', title: 'Sort the icons', agent: 'Codex', device: 'Old PC', scope: 'icons', status: 'working', revision: 1, updated_at: hoursAgo(200), needs_confirmation: true, can_close: true, folder_id: 'a1',
        questions: [{ kind: 'status', code: 'last_report', question: 'Stored text', device: 'My PC', answer: { code: 'completion_closed', text: 'Stored text' } }] },
      ...Array.from({ length: 32 }, (_, i) => ({ id: 'done' + i, title: 'Finished ' + i, agent: 'Codex', device: 'My PC', scope: 'icons', status: 'completed', revision: 1, updated_at: hoursAgo(100 + i) })),
    ],
    handoffs: [{
      id: 'h1', title: 'Render the banner', agent: 'Codex', device: 'My PC', worker_agent: 'Syncworking', worker_device: 'Studio PC', worker_id: 'w1', service: 'compute.render',
      status: 'issue', state: 'waiting', code: 'waiting.inputs', inputs_changed: true, local_requester: true, input_paths: ['banner.svg'], output_paths: ['banner.png'], folder_id: 'a0', can_cancel: true, updated_at: hoursAgo(2),
    }],
  };
  // A failure is a text, or a text and the code that comes with it.
  Object.assign(window, { catalog, nearby, work, instructions: 'outdated', review: { Allowed: false }, update: {}, sessions: {}, changes: [], recent: [], unsent: { 'STUDIO-PC': 3 }, fail: {}, hold: {} });
  // What a screen reader is told apart from the page itself.
  window.spoken = [];
  document.addEventListener('readystatechange', () => {
    new MutationObserver(records => window.spoken.push(...records.flatMap(({ addedNodes }) => [...addedNodes].map(node => node.textContent))))
      .observe(document.getElementById('announcements'), { childList: true });
  }, { once: true });
  // A held method answers only when the test releases it.
  window.release = method => window.hold[method].forEach(answer => answer()) || delete window.hold[method];
  const reads = {
    SetNativeLanguage() {}, RestoreStartupProjects: () => ({}), TakeRemoteInstallSelection: () => window.selected?.splice(0),
    SetTrayStatus(status) { window.tray = status; },
    SetUnsavedInput(unsaved) { window.unsaved = unsaved; },
    UpdateInfo: () => ({ Supported: true, Version: 'v1.0.0', State: 'idle', ...window.update }),
    PeerSSHApproval: () => ({ request_id: 'request', fingerprint: 'SHA256:example', account: 'user', setup_needed: !window.server, existing_only: !window.standard, authorize_command: 'Add-Content example' }),
    CheckPeerSSH: () => ({ port: 22, status: 'ready', login: window.login ?? 'pairing_required', pairing_advertised: true, client_missing: window.login === 'client_missing' }),
    InspectGitCheckout: () => window.checkout ?? { Path: '/projects/Documents', Branch: 'main', Remotes: ['origin'] },
    CheckAgentClients() {}, AgentInstructionState: () => window.instructions, ModelReview: () => window.review,
    ChooseFolder(directory) { window.offered = directory; return window.chosen; }, IsMovedFolder: (id, folder, chosen) => chosen === '/moved/Archives',
    Nearby: () => nearby,
    // Every project whose engine runs has a count of its devices.
    Projects: () => ({ ...catalog, Devices: Object.fromEntries(Object.entries(catalog.States)
      .filter(([id, state]) => !['starting', 'waiting'].includes(state) && (state !== 'error' || catalog.Devices[id]))
      .map(([id]) => [id, catalog.Devices[id] ?? { Connected: 0, Total: 0 }])) }),
    ProjectStorage: (id, space, name) => '/projects/' + (name || find(id).Project.Name),
    OpenFolder(path, allowParent) { window.opened = path; return allowParent ? '/projects' : path; },
    PreviewProjectFolders: (space, name, folders) => ({ Directory: '/projects/' + name, Paths: Object.fromEntries(folders.map(folder => [folder, `/projects/${name}/${folder}`])) }),
    ProjectWork(id, finished) {
      const [open, done] = [true, false].map(working => work.tasks.filter(task => (task.status === 'working') === working));
      const today = done.filter(task => task.updated_at > hoursAgo(24));
      return { tasks: [...open, ...done.slice(0, Math.max(finished, today.length))], handoffs: work.handoffs, finished: done.length };
    },
    ProjectCluster: () => window.cluster,
    SessionSettings: (_, id) => window.modelAccounts?.[id] ?? { auto: false, helpers: false, limit: 3, accounts: [] },
    RecentChanges: () => ({ Changes: window.recent, Indexing: Boolean(window.indexing) }), UnreceivedChanges: () => window.unsent,
    ProjectActivity: () => window.activity, ProjectFileHistory: () => window.versions,
    ActivityVersionPreview: () => ({ Mode: 'text', Text: 'Before' }),
    CompareActivityVersions: () => ({ Mode: 'diff', Hunks: [[{ Kind: 'original', OriginalLine: 1, Text: 'Before' }, { Kind: 'copy', CopyLine: 1, Text: 'After' }]] }),
    CompareConflictFiles: () => ({
      Mode: 'diff', Hunks: [[{ Kind: 'original', OriginalLine: 1, Text: 'Theirs' }, { Kind: 'copy', CopyLine: 1, Text: 'Mine' }]],
      Original: { Modified: hoursAgo(20), Size: 2048 }, Copy: { Modified: hoursAgo(21), Size: 1024 },
    }),
    InvitedProject: () => window.known ?? null, UnsentDeletions: () => ({ Count: 2, Unchecked: ['Assets'] }),
    ProjectLocalCopy: id => ({ Path: '/copies/' + id, Identity: id }),
    Status(id) {
      const damaged = catalog.Unreadable.find(item => item.ID === id);
      if (damaged) throw new Error(damaged.Reason);
      const join = catalog.Joins.find(item => item.ID === id);
      if (join) return { State: 'error', Sync: { error: join.Reason }, ...window.sessions[id] };
      const State = catalog.States[id] ?? 'stopped';
      const running = !['stopped', 'starting', 'error'].includes(State);
      const Entry = find(id);
      return {
        State, Entry: Entry ?? null,
        Pending: catalog.Requests.some(item => item.Kind === 'join' && item.ProjectID === id) ? { Name: 'New PC', DeviceID: 'NEW-PC', Address: '192.0.2.44', RequiresCode: true } : null,
        Sync: {
          running, deviceId: 'THIS-PC', error: State === 'error' ? '동기화 엔진이 예기치 않게 종료됐습니다. 동기화를 다시 시작하세요' : '',
          peers: running && State !== 'alone' ? peers : [], remaining: State === 'syncing' ? 2 : 0,
          lan: running ? [{ ip: '192.0.2.10', adapter: 'Wi-Fi', recommended: true }] : [],
          folders: running ? Entry.Project.Folders.map((folder, i) => ({ ID: folder.ID, State: State === 'syncing' && !i ? 'syncing' : 'idle' })) : [],
        },
        ...window.sessions[id],
      };
    },
  };
  const writes = {
    CreateCode(id) { window.sessions[id] = { Code: { Code: 'SW2-example', Expires: Date.now() / 1000 + 600 } }; },
    JoinInSpace(space) {
      catalog.Joins.push({ ID: 'g', SpaceID: space, Name: '' });
      return 'g';
    },
    RespondDirectInvitation(id, accepted) {
      nearby.Invitations = [];
      if (!accepted) return '';
      catalog.Joins.push({ ID: 'g', SpaceID: 'one', Name: 'Campaign' });
      catalog.States.g = 'waiting';
      window.sessions.g = { State: 'waiting', WaitingID: 'THIS-PC', ApprovalCode: '42', Sync: { running: true } };
      return 'g';
    },
    ReconnectProject() {
      window.sessions.d = { WaitingID: 'THIS-PC', JoinChecking: true, JoinDeletions: 2, ManagerCanReturn: !window.known.Current };
      catalog.Requests.push({ Kind: 'deletions', ProjectID: 'd', DeviceID: 'OFFICE-PC' });
      return 'd';
    },
    ConfirmReconnect(id) {
      window.sessions[id] = { WaitingID: 'THIS-PC', JoinChecking: true };
      catalog.Requests = catalog.Requests.filter(request => request.Kind !== 'deletions');
    },
    CancelReconnect(id) {
      const Sync = { running: true, deviceId: 'THIS-PC', peers: [{ id: 'STUDIO-PC', name: 'Studio PC', manager: true, needsInvite: true }] };
      window.sessions[id] = { ManagerAway: true, Sync };
    },
    TakeOverProject(id) {
      find(id).Manages = true;
      window.sessions[id] = {};
    },
    CreateProjectWithFolders(space, name, linked, created) {
      const project = entry('new', name, space, created);
      catalog.Projects.push(project);
      catalog.States.new = 'alone';
      return { Entry: project };
    },
    OpenProject(id) { catalog.States[id] = 'offline'; },
    StopProject(id) {
      delete catalog.States[id];
      catalog.Joins = catalog.Joins.filter(join => join.ID !== id);
    },
    RelocateFolder() {},
    MoveProjectToSpace(id, space) { find(id).SpaceID = space; },
    ChangeFolder(id, added, removed) {
      const { Project } = find(id);
      Project.Folders = Project.Folders.filter(folder => folder.ID !== removed);
    },
    SaveProjectSpace(id, Name) {
      const space = { ID: 'new-space', Name };
      catalog.Spaces.push(space);
      return space;
    },
    RemoveProjectSpace(id) { catalog.Spaces = catalog.Spaces.filter(space => space.ID !== id); },
    RemoveProject(id) {
      for (const list of ['Projects', 'Unreadable']) catalog[list] = catalog[list].filter(item => item.ID !== id);
    },
    RecycleLocalCopy: () => ({ Moved: 1 }),
    ApproveGuestWithCode() { catalog.Requests = []; },
    DecideGuest(id) { catalog.Requests = []; delete window.sessions[id]; },
    RequestPeerSSH() { window.login = 'awaiting_approval'; return 'requested'; }, SetupSSHClient() {}, OpenPeerShell() {},
    ApprovePeerSSH() { catalog.Requests = []; },
    SetupSSHServer: () => (window.server = 22), InstallScreenTool() {},
    DeferUpdate() { window.update.Postponed = true; },
    ApplyUpdateAnyway() {}, RevokeGuest() {}, SendDirectInvitation() {}, ShowConflictFile() {},
    AllowPeerCommands(id, device) {
      const running = [{ id: 7, command: 'npm test\nnpm run build' }, { id: 8, command: 'cargo build' }];
      catalog.Commands = { [id]: { [device]: { name: 'Studio PC', permission: 'allowed', running } } };
    },
    StopPeerCommand(id, device, run) {
      const own = catalog.Commands[id][device];
      own.running = own.running.filter(command => command.id !== run);
      if (!own.running.length) delete own.running;
    },
    WithdrawPeerCommands(id) { delete catalog.Commands[id]; return ['Material library']; },
    RemoveAgentSetup(project, folder) { catalog.AgentConnections[project][folder][0].state = 'removed'; },
    RestoreAgentSetup(project, folder) { catalog.AgentConnections[project][folder][0].state = 'configured'; },
    AddAgentInstructions() { window.instructions = 'current'; return true; },
    PullGitFolder: () => true, PushGitFolder: () => true, CancelGitFolder() {},
    SaveGitFolder(id, folder, Path, Remote, RemoteBranch) { find(id).GitFolders[folder] = { Path, Remote, LocalBranch: window.checkout.Branch, RemoteBranch }; },
    SetModelReview(allowed) { window.review = { Allowed: allowed }; },
    CancelAgentHandoff() { work.handoffs = []; },
    RequestAgentWork() { return 'new-job'; },
    ReplyAgentWork() {},
    SetSessionSettings(_, id, settings) { (window.modelAccounts ??= {})[id] = settings; },
    KeepTaskSolo() { Object.assign(window.cluster.work[0], { decision: 'solo', can_keep_solo: false }); },
    CloseProjectTask(project, id) { Object.assign(work.tasks.find(task => task.id === id), { status: 'completed', can_close: false }); },
    CompleteProjectTask(project, id) { Object.assign(work.tasks.find(task => task.id === id), { status: 'completed', can_complete: false }); },
  };
  window.desktop = async (method, args) => {
    const failure = window.fail[method];
    if (window.hold[method]) await new Promise(resolve => window.hold[method].push(resolve));
    if (failure) throw Object.assign(new Error([failure].flat()[0]), { cause: { code: [failure].flat()[1] } });
    if (reads[method]) return reads[method](...args);
    if (!writes[method]) throw new Error('Unexpected desktop call ' + method);
    window.changes.push([method, ...args]);
    return writes[method](...args);
  };
}

async function openWindow(browser, language) {
  const page = await browser.newPage({ viewport: { width: 1130, height: 800 }, reducedMotion: 'reduce' });
  page.errors = [];
  page.setDefaultTimeout(5500);
  page.on('pageerror', error => page.errors.push(error.message));
  await page.addInitScript(fixtures, language);
  await page.route('**/*', async route => {
    const url = new URL(route.request().url());
    if (url.origin !== 'https://example.test') return route.abort();
    if (url.pathname === '/wails/runtime.js') return route.fulfill({ contentType: 'text/javascript', body: runtime });
    const file = url.pathname === '/' ? 'index.html' : path.basename(url.pathname);
    return route.fulfill({ path: path.join(__dirname, '../frontend', file) });
  });
  await page.goto('https://example.test/');
  await page.waitForSelector('#home-project-a');
  page.focused = selector => page.waitForFunction(query => document.activeElement?.matches(query), selector);
  page.changed = count => page.waitForFunction(length => window.changes.length === length, count);
  // Whether an element is on screen from its top to its end and nothing covers it.
  page.inView = selector => page.evaluate(query => {
    const node = document.querySelector(query);
    const { x, y, width, height } = node.getBoundingClientRect();
    return [2, height - 2].every(place => document.elementFromPoint(x + width / 2, y + place) === node);
  }, selector);
  page.snap = async name => {
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${language} ${name} is too wide`);
    if (process.env.UI_SCREENSHOTS) {
      await page.screenshot({ path: path.join(process.env.UI_SCREENSHOTS, language + '-' + name + '.png') });
    }
  };
  return page;
}

const flows = {
  async 'recover from malformed local display preferences'(page) {
    await page.evaluate(() => {
      localStorage.setItem('zoom', '1.5');
      localStorage.setItem('seen-changes/b', '{}');
    });
    await page.reload();
    await page.waitForSelector('#home-project-b');
    await page.keyboard.press('Control+=');
    assert.equal(await page.evaluate(() => window.zoom), 1.1);
    await page.evaluate(() => {
      window.recent = [{ FolderID: 'b0', Folder: 'Artwork', Path: 'example.txt', Time: new Date().toISOString(), DeviceID: 'NOTEBOOK' }];
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await page.click('#home-project-b');
    await page.waitForSelector('#recent-changes button');
    assert.equal(await page.locator('.new-change').count(), 0);
  },

  async 'release the control after a refresh fails'(page) {
    const result = await page.evaluate(async () => {
      const { createOperations } = await import('/operations.js');
      const button = document.getElementById('create-project');
      const errors = [];
      let calls = 0;
      const ops = createOperations({
        selected: () => '', clearNotice() {}, report: error => errors.push(error.message),
        refresh: async () => { if (calls === 1) throw new Error('refresh failed'); },
      });
      for (let i = 0; i < 2; i++) await ops.perform(button, () => { calls++; });
      return { calls, errors, busy: button.hasAttribute('aria-busy') };
    });
    assert.deepEqual(result, { calls: 2, errors: ['refresh failed'], busy: false });
  },

  async 'keep a new draft while a project starts'(page) {
    await page.click('#show-create');
    await page.fill('#name', 'First project');
    await page.click('#choose-folder');
    await page.fill('#new-folder-name', 'Drafts');
    await page.keyboard.press('Enter');
    await page.evaluate(() => { window.hold.CreateProjectWithFolders = []; });
    await page.click('#create-project:not([aria-disabled])');
    await page.waitForFunction(() => window.hold.CreateProjectWithFolders.length === 1);
    await page.fill('#name', 'Second project');
    await page.evaluate(() => window.release('CreateProjectWithFolders'));
    await page.waitForSelector('#create-project:not([aria-disabled])', { state: 'attached' });
    assert.equal(await page.inputValue('#name'), 'Second project');
    assert.ok(await page.isVisible('#create-panel'));
    assert.equal(await page.locator('#selected-folders > li').count(), 1);
    assert.equal(await page.evaluate(() => window.changes[0][2]), 'First project');
  },

  async 'keep edits made at the same time distinct'(page) {
    await page.evaluate(() => {
      const file = { FolderID: 'b0', Folder: 'Artwork', Path: 'notes.md', AuthorVerified: true, Time: new Date().toISOString() };
      const original = { ...file, Comparison: 'baseline', After: 'first' };
      const next = { ...file, Comparison: 'text', Before: 'first', After: 'second' };
      window.versions = { Versions: [next, original] };
      window.activity = { Contributors: [{ DeviceID: 'NOTEBOOK', Name: 'Notebook', Files: [next] }] };
    });
    await page.click('#home-project-b');
    await page.click('#show-project-activity');
    await page.click('#activity-devices .activity-files button');
    await page.waitForSelector('#activity-history-diff .diff-line');
    const select = '#activity-history-version';
    const labels = await page.locator(select + ' option').allTextContents();
    assert.equal(new Set(labels).size, 2);
    await page.selectOption(select, { index: 1 });
    await page.waitForSelector('#activity-history-diff pre');
    await page.click('#refresh-activity-history');
    await page.waitForSelector('#activity-history-diff pre');
    assert.equal(await page.$eval(select, s => s.selectedIndex), 1);
    await page.snap('history-same-time');
  },

  async 'read the conflict marker from the file name'(page) {
    await page.evaluate(() => {
      const path = '/archive.sync-conflict-20260101-123400-AAAAAAA/report';
      window.catalog.FileConflicts.b = [{
        Original: path + '.md', Copies: [path + '.sync-conflict-20260202-120000-NOTEBOO.md'],
      }];
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await page.click('#project-needs [data-id="conflicts/b"] button');
    await page.waitForFunction(() => document.querySelector('.conflict-reason')?.textContent.includes('Notebook'));
    await page.click('#file-conflict-list [data-action="compare"]');
    await page.waitForSelector('#conflict-detail-content .diff-line');
    assert.deepEqual(await page.locator('#conflict-detail-files strong').evaluateAll(nodes => nodes.map(n => n.dataset.kind)), ['original', 'copy']);
  },

  async 'retry an unsaved input report before a restart'(page) {
    await page.click('#show-join');
    await page.evaluate(() => { window.fail.SetUnsavedInput = 'not delivered'; });
    await page.fill('#code', 'draft');
    await page.waitForFunction(() => document.getElementById('join-notice').textContent === 'not delivered');
    await page.evaluate(() => { delete window.fail.SetUnsavedInput; });
    await page.waitForFunction(() => window.unsaved === true);
  },

  async 'follow a delegation tree and configure local accounts'(page) {
    await page.evaluate(() => {
      const at = new Date().toISOString();
      const lead = { tool: 'Codex', account_alias: 'lead' };
      const ui = { tool: 'Claude', account_alias: 'ux' };
      const test = { tool: 'Antigravity', account_alias: 'qa' };
      const copy = { tool: 'Codex', account_alias: 'docs' };
      const base = { updated_at: at, folder_id: 'a0', state: 'working' };
      const root = { ...base, kind: 'task', title: 'Improve keyboard navigation', id: 't1', profile: lead, agent: 'Codex', device: 'Main PC', decision: 'parallel', can_keep_solo: true, revision: 4 };
      const link = { root_id: root.id, root_title: root.title, parent_id: root.id, ref: 'layout', depth: 1, reason: 'parallel' };
      const one = { ...base, id: 'h1', kind: 'handoff', title: 'Review keyboard focus', profile: lead, agent: 'Codex', device: 'Main PC',
        worker_agent: 'Claude', worker_profile: ui, worker_device: 'Studio PC', service: 'agent.session', local: true,
        session: link, code: 'working.helper' };
      const child = { ...one, id: 'child', local: false, title: 'Verify narrow layouts', profile: ui, agent: 'Claude', device: 'Studio PC',
        worker_agent: 'Antigravity', worker_profile: test, worker_device: 'Notebook', code: 'working.agent',
        session: { ...link, depth: 2, parent_id: one.id, ref: 'specialist', reason: 'helper' } };
      const two = { ...one, id: 'h2', title: 'Write shortcut guide', worker_agent: 'Codex', worker_profile: copy, state: 'completed', code: '',
        session: { ...link, ref: 'copy' }, output: 'handoffs/example/keys.md', delivered: true };
      const seat = { status: 'ready', slots: 2, running: 1, remaining: 8, daily_limit: 10 };
      const worker = { id: 'acbd1234', updated_at: at, folder_id: 'a0', profile: ui, agent: 'Claude', device_id: 'STUDIO1-PC', device: 'Studio PC',
        service: 'agent.session', readiness: 'ready', tags: ['ui', 'review'], seat: { ...seat, gpu: { idle_percent: 75, free_mib: 8192, sampled_at: at } },
        resources: { cpu_idle_percent: 68, available_memory_mib: 18432, sampled_at: at } };
      window.cluster = { checked_at: at, connections_known: true, sessions: [child, one, two], work: [root, one, child],
        session_policies: [{ folder_id: 'a0', auto: true, max_sessions: 3, helpers: true }],
        workers: [worker, { ...worker, profile: copy, tags: ['docs'], agent: 'Codex', id: 'babefeed', seat: { ...seat, running: 0 } },
          { ...worker, profile: test, agent: 'Antigravity', id: 'd6ad274a', device: 'Notebook', device_id: 'MOBILE1-PC',
            tags: ['qa'], readiness: 'busy', seat: { ...seat, slots: 1, status: 'busy' } }] };
    });
    await page.click('#home-project-a');
    await page.click('#show-cluster');
    await page.waitForSelector('#cluster-work [data-depth="2"]');
    const ids = () => page.locator('#cluster-work > li').evaluateAll(rows => rows.map(r => r.dataset.id));
    assert.deepEqual(await ids(), ['t1', 'h1', 'child', 'h2']);
    assert.equal(await page.textContent('#cluster-filters label:has([value="tree"]) strong'), '3');
    assert.match(await page.textContent('#cluster-devices'), /8\/10/);
    assert.match(await page.textContent('#cluster-devices'), /75%/);
    assert.equal(await page.locator('#cluster-work [data-action="stop"]:visible').count(), 1);
    await page.snap('sessions');
    await page.fill('#cluster-search', 'narrow');
    assert.deepEqual(await ids(), ['t1', 'h1', 'child', 'h2']);
    await page.fill('#cluster-search', '');
    await page.click('#cluster-settings');
    await page.waitForSelector('#session-options:enabled');
    assert.equal(await page.isChecked('#session-auto'), false);
    assert.equal(await page.isEnabled('#session-limit'), false);
    await page.check('#session-auto');
    await page.check('#session-helpers');
    await page.click('#session-add');
    const account = '#session-accounts li:first-child';
    await page.fill(account + ' [name="alias"]', 'review');
    await page.fill(account + ' [name="tags"]', 'ui, code');
    await page.check(account + ' [name="enabled"]');
    await page.snap('session-settings');
    await page.click('#session-save');
    await page.click('#confirm-dialog [value="cancel"]');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    await page.click('#session-save');
    await page.click('#confirm-dialog [value="confirm"]');
    await page.changed(1);
    const [action, project, folder, settings] = await page.evaluate(() => window.changes[0]);
    assert.deepEqual([action, project, folder, settings.auto, settings.limit, settings.helpers], ['SetSessionSettings', 'a', 'a0', true, 3, true]);
    assert.deepEqual(settings.accounts[0], { provider: 'codex', alias: 'review', home: '', enabled: true, tags: ['ui', 'code'], slots: 1, daily_limit: 10, timeout_seconds: 600 });
    await page.click('#cluster-settings');
    await page.waitForSelector(account);
    await page.selectOption(account + ' [name="provider"]', 'antigravity');
    assert.ok(await page.isDisabled(account + ' [name="home"]'));
    await page.setViewportSize({ width: 320, height: 256 });
    await page.snap('session-settings-small');
    assert.ok(await page.evaluate(() => document.getElementById('session-settings').scrollWidth <= document.getElementById('session-settings').clientWidth));
    await page.keyboard.press('Escape');
    await page.snap('session-tree-small');
    await page.setViewportSize({ width: 1130, height: 800 });
    await page.click('#cluster-work [data-action="stop"]:visible');
    await page.click('#confirm-dialog [value="confirm"]');
    await page.changed(2);
    assert.deepEqual(await page.evaluate(() => window.changes[1]), ['CancelAgentHandoff', 'a', 'a0', 'h1']);
    await page.click('#cluster-work [data-action="solo"]:visible');
    await page.click('#confirm-dialog [value="confirm"]');
    await page.changed(3);
    assert.deepEqual(await page.evaluate(() => window.changes[2]), ['KeepTaskSolo', 'a', 'a0', 't1', 4]);
    assert.equal(await page.locator('#cluster-work [data-action="solo"]:visible').count(), 0);
  },

  async 'coordinate agents across PCs and accounts'(page) {
    await page.evaluate(() => {
      const at = minutes => new Date(Date.now() - minutes * 60000).toISOString();
      const profile = (tool, account_alias) => ({ tool, account_alias });
      const editor = profile('Codex', 'product');
      const atlas = profile('Claude', 'atlas');
      const studio = { device: 'Studio PC', device_id: 'STUDIO-PC', folder_id: 'a0', updated_at: at(1), readiness: 'ready' };
      window.cluster = {
        checked_at: at(0), connections_known: true,
        workers: [
          { ...studio, id: '11223344' + 'a'.repeat(24), agent: 'Claude', profile: atlas, capabilities: 'UI review · accessibility', tags: ['web', 'qa'] },
          { ...studio, id: '55667788' + 'b'.repeat(24), agent: 'Claude', profile: profile('Claude', 'draft'), readiness: 'busy', pending_jobs: 1, capabilities: 'Documentation' },
          { ...studio, id: 'aabbccdd' + 'c'.repeat(24), agent: 'wasi', service: 'compute.wasi', capabilities: 'WASI Preview 1',
            resources: { sampled_at: at(1), cpu_idle_percent: 76, available_memory_mib: 1024 }, short_of: ['memory'] },
          { ...studio, id: '22334455' + 'd'.repeat(24), device: 'Notebook', device_id: 'NOTEBOOK', folder_id: 'a1', agent: 'Codex', profile: editor, readiness: 'disconnected', capabilities: 'Build tests' },
        ],
        work: [
          { id: 'h1', kind: 'handoff', title: 'Check the navigation', device: 'My PC', agent: 'Codex', profile: editor, worker_device: 'Studio PC', worker_agent: 'Claude',
            worker_profile: profile('Claude', 'draft'), state: 'issue', action: 'reply_handoff', revision: 3, reply_revision: 1, note: 'Include the mobile layout?', updated_at: at(2), folder_id: 'a0' },
          { id: 't1', kind: 'task', title: 'Polish the texts', agent: 'Codex', profile: editor, device: 'My PC', note: 'Updated the workspace labels.', next_step: 'Check the small window.', state: 'working', updated_at: at(4), folder_id: 'a0' },
          { id: 't2', kind: 'task', title: 'Sort the icons', agent: 'Antigravity', profile: profile('Antigravity', 'design'), device: 'Notebook', state: 'unconfirmed', updated_at: at(1600), folder_id: 'a1' },
        ],
      };
    });
    await page.click('#home-project-a');
    await page.click('#show-cluster');
    await page.waitForSelector('#cluster-work > li');
    const counts = () => page.locator('#cluster-filters label:not(:has([value="tree"])) strong').allTextContents();
    assert.deepEqual(await counts(), ['3', '1', '1', '1']);
    assert.equal(await page.locator('#cluster-devices > li').count(), 2);
    assert.match(await page.textContent('#cluster-devices'), /76%/);
    assert.equal(await page.locator('#cluster-devices [data-low="true"]').count(), 1);
    assert.match(await page.textContent('#cluster-work'), /product.*→.*draft/);
    await page.snap('cluster');
    await page.click('#cluster-devices .cluster-services:not([hidden]) summary');
    assert.ok(await page.isVisible('#cluster-devices .cluster-services [data-action="copy"]'));
    assert.equal(await page.locator('#cluster-devices .cluster-services [data-action="assign"]:visible').count(), 0);
    await page.click('#cluster-copy-guide');
    await page.waitForFunction(() => window.clipboard?.includes('wait_for_work'));
    await page.fill('#cluster-search', 'Claude atlas');
    assert.deepEqual(await counts(), ['0', '0', '0', '1']);
    await page.click('#cluster-devices [data-action="copy"]');
    await page.waitForFunction(() => window.clipboard === window.cluster.workers[0].id);
    await page.fill('#cluster-search', '');
    await page.selectOption('#cluster-folder', 'a1');
    assert.deepEqual(await counts(), ['1', '0', '0', '0']);
    await page.selectOption('#cluster-folder', '');
    await page.click('#cluster-filters label:has([value="ready"])');
    assert.equal(await page.locator('#cluster-devices [data-action="assign"]:visible').count(), 1);
    await page.click('#cluster-devices [data-action="assign"]:visible');
    assert.ok(await page.isVisible('#assignment-warning'));
    await page.fill('#assignment-title', 'Check the sidebar');
    await page.fill('#assignment-note', 'Review keyboard navigation.');
    await page.fill('#assignment-inputs', 'src/sidebar.js\n docs/keys.md ');
    await page.fill('#assignment-outputs', 'review/results.md');
    await page.snap('cluster-assign');
    await page.fill('#assignment-note', '테스트'.repeat(512));
    await page.click('#assignment-send');
    await page.waitForSelector('#assignment-dialog .notice:visible');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    await page.fill('#assignment-note', 'Review keyboard navigation.');
    await page.evaluate(() => { window.fail.RequestAgentWork = 'No longer ready'; });
    await page.click('#assignment-send');
    await page.waitForSelector('#assignment-dialog .notice:visible');
    assert.equal(await page.inputValue('#assignment-title'), 'Check the sidebar');
    await page.evaluate(() => { delete window.fail.RequestAgentWork; });
    await page.click('#assignment-send:not([aria-disabled])');
    await page.changed(1);
    const [action, project, folder, request] = await page.evaluate(() => window.changes[0]);
    assert.deepEqual([action, project, folder, request.worker_id], ['RequestAgentWork', 'a', 'a0', '11223344' + 'a'.repeat(24)]);
    assert.deepEqual(request.input_paths, ['src/sidebar.js', 'docs/keys.md']);
    assert.deepEqual(request.output_paths, ['review/results.md']);
    assert.match(request.request_key, /^[0-9a-f]{32}$/);
    await page.click('#cluster-filters label:has([value="action"])');
    await page.click('#cluster-work [data-action="reply"]');
    assert.ok(await page.isHidden('#assignment-warning'));
    await page.fill('#assignment-note', 'Yes');
    await page.click('#assignment-send:not([aria-disabled])');
    await page.changed(2);
    assert.deepEqual(await page.evaluate(() => window.changes[1]), ['ReplyAgentWork', 'a', 'a0', 'h1', 3, 1, 'Yes']);
    await page.click('#cluster-work [data-id="t1"] button.cluster-open');
    await page.waitForSelector('#project-task-list [data-id="t1"] details[open]');
    await page.keyboard.press('Escape');
    await page.setViewportSize({ width: 620, height: 460 });
    await page.snap('cluster-small');
    await page.setViewportSize({ width: 320, height: 256 });
    assert.ok(await page.evaluate(() => {
      const area = document.querySelector('#cluster-dialog .dialog-body');
      return area.scrollWidth <= area.clientWidth;
    }));
    await page.evaluate(() => { window.fail.ProjectCluster = 'Unavailable'; });
    await page.waitForSelector('#cluster-message[data-error="true"]', { timeout: 9500 });
    assert.deepEqual(await counts(), ['3', '1', '1', '0']);
    assert.equal(await page.locator('#cluster-devices [data-action="assign"]:visible').count(), 0);
  },

  async 'find a project and answer a request'(page) {
    await page.snap('home');
    await page.fill('#home-query', 'design artwork');
    assert.equal(await page.locator('#home-projects > li').count(), 1);
    await page.fill('#home-query', '');
    // Home, its button and the tray count the same: a request, three errors, a
    // conflict and the work of the two projects that run.
    await page.waitForSelector('#project-needs [data-id="work/b"]');
    assert.equal(await page.textContent('#needs-count'), '7');
    await page.waitForFunction(() => window.tray === document.getElementById('home-title').textContent);
    assert.match(await page.textContent('#home-title'), /7/);
    await page.click('#project-needs [data-id="conflicts/b"] button');
    // A screen reader hears nothing from outside a dialog, so what is spoken moves into it.
    const spokenIn = parent => page.waitForFunction(query => document.querySelector(query + ' > #announcements')?.checkVisibility(), parent);
    await spokenIn('#file-conflicts-dialog');
    assert.deepEqual(await page.locator('#file-conflict-list :is(.conflict-name, .path)').allTextContents(), ['draft.md', 'C:\\projects\\Artwork']);
    // Folders that differ only in the middle can be told apart.
    await page.evaluate(() => {
      const button = app => `C:\\projects\\Artwork\\${app}\\src\\components\\Button`;
      window.catalog.FileConflicts.b.push(...['admin', 'shop'].map(app =>
        ({ Original: button(app) + '.tsx', Copies: [button(app) + '.sync-conflict-20261222-101500-NOTEBOO.tsx'], Missing: app === 'shop' || undefined })));
    });
    await page.waitForFunction(() => document.querySelectorAll('#file-conflict-list > li').length === 3);
    assert.equal(new Set(await page.locator('#file-conflict-list .record > .record-main > .path').allTextContents()).size, 3);
    // A copy without its original can hold the only version. Nobody is told that
    // an original exists, or led to one.
    const actions = item => page.locator('#file-conflict-list > li').nth(item).locator('button:visible')
      .evaluateAll(buttons => buttons.map(button => button.dataset.action));
    assert.deepEqual([await actions(1), await actions(2)], [['original', 'compare', 'copy', 'show'], ['copy', 'show']]);
    const alone = await page.evaluate(() => import('/i18n.js').then(({ t }) => t('conflictReasonMissing')));
    assert.deepEqual(await page.locator('.conflict-reason').evaluateAll((lines, text) => lines.map(line => line.textContent === text), alone), [false, false, true]);
    // The other two still need the advice to merge and delete their copies.
    assert.ok(await page.isVisible('#file-conflicts-help'));
    await page.snap('conflicts');
    // Without any original, this advice is gone too.
    await page.evaluate(() => {
      const conflicts = window.catalog.FileConflicts.b;
      conflicts.length = 1;
      conflicts[0].Missing = true;
    });
    await page.waitForSelector('#file-conflicts-help', { state: 'hidden' });
    await page.evaluate(() => { delete window.catalog.FileConflicts.b[0].Missing; });
    await page.waitForSelector('#file-conflicts-help');
    assert.equal(await page.locator('#file-conflict-list > li').count(), 1);
    // The name of the copy says whose version took its place.
    await page.waitForFunction(() => document.querySelector('.conflict-reason').textContent.includes('Notebook'));
    await page.click('#file-conflict-list [data-action="compare"]');
    await page.waitForSelector('#conflict-detail-content .diff-line');
    await page.snap('conflict');
    await page.keyboard.press('Escape');
    await page.click('#file-conflict-list [data-action="show"]');
    await page.changed(1);
    assert.match(await page.evaluate(() => window.changes.pop()[2]), /sync-conflict/);
    await page.keyboard.press('Escape');
    // Back on the page it takes no room there.
    await spokenIn('body');
    await page.evaluate(() => { window.catalog.Requests.push({ Kind: 'ssh', ProjectID: 'a', DeviceID: 'STUDIO-PC', Name: 'Studio PC' }); });
    await page.waitForFunction(() => document.getElementById('announcements').textContent.includes('Studio PC'));
    assert.ok(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight));
    await page.evaluate(() => { window.catalog.Requests.pop(); });
    await page.waitForSelector('#requests [data-id^="ssh/"]', { state: 'detached' });
    // The review leads to the request itself, ready for the code.
    await page.click('#show-settings');
    await page.click('#requests button');
    await page.waitForSelector('#pending');
    await page.focused('#host-approval-code');
    await page.click('#approve');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    await page.fill('#host-approval-code', '42');
    await page.click('#approve');
    await page.waitForSelector('#pending', { state: 'hidden' });
    await page.waitForSelector('#requests button', { state: 'detached' });
    assert.deepEqual(await page.evaluate(() => window.changes), [['ApproveGuestWithCode', 'a', 'NEW-PC', '42']]);
    assert.notEqual(await page.evaluate(() => document.activeElement.tagName), 'BODY');
    // Each request is spoken once, however many places have shown it.
    assert.equal((await page.evaluate(() => window.spoken)).filter(text => text.includes('New PC')).length, 1);
    // The last copy is deleted while its list is open. The keyboard goes on from
    // the page, because the button that opened the list is gone.
    await page.click('#show-welcome');
    await page.click('#project-needs [data-id="conflicts/b"] button');
    await page.evaluate(() => { window.catalog.FileConflicts = {}; });
    await page.waitForSelector('#project-needs [data-id="conflicts/b"]', { state: 'detached' });
    await page.keyboard.press('Escape');
    await page.focused('#home-title');
  },

  async 'notice a request while the page is scrolled'(page) {
    const request = '[data-id="join/a/NEW-PC"]';
    const last = '#home-projects > li:last-child';
    const scroll = top => page.evaluate(value => { document.getElementById('main').scrollTop = value; }, top);
    const scrolled = () => page.evaluate(() => document.getElementById('main').scrollTop);
    const place = query => page.evaluate(rows => document.querySelector(rows).getBoundingClientRect().top, query);
    const repaint = async name => {
      await page.evaluate(value => { window.catalog.Requests[0].Name = value; }, name);
      await page.waitForFunction(value => document.getElementById('requests').textContent.includes(value), name);
    };
    // The strip goes with the page and not later, under the pointer.
    const heightAtTheTop = part => page.evaluate(id => new Promise(done => {
      document.getElementById('main').scrollTop = 0;
      requestAnimationFrame(() => setTimeout(() => done(document.getElementById(id).offsetHeight)));
    }), part);
    // It does not come with the page: a held scroll bar would take the page back,
    // the strip would go, and so on.
    const flicker = () => page.evaluate(async () => {
      const [main, strip] = ['main', 'strip'].map(id => document.getElementById(id));
      let times = 0;
      for (let i = 0; i < 20; i++) {
        main.scrollTop = i % 2 ? 0 : 400;
        await new Promise(done => requestAnimationFrame(() => setTimeout(done)));
        times += strip.offsetHeight > 0;
      }
      return times;
    });
    // The settings cover the page and leave it where it was.
    const lookAtSettings = async () => {
      const [top, row] = [await scrolled(), await place(request)];
      await page.click('#show-settings');
      await page.waitForSelector('#strip ' + request);
      await page.click('#close-settings');
      assert.equal(await scrolled(), top);
      return row;
    };
    // Not every web view keeps what somebody reads in its place.
    await page.addStyleTag({ content: '#main { overflow-anchor: none; }' });
    // The page of the project shows the request itself, unless somebody reads on
    // below. This also holds for a request that the strip only counts.
    await page.evaluate(() => {
      const [first] = window.catalog.Requests;
      window.catalog.Requests = [...['b', 'c'].map(ProjectID => ({ ...first, ProjectID, Kind: 'ssh' })), first];
    });
    await page.click('#home-project-a');
    await page.waitForSelector('#project');
    await scroll(100000);
    await page.waitForSelector('#more-requests');
    assert.equal(await heightAtTheTop('more-requests'), 0);
    await page.evaluate(() => window.catalog.Requests.splice(0, 2));
    await page.setViewportSize({ width: 744, height: 508 });
    await scroll(100000);
    await page.waitForSelector('#strip ' + request);
    assert.equal(await heightAtTheTop('strip'), 0);
    await scroll(100000);
    await page.waitForSelector('#strip ' + request);
    await page.click('#strip button');
    await page.focused('#host-approval-code');
    assert.ok(await page.isHidden('#strip ' + request));
    await lookAtSettings();
    assert.ok(await page.isHidden('#strip ' + request));
    // On Home the requests keep their place, and one line tells of those above the view.
    await page.click('#show-welcome');
    await page.evaluate(() => {
      const [first] = window.catalog.Requests;
      window.catalog.Requests = [first, ...['PC-2', 'PC-3', 'PC-4'].map(id => ({ ...first, DeviceID: id }))];
    });
    await page.waitForSelector('#home-needs [data-id="join/a/PC-4"]');
    for (const [top, told] of [[60, false], [120, true], [400, true], [60, false], [400, true]]) {
      await scroll(top);
      const row = await place(last);
      for (const name of ['first', 'second']) await repaint(name + top);
      assert.equal(await page.isVisible('#more-requests'), told, 'at ' + top);
      assert.equal(await place(last), row);
    }
    assert.match(await page.textContent('#more-requests'), /4/);
    await page.focus('#more-requests button');
    assert.equal(await heightAtTheTop('strip'), 0);
    await page.focused('#home-title');
    const times = await flicker();
    assert.ok(times < 5, 'the strip came ' + times + ' times');
    await scroll(400);
    await page.waitForSelector('#more-requests');
    const shown = await lookAtSettings();
    assert.equal(await place(request), shown);
    // What comes in above the view moves nothing below it.
    const row = await place(last);
    await page.evaluate(() => {
      window.nearby.Invitations = [{ ID: 'offer', Sender: 'Office PC', SenderID: 'office', Project: 'Campaign', Expires: Date.now() / 1000 + 600 }];
    });
    await page.waitForFunction(() => document.querySelector('#more-requests').textContent.includes('5'));
    assert.equal(await place(last), row);
    await page.click('#more-requests button');
    await page.focused('#home-title');
    assert.equal(await scrolled(), 0);
    assert.ok(await page.isHidden('#more-requests'));
    // So does a request above one that is still partly in view.
    await page.evaluate(() => {
      window.nearby.Invitations = [];
      window.catalog.Requests.splice(1);
    });
    await page.waitForSelector('#requests li + li', { state: 'detached' });
    await page.waitForSelector('#invitations li', { state: 'detached' });
    await scroll(80);
    await repaint('alone');
    assert.ok(await page.isHidden('#more-requests'));
    await page.evaluate(() => { window.catalog.Requests.unshift({ ...window.catalog.Requests[0], DeviceID: 'PC-5' }); });
    await page.waitForSelector('#more-requests');
  },

  async 'approve a PC by its device ID'(page) {
    await page.evaluate(() => {
      window.sessions.a = { Pending: { Name: 'New PC', DeviceID: 'ABCDEF2-GHIJKL3', Address: '192.0.2.44' } };
    });
    await page.click('#requests button');
    await page.focused('#host-approval-code');
    // A wrong ID stays in the field, selected for the next attempt. Only then the
    // field has a problem to be described by.
    const described = () => page.getAttribute('#host-approval-code', 'aria-describedby');
    assert.equal(await described(), null);
    await page.keyboard.type('ABCDEFG');
    await page.keyboard.press('Enter');
    await page.waitForSelector('#host-approval-error');
    assert.equal(await described(), 'host-approval-error');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    // Input methods can write wide letters.
    await page.keyboard.type('ａｂｃｄｅｆ２');
    await page.waitForSelector('#host-approval-error', { state: 'hidden' });
    assert.equal(await described(), null);
    await page.keyboard.press('Enter');
    await page.changed(1);
    assert.deepEqual(await page.evaluate(() => window.changes), [['DecideGuest', 'a', 'ABCDEF2-GHIJKL3', true]]);
    await page.waitForSelector('#pending', { state: 'hidden' });
  },

  async 'accept an invitation'(page) {
    await page.evaluate(() => {
      const offer = { Sender: 'Office PC', SenderID: 'office', Project: 'Campaign', Expires: Date.now() / 1000 + 600 };
      window.nearby.Invitations = [{ ID: 'withdrawn', ...offer, Ended: 'withdrawn' }, { ID: 'offer', ...offer }];
    });
    // One that has ended can only be closed, does not count and comes last.
    await page.waitForSelector('#home-needs [data-id="withdrawn"]');
    assert.deepEqual(await page.locator('#invitations > li').evaluateAll(rows => rows.map(row => row.dataset.id)), ['offer', 'withdrawn']);
    assert.equal(await page.locator('#home-needs [data-id="withdrawn"] button:visible').count(), 1);
    assert.equal(await page.textContent('#needs-count'), '8');
    await page.click('#show-create');
    // It waits above every page and changes nothing before its effects were seen.
    await page.click('#strip [data-id="offer"] button');
    await page.waitForSelector('#confirm-dialog[open]');
    await page.focused('#confirm-dialog .secondary');
    await page.snap('accept');
    await page.keyboard.press('Escape');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    await page.click('#strip [data-id="offer"] button');
    await page.click('#confirm-dialog [value="confirm"]');
    // The person at the other PC types what stands here.
    await page.waitForSelector('#guest-approval');
    assert.equal(await page.textContent('#guest-approval-code'), '42');
    assert.ok(await page.isVisible('#waiting-device'));
    assert.equal(await page.textContent('#project-name'), 'Campaign');
    assert.deepEqual(await page.evaluate(() => window.changes), [['RespondDirectInvitation', 'offer', true, '']]);
    await page.waitForSelector('#strip [data-id="offer"]', { state: 'detached' });
    // After the approval the project takes the place of the request.
    const spoken = await page.evaluate(() => window.spoken.length);
    await page.focus('#cancel-join');
    await page.evaluate(() => {
      const { catalog, sessions } = window;
      catalog.Projects.push({ ...catalog.Projects[0], ID: 'g', Role: 'guest' });
      catalog.Joins = [];
      catalog.States.g = 'current';
      delete sessions.g;
    });
    await page.waitForSelector('#project');
    await page.focused('#project-name');
    assert.equal(await page.evaluate(() => window.spoken.length), spoken + 1);
  },

  async 'start what ran before'(page) {
    // Versions up to 1.0.13 kept no record of it, so an update offers what is stopped.
    await page.evaluate(() => localStorage.removeItem('running-projects'));
    await page.reload();
    await page.waitForSelector('#project-needs [data-id="stopped"]');
    await page.evaluate(() => localStorage.setItem('running-projects', '["b","d"]'));
    await page.reload();
    await page.click('#project-needs [data-id="stopped"] button');
    await page.changed(1);
    assert.deepEqual(await page.evaluate(() => window.changes), [['OpenProject', 'd', '']]);
    await page.waitForSelector('#project-needs [data-id="stopped"]', { state: 'detached' });
    // A start that is under way cannot be left out any more.
    await page.evaluate(() => {
      localStorage.setItem('running-projects', '["d"]');
      delete window.catalog.States.d;
    });
    await page.reload();
    await page.evaluate(() => { window.hold.OpenProject = []; });
    await page.click('#project-needs [data-id="stopped"] button');
    await page.waitForFunction(() => window.hold.OpenProject.length > 0);
    await page.locator('#project-needs [data-id="stopped"] button').last().press('Enter');
    assert.ok(await page.isVisible('#project-needs [data-id="stopped"]'));
    await page.evaluate(() => window.release('OpenProject'));
    await page.waitForSelector('#project-needs [data-id="stopped"]', { state: 'detached' });
    // They can also stay stopped. The keyboard goes on from the title once
    // nothing needs anybody any more.
    await page.evaluate(() => localStorage.setItem('running-projects', '["d"]'));
    await page.reload();
    await page.waitForSelector('#project-needs [data-id="stopped"]');
    await page.evaluate(() => {
      Object.assign(window.catalog, { States: {}, Requests: [], Joins: [], Unreadable: [], FileConflicts: {} });
    });
    await page.waitForFunction(() => document.querySelectorAll('#project-needs > li').length === 1);
    await page.locator('#project-needs button').last().press('Enter');
    await page.focused('#home-title');
  },

  async 'work summaries start in small groups and forget removed projects'(page) {
    const result = await page.evaluate(async () => {
      const { createProjectNow } = await import('/project-now.js');
      const ids = Array.from({ length: 12 }, (_, i) => 'fixture-' + i);
      const actual = window.desktop;
      const started = [];
      let active = 0, peak = 0;
      let resume;
      const gate = new Promise(resolve => { resume = resolve; });
      window.desktop = async (method, args) => {
        if (method !== 'ProjectWork' || !ids.includes(args[0])) return actual(method, args);
        started.push(args[0]);
        peak = Math.max(peak, ++active);
        await gate;
        active--;
        return { tasks: [], handoffs: [], finished: 0 };
      };
      const readings = createProjectNow({ getProject: () => ({}), getRunning: () => ids, onChange() {} });
      try {
        const all = readings.loadAllWork();
        const initial = started.length;
        readings.retain(ids.slice(1, -1)); // An in-flight project and a queued one disappear.
        resume();
        await all;
        return { initial, peak, started, retained: ids.filter(id => readings.get(id).work) };
      } finally {
        window.desktop = actual;
      }
    });
    assert.equal(result.initial, 3);
    assert.equal(result.peak, 3);
    assert.deepEqual(result.started, Array.from({ length: 11 }, (_, i) => 'fixture-' + i));
    assert.deepEqual(result.retained, result.started.slice(1));
  },

  async 'a late reply does not restart project polling in the tray'(page) {
    await page.click('#home-project-a');
    await page.waitForSelector('#project');
    await page.evaluate(() => { window.hold.Status = []; });
    await page.waitForFunction(() => window.hold.Status.length > 0);
    await page.evaluate(() => {
      const read = window.desktop;
      window.detailReads = [];
      window.desktop = (method, args) => {
        if (['Status', 'RecentChanges', 'UnreceivedChanges'].includes(method)) window.detailReads.push(method);
        return read(method, args);
      };
      Object.defineProperty(document, 'hidden', { configurable: true, value: true });
      document.dispatchEvent(new Event('visibilitychange'));
      window.release('Status');
    });
    await page.waitForTimeout(2200); // Past the normal 1.8 second status interval.
    assert.deepEqual(await page.evaluate(() => window.detailReads), []);
    await page.evaluate(() => {
      delete document.hidden;
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await page.waitForFunction(() => ['Status', 'RecentChanges', 'UnreceivedChanges'].every(method => window.detailReads.includes(method)), null, { timeout: 1500 });
  },

  async 'look again from the tray'(page) {
    const setHidden = hidden => page.evaluate(value => {
      Object.defineProperty(document, 'hidden', { configurable: true, value });
      document.dispatchEvent(new Event('visibilitychange'));
    }, hidden);
    const says = async key => {
      const text = await page.evaluate(async name => (await import('/i18n.js')).t(name), key);
      await page.waitForFunction(start => document.getElementById('sync-about').textContent.startsWith(start), text, { timeout: 9000 });
    };
    const calledFor = method => page.waitForFunction(name => window.hold[name].length > 0, method, { timeout: 1500 });
    // Nothing needs anybody, until an agent asks something while the window is
    // closed. There is no all-clear from before for whoever opens it again, and
    // the counts of one project do not delay the news of the next.
    await page.evaluate(() => {
      const { catalog, nearby, work } = window;
      Object.assign(catalog, {
        Projects: catalog.Projects.filter(({ ID }) => ['a', 'd'].includes(ID)), States: { a: 'current', d: 'current' },
        Requests: [], Joins: [], Unreadable: [], FileConflicts: {}, Reasons: {},
      });
      nearby.Invitations = [];
      window.unsent = { 'STUDIO-PC': 0 };
      window.asked = work.tasks.splice(0, 2);
      work.handoffs = [];
    });
    await setHidden(true);
    await setHidden(false);
    await page.waitForSelector('#home-title[data-state="current"]', { timeout: 1500 });
    // The first search for conflicts can take longer than all other readings.
    await page.evaluate(() => { window.catalog.SearchingConflicts = true; });
    await page.waitForSelector('#home-title[data-state=""]');
    await page.evaluate(() => { delete window.catalog.SearchingConflicts; });
    await page.waitForSelector('#home-title[data-state="current"]');
    await setHidden(true);
    assert.equal(await page.getAttribute('#home-title', 'data-state'), 'current');
    await page.evaluate(() => {
      window.work.tasks.unshift(...window.asked);
      Object.assign(window.hold, { ProjectWork: [], UnreceivedChanges: [] });
    });
    await setHidden(false);
    await calledFor('ProjectWork');
    assert.equal(await page.getAttribute('#home-title', 'data-state'), '');
    await page.evaluate(() => window.release('ProjectWork'));
    await page.waitForSelector('#project-needs [data-id="work/d"]', { timeout: 1000 });
    assert.equal(await page.getAttribute('#home-title', 'data-state'), 'request');
    await page.evaluate(() => window.release('UnreceivedChanges'));
    // The number in the tray stays right for all projects of a closed window.
    await setHidden(true);
    await page.evaluate(() => { window.work.tasks.splice(0, 2); });
    await page.waitForSelector('#home-title[data-state="current"]');
    // After a long count Home leaves the engine alone for a while. The page of the
    // project does not wait for that, because it says what has been exchanged.
    await page.evaluate(() => { window.hold.UnreceivedChanges = []; });
    await setHidden(false);
    await calledFor('UnreceivedChanges');
    await page.waitForTimeout(500);
    await page.evaluate(() => window.release('UnreceivedChanges'));
    await page.click('#home-project-a');
    await says('about-exchanged');
    // Whether a file that was saved since has arrived is not known before the next count.
    // Counts wait from the moment when the page hears of it. One that waited from
    // before would count as long, and the next one would take its time.
    await page.evaluate(() => {
      window.sessions.a = {
        get Sequence() {
          window.hold.UnreceivedChanges = [];
          Object.defineProperty(this, 'Sequence', { value: 2 });
          return 2;
        },
      };
    });
    await says('about-current');
    await page.evaluate(() => window.release('UnreceivedChanges'));
    await says('about-exchanged');
    // A file is saved while the window is closed. Whoever opens it again to see
    // if this PC can be switched off never reads the old answer.
    await setHidden(true);
    await says('about-current');
    await page.evaluate(() => {
      window.unsent = { 'STUDIO-PC': 3 };
      window.hold.UnreceivedChanges = [];
    });
    await setHidden(false);
    await calledFor('UnreceivedChanges');
    await says('about-current');
    await page.evaluate(() => window.release('UnreceivedChanges'));
    await page.waitForSelector('#sync-state[data-state="syncing"]');
    // What was missing somewhere stays missing until it was counted again.
    await page.evaluate(() => {
      window.unsent = { 'STUDIO-PC': 0 };
      window.hold.UnreceivedChanges = [];
    });
    await setHidden(true);
    await setHidden(false);
    await calledFor('UnreceivedChanges');
    await says('about-sending');
    assert.equal(await page.getAttribute('#sync-state', 'data-state'), 'syncing');
    await page.evaluate(() => window.release('UnreceivedChanges'));
    await says('about-exchanged');
  },

  async 'sign in to another PC'(page) {
    const say = keys => page.evaluate(keys => import('/i18n.js').then(({ t }) => keys.map(key => t(key, { name: 'Studio PC' }))), keys);
    const [ask, renew, effect, opened, unchecked, waiting] = await say(['sshRequest', 'sshRenew', 'sshRenewEffect', 'sshOpened', 'sshNotChecked', 'sshWaiting']);
    // Checks the sign-in again. Returns how the request is called, the warning with it and whether the terminal opens.
    const offers = async (login, message) => {
      const [text] = await say([message]);
      await page.evaluate(login => { window.login = login; }, login);
      if (await page.isVisible('#ssh-recheck')) await page.click('#ssh-recheck');
      await page.waitForFunction(text => document.getElementById('ssh-login-check').textContent === text, text);
      return [await page.textContent('#ssh-request'), await page.textContent('#ssh-next'), await page.isVisible('#open-ssh-terminal')];
    };
    const request = async () => {
      await page.click('#ssh-request');
      await page.waitForSelector('#ssh-request', { state: 'hidden' });
    };
    const shown = () => page.locator('#ssh-pairing button:visible, #peer-shell-dialog .dialog-footer button:visible').evaluateAll(buttons => buttons.map(({ id }) => id));
    const shell = '#peers [data-id="a/STUDIO-PC"] [data-action="shell"]';
    // Until the state is known, nothing can replace an approval.
    await page.evaluate(() => {
      const wait = window.setTimeout;
      window.setTimeout = (action, delay, ...values) => wait(action, delay === 4000 ? 50 : delay, ...values);
      window.hold.CheckPeerSSH = [];
    });
    await page.click('#home-project-a');
    await page.click(shell);
    assert.deepEqual(await shown(), []);
    await page.evaluate(() => window.release('CheckPeerSSH'));
    await page.waitForSelector('#ssh-request');
    assert.deepEqual(await offers('pairing_required', 'sshNeedsPair'), [ask, '', false]);
    // A request waits by itself, also while the other PC is away for a moment.
    await page.evaluate(() => { window.fail.CheckPeerSSH = 'away'; });
    await request();
    await page.waitForFunction(() => document.getElementById('ssh-server-check').textContent === 'away');
    assert.deepEqual(await shown(), ['ssh-existing']);
    await page.evaluate(() => { window.fail = {}; });
    await page.waitForFunction(() => document.getElementById('ssh-server-check').textContent !== 'away');
    // A new request ends an approval, also one that cannot be checked now.
    assert.deepEqual(await offers('not_checked', 'sshNotChecked'), [renew, effect, true]);
    await request();
    // Nothing is lost where the approval itself is over. The terminal says more about what is wrong with it.
    for (const [login, message, opens] of [['revoked', 'sshRevoked', false], ['host_key_mismatch', 'sshHostMismatch', true], ['invalid_pairing', 'sshInvalidPair', true]]) {
      assert.deepEqual(await offers(login, message), [ask, '', opens], login);
    }
    assert.match(await page.getAttribute('#open-ssh-terminal', 'class'), /secondary/);
    await request();
    // The check cannot ask for the passphrase of a key. The terminal does, and it shows why a sign-in failed.
    assert.deepEqual(await offers('permission_denied', 'sshDenied'), [renew, effect, true]);
    await page.snap('ssh-sign-in');
    const terminal = async () => {
      await page.click('#open-ssh-terminal');
      await page.waitForFunction(text => document.getElementById('notice').textContent === text, opened);
      assert.ok(await page.isHidden('#peer-shell-dialog'));
    };
    assert.deepEqual(await offers('login_failed', 'sshLoginFailed'), [renew, effect, true]);
    assert.ok(await page.isVisible('#copy-ssh-command'));
    await terminal();
    // The terminal of an approved PC opens without a wait for the next check, which the dialog does not anticipate.
    await page.evaluate(() => { window.hold.CheckPeerSSH = []; });
    await page.click(shell);
    assert.ok(await page.isVisible('#open-ssh-terminal'));
    assert.equal(await page.textContent('#ssh-login-check'), unchecked);
    await page.evaluate(() => window.release('CheckPeerSSH'));
    assert.deepEqual(await offers('authenticated', 'sshAuthenticated'), [renew, effect, true]);
    assert.ok(await page.isHidden('#ssh-client-hint'));
    // Windows installs a missing client first. A copied command would only fail without it.
    assert.deepEqual(await offers('client_missing', 'sshClientMissing'), [renew, effect, true]);
    assert.ok(await page.isVisible('#ssh-client-hint') && await page.isHidden('#copy-ssh-command'));
    await terminal();
    // The next opening says nothing about the client before its own check has answered.
    await page.evaluate(() => { window.hold.CheckPeerSSH = []; });
    await page.click(shell);
    assert.ok(await page.isHidden('#ssh-client-hint') && await page.isVisible('#copy-ssh-command'));
    await page.evaluate(() => window.release('CheckPeerSSH'));
    await page.waitForSelector('#ssh-client-hint');
    // The end of an installation takes no message from somebody who has gone on,
    // and a dialog that was opened again knows of it.
    await page.evaluate(() => { window.hold.SetupSSHClient = []; window.fail.OpenFolder = 'no folder'; });
    await page.click('#open-ssh-terminal');
    await page.waitForFunction(() => window.hold.SetupSSHClient.length);
    await page.keyboard.press('Escape');
    await page.click('#folders [data-id="a/a0"] [data-action="open"]');
    await page.waitForFunction(() => document.getElementById('notice').textContent === 'no folder');
    await page.click(shell);
    await page.waitForSelector('#ssh-client-hint');
    await page.evaluate(() => window.release('SetupSSHClient'));
    await page.waitForSelector('#ssh-client-hint', { state: 'hidden' });
    assert.equal(await page.textContent('#notice'), 'no folder');
    // A request replaces the approval at once, also for somebody who does not wait for a check.
    // It waits for its answer although the other PC goes away before the first one.
    const checks = count => page.waitForFunction(count => window.hold.CheckPeerSSH.length === count, count);
    await page.keyboard.press('Escape');
    await page.evaluate(() => { window.hold.CheckPeerSSH = []; });
    await page.click(shell);
    await checks(1);
    await page.evaluate(() => { window.fail.CheckPeerSSH = 'away'; });
    await page.click('#ssh-request');
    await checks(2);
    await page.evaluate(() => {
      window.release('CheckPeerSSH');
      window.hold.CheckPeerSSH = [];
    });
    await page.waitForFunction(text => document.getElementById('ssh-login-check').textContent === text, waiting);
    await page.keyboard.press('Escape');
    await page.click(shell);
    assert.ok(await page.isHidden('#open-ssh-terminal'));
    await page.evaluate(() => {
      window.fail = {};
      window.release('CheckPeerSSH');
    });
    const opens = keep_open => ['OpenPeerShell', 'a', 'STUDIO-PC', { user: '', port: 22, powershell: true, paired: true, keep_open }];
    assert.deepEqual(await page.evaluate(() => window.changes), [
      ['RequestPeerSSH', 'a', 'STUDIO-PC', false, false],
      ['RequestPeerSSH', 'a', 'STUDIO-PC', false, true], ['RequestPeerSSH', 'a', 'STUDIO-PC', false, true],
      opens(true), ['SetupSSHClient'], opens(false), ['SetupSSHClient'], ['RequestPeerSSH', 'a', 'STUDIO-PC', false, true],
    ]);
  },

  async 'let another PC sign in'(page) {
    const review = async () => {
      await page.evaluate(() => { window.catalog.Requests = [{ Kind: 'ssh', ProjectID: 'a', DeviceID: 'STUDIO-PC', Name: 'Studio PC' }]; });
      await page.click('#requests [data-id="ssh/a/STUDIO-PC"] button');
      await page.waitForSelector('#ssh-approval-dialog[open]');
    };
    const [setUp, pair, next, allowed, ready] = await page.evaluate(() => import('/i18n.js').then(({ t }) => [t('setupSSH'), t('sshApproveExisting'), t('sshReviewKeyNext'), t('sshKeyAllowed'), t('sshServerReady', { port: 22 })]));
    await review();
    // Any member can use the name of another device.
    assert.equal(await page.textContent('#ssh-approval-device'), 'STUDIO-PC');
    assert.ok((await page.textContent('#ssh-approval-check')).includes('Product workspace')); // Its ID is another one in every project.
    assert.ok(await page.isVisible('#ssh-approval-key'));
    // The app never adds a key to an administrator's account. The command for it can fail before the server has run once.
    assert.notEqual(await page.textContent('#ssh-approval-key-label'), allowed);
    assert.ok(await page.isHidden('#ssh-approve'));
    assert.ok(await page.isHidden('#ssh-authorize-command'));
    assert.ok((await page.textContent('#ssh-approval-setup')).includes(next));
    assert.equal(await page.textContent('#ssh-approve-existing'), setUp);
    await page.snap('ssh-server-first');
    await page.setViewportSize({ width: 508, height: 400 }); // The next step comes into view in a small window too.
    await page.click('#ssh-approve-existing');
    await page.waitForFunction(text => document.querySelector('#ssh-approval-dialog .notice').textContent === text, ready);
    assert.ok(await page.inView('#ssh-administrator > p'));
    await page.setViewportSize({ width: 1130, height: 800 });
    await page.click('#copy-ssh-authorize');
    await page.waitForFunction(() => window.clipboard === 'Add-Content example');
    assert.ok(await page.isHidden('#ssh-approval-setup'));
    assert.equal(await page.textContent('#ssh-approve-existing'), pair);
    await page.snap('ssh-approval');
    await page.click('#ssh-approve-existing');
    await page.waitForSelector('#ssh-approval-dialog', { state: 'hidden' });
    assert.deepEqual(await page.evaluate(() => window.changes.splice(0)), [['SetupSSHServer'], ['ApprovePeerSSH', 'a', 'STUDIO-PC', 'request', true]]);
    // Another account needs one approval. Windows can take minutes to install the server, and nothing else waits for it.
    await page.evaluate(() => { Object.assign(window, { server: 0, standard: true }).hold.SetupSSHServer = []; });
    await review();
    assert.ok(await page.isHidden('#ssh-approve-existing'));
    assert.ok(!(await page.textContent('#ssh-approval-setup')).includes(next));
    assert.equal(await page.textContent('#ssh-approval-key-label'), allowed);
    await page.click('#ssh-approve');
    await page.waitForSelector('#ssh-approval-dialog .notice');
    await page.keyboard.press('Escape');
    await page.click('#home-project-b');
    await page.waitForSelector('#project');
    await page.waitForFunction(() => window.hold.SetupSSHServer.length > 0);
    await page.evaluate(() => window.release('SetupSSHServer'));
    await page.changed(2);
    assert.deepEqual(await page.evaluate(() => window.changes), [['SetupSSHServer'], ['ApprovePeerSSH', 'a', 'STUDIO-PC', 'request', false]]);
    await page.waitForSelector('#requests button', { state: 'detached' });
    // The end of a setup takes no message from somebody who has gone on.
    await page.evaluate(() => {
      Object.assign(window, { server: 0, standard: false }).hold.SetupSSHServer = [];
      window.fail.OpenFolder = 'no folder';
    });
    await review();
    await page.click('#ssh-approve-existing');
    await page.waitForFunction(() => window.hold.SetupSSHServer.length);
    await page.keyboard.press('Escape');
    await page.click('#folders [data-id="b/b0"] [data-action="open"]');
    await page.waitForFunction(() => document.getElementById('notice').textContent === 'no folder');
    await page.evaluate(() => window.release('SetupSSHServer'));
    await page.changed(3);
    assert.equal(await page.textContent('#notice'), 'no folder');
  },

  async 'set up what was selected in the installer'(page) {
    // Any program on this PC can pass a selection, so nothing starts without an answer.
    const [viewer, server, ready] = await page.evaluate(() => import('/i18n.js').then(({ t }) => [t('installMoonlight'), t('setupSSH'), t('sshServerReady', { port: 22 })]));
    const asks = title => page.waitForFunction(text => document.querySelector('#confirm-dialog[open] #confirm-title')?.textContent === text, title);
    await page.evaluate(() => {
      window.selected = ['Moonlight', 'OpenSSH'];
      window.emit('remote-setup');
    });
    await asks(viewer);
    await page.keyboard.press('Escape');
    await asks(server);
    await page.snap('installer-selection');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    await page.click('#confirm-dialog [value="confirm"]');
    await page.waitForFunction(text => document.getElementById('ssh-server-status').textContent === text, ready);
    assert.deepEqual(await page.evaluate(() => window.changes), [['SetupSSHServer']]);
    // A failure reaches somebody who has gone on, for each of several setups.
    await page.evaluate(() => {
      Object.assign(window, { selected: ['Moonlight', 'OpenSSH'], hold: { InstallScreenTool: [], SetupSSHServer: [] }, fail: { InstallScreenTool: 'WinGet', SetupSSHServer: 'sshd' } });
      window.emit('remote-setup');
    });
    for (const title of [viewer, server]) {
      await asks(title);
      await page.click('#confirm-dialog [value="confirm"]');
    }
    await page.waitForSelector('#install-moonlight[aria-busy]');
    await page.keyboard.press('Escape');
    await page.click('#home-project-a');
    const told = (text, place = '#notice') => page.waitForFunction(([query, expected]) => document.querySelector(query).textContent === expected, [place, text]);
    await page.evaluate(() => window.release('InstallScreenTool'));
    await page.waitForFunction(() => window.hold.SetupSSHServer.length);
    await told('Moonlight: WinGet');
    await page.evaluate(() => window.release('SetupSSHServer'));
    await told('OpenSSH: sshd\nMoonlight: WinGet');
    // This holds for one that was started in the settings too. There it stands beside the button.
    const setUp = async () => {
      await page.evaluate(() => { window.hold.SetupSSHServer = []; });
      await page.click('#show-settings');
      await page.click('#setup-ssh-server:not([aria-disabled])');
      await page.waitForFunction(() => window.hold.SetupSSHServer.length);
    };
    await setUp();
    await page.evaluate(() => window.release('SetupSSHServer'));
    await told('sshd', '#ssh-server-status');
    assert.ok(await page.isHidden('#settings-notice'));
    await setUp();
    await page.keyboard.press('Escape');
    assert.ok(await page.isHidden('#notice'));
    await page.evaluate(() => window.release('SetupSSHServer'));
    await told('OpenSSH: sshd');
    // A review that waits for the same setup says it once.
    await setUp();
    await page.keyboard.press('Escape');
    await page.evaluate(() => {
      window.server = 0;
      window.catalog.Requests = [{ Kind: 'ssh', ProjectID: 'a', DeviceID: 'STUDIO-PC', Name: 'Studio PC' }];
    });
    await page.click('#requests [data-id="ssh/a/STUDIO-PC"] button');
    await page.click('#ssh-approve-existing');
    await page.waitForSelector('#ssh-approval-dialog .notice');
    await page.evaluate(() => window.release('SetupSSHServer'));
    await told('sshd', '#ssh-approval-dialog .notice');
  },

  async 'restart into an update'(page) {
    const announce = update => page.evaluate(changes => { Object.assign(window.update, changes); window.emit('update-changed'); }, update);
    await announce({ State: 'ready', Latest: 'v1.1.0', Waiting: 'work', Notes: 'https://example.test/notes' });
    await page.waitForSelector('#update-strip');
    await page.click('#update-strip [data-update-notes]');
    await page.waitForFunction(() => window.opened === 'https://example.test/notes');
    await page.snap('update');
    await page.click('#defer-update');
    await page.waitForSelector('#update-strip', { state: 'hidden' });
    // A new announcement returns.
    await announce({ Postponed: false, Waiting: '', RestartAt: 1798000000 });
    await page.waitForSelector('#update-strip');
    // Typed text holds back a restart until it is cleared.
    await page.click('#show-join');
    await page.fill('#code', 'SW2-example');
    await page.waitForFunction(() => window.unsaved === true);
    await page.fill('#code', '');
    await page.waitForFunction(() => window.unsaved === false);
    await page.evaluate(() => {
      window.fail.ApplyUpdate = ['다른 PC가 맡긴 작업을 이 PC에서 실행하고 있습니다. 지금 재시작하면 작업이 중단됩니다', 'work-running'];
      window.hold.ApplyUpdate = [];
    });
    // A restart asks before it stops running work, but never in the middle of
    // another question.
    await page.click('#restart-update');
    await page.waitForFunction(() => window.hold.ApplyUpdate.length > 0);
    await page.click('#show-welcome');
    await page.click('#home-project-f');
    await page.click('#project-error button');
    await page.waitForSelector('#confirm-dialog[open]');
    await page.evaluate(() => window.release('ApplyUpdate'));
    await page.click('#confirm-dialog .danger');
    await page.changed(2);
    await page.waitForFunction(() => document.getElementById('confirm-name').textContent === 'v1.1.0');
    await page.click('#confirm-dialog .danger');
    await page.changed(3);
    assert.deepEqual(await page.evaluate(() => window.changes), [['DeferUpdate', 'v1.1.0'], ['RemoveProject', 'f'], ['ApplyUpdateAnyway', 'v1.1.0']]);
  },

  async 'change folders and devices'(page) {
    // Home counts the tasks that the project page lists.
    const unfinished = await page.evaluate(() => import('/i18n.js').then(({ t }) => t('workOpen', { count: '3' })));
    await page.waitForFunction(text => document.querySelector('#home-project-a .home-facts').textContent.includes(text), unfinished);
    await page.click('#home-project-a');
    await page.waitForSelector('#sync-remaining');
    assert.equal(await page.locator('#peers .peer-tasks > li').count(), 3);
    await page.snap('project');
    // What is wrong with a folder is said at the top and solved at the folder.
    await page.evaluate(async () => {
      const state = await window.desktop('Status', ['a']);
      state.State = 'error';
      Object.assign(state.Sync.folders[1], { State: 'missing', Error: '폴더를 찾을 수 없습니다. 드라이브 연결과 경로를 확인하세요' });
      window.sessions.a = state;
    });
    await page.click('#project-error button');
    await page.focused('#folders [data-id="a/a1"] [data-action="relocate"]');
    // Which one still lacks files, although nothing moves now.
    await page.evaluate(async () => {
      window.sessions = {};
      const state = await window.desktop('Status', ['a']);
      state.Sync.folders[1].Remaining = 12;
      window.sessions.a = state;
    });
    await page.waitForFunction(() => document.querySelector('#folders [data-id="a/a1"] .state[data-state="waiting"]')?.textContent.includes('12'));
    await page.evaluate(() => { window.sessions = {}; });
    await page.waitForSelector('#project-error', { state: 'hidden' });
    // What "Manage" opens belongs to its device, so it opens above the tasks.
    const studio = '#peers [data-id="a/STUDIO-PC"] ';
    await page.click(studio + '[data-action="manage"]');
    const top = async selector => (await page.locator(studio + selector).first().boundingBox()).y;
    assert.ok(await top('.record-details') < await top('.peer-tasks button'));
    await page.click(studio + '[data-action="revoke"]');
    await page.waitForSelector('#confirm-dialog[open]');
    // Enter must not confirm by accident.
    await page.focused('#confirm-dialog .secondary');
    await page.keyboard.press('Escape');
    const folder = '#folders [data-id="a/a0"]';
    await page.click(folder + ' [data-action="manage"]');
    await page.click(folder + ' [data-action="unshare"]');
    await page.click('#confirm-dialog .secondary');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    await page.click(folder + ' [data-action="unshare"]');
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector(folder, { state: 'detached' });
    assert.deepEqual(await page.evaluate(() => window.changes), [['ChangeFolder', 'a', '', 'a0']]);
    // The keyboard continues beside the row that is gone.
    await page.focused('#folders button');
    // An error appears where the person is working.
    await page.evaluate(() => { window.fail.RevokeGuest = '동기화 중인 폴더를 확인할 수 없습니다'; });
    await page.click('#peers [data-id="a/STUDIO-PC"] [data-action="revoke"]');
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector('#notice[data-error="true"]');
    await page.setViewportSize({ width: 620, height: 460 });
    await page.snap('compact');
    await page.click('#show-welcome');
    await page.snap('compact-home');
  },

  async 'let another PC run commands here'(page) {
    const row = '#peers [data-id="a/STUDIO-PC"]';
    const button = action => `${row} [data-action="${action}"]`;
    await page.click('#home-project-a');
    await page.click(button('manage'));
    assert.ok(await page.isHidden(button('withdraw-commands')));
    // Windows shows the question. The page stays usable until it is answered.
    await page.evaluate(() => { window.hold.AllowPeerCommands = []; });
    await page.click(button('allow-commands'));
    await page.waitForFunction(() => window.hold.AllowPeerCommands.length === 1);
    await page.click(button('revoke'));
    await page.click('#confirm-dialog .secondary');
    await page.evaluate(() => window.release('AllowPeerCommands'));
    await page.waitForSelector(button('stop-command'));
    assert.ok(await page.isHidden(button('allow-commands')));
    const commands = row + ' .commands-running li';
    const stop = run => `${commands}[data-id="${run}"] [data-action="stop-command"]`;
    assert.match(await page.getAttribute(stop(7), 'aria-label'), /npm test$/); // Not the name of the PC.
    assert.deepEqual(await page.locator(commands + ' code').allTextContents(), ['npm test ⏎ npm run build', 'cargo build']);
    await page.snap('commands');
    // A refresh must not take the button away from under a click.
    assert.ok(await page.$eval(stop(7), control => {
      document.dispatchEvent(new Event('visibilitychange'));
      return control.isConnected;
    }));
    // The next command moves up to where the stopped one was. A second press leaves it alone.
    await page.focus(stop(7));
    await page.keyboard.press('Enter');
    await page.waitForSelector('#confirm-dialog[open]');
    assert.equal(await page.textContent('#confirm-name'), 'Studio PC · Product workspace');
    assert.equal(await page.textContent('#confirm-id'), 'npm test ⏎ npm run build');
    const here = await page.evaluate(() => import('/i18n.js').then(({ t }) => t('commandHere')));
    assert.ok((await page.textContent('#confirm-effect')).includes(here)); // The name is that of the other PC.
    await page.snap('stop-command');
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector(stop(7), { state: 'detached' });
    await page.focused(stop(8));
    await page.keyboard.press('Enter');
    await page.keyboard.press('Enter');
    await page.waitForSelector('#confirm-dialog', { state: 'hidden' });
    // The person learns what else ends the commands.
    const [ends, others] = await page.evaluate(() => import('/i18n.js').then(({ t }) => [t('commandsLeave'), t('stopManagerHint')]));
    await page.click('#sync-toggle');
    const effect = await page.textContent('#confirm-effect');
    assert.ok(effect.includes(ends) && effect.includes(others));
    await page.click('#confirm-dialog [value="cancel"].secondary');
    await page.evaluate(() => { window.hold.RevokeGuest = []; });
    await page.click(button('revoke'));
    assert.ok((await page.textContent('#confirm-effect')).includes(ends));
    await page.click('#confirm-dialog [value="confirm"]');
    await page.waitForSelector(button('revoke') + '[aria-busy="true"]');
    // They can be stopped while the project is busy with another change.
    await page.click(stop(8));
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector(row + ' .commands-running', { state: 'hidden' });
    // The other PC can still sign in over SSH.
    const signsIn = await page.evaluate(async () => {
      const state = await window.desktop('Status', ['a']);
      state.Sync.peers = state.Sync.peers.map(peer => ({ ...peer, sshApproved: peer.id === 'STUDIO-PC' }));
      window.sessions.a = state;
      return (await import('/i18n.js')).t('commandsSSHStays', { name: 'Studio PC' });
    });
    await page.waitForSelector(button('revoke-ssh'));
    await page.click(button('withdraw-commands'));
    const withdrawn = await page.textContent('#confirm-effect');
    assert.ok(withdrawn.includes('Product workspace') && withdrawn.includes(signsIn)); // Another project can still allow them.
    await page.evaluate(() => { delete window.sessions.a; });
    await page.snap('withdraw-commands');
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector(button('allow-commands'));
    // The same PC can still use this one through another project.
    assert.ok((await page.textContent('#notice')).includes('Material library'));
    await page.evaluate(() => window.release('RevokeGuest'));
    await page.waitForSelector(button('revoke') + ':not([aria-busy])');
    assert.deepEqual(await page.evaluate(() => window.changes), [
      ['AllowPeerCommands', 'a', 'STUDIO-PC'], ['StopPeerCommand', 'a', 'STUDIO-PC', 7], ['StopPeerCommand', 'a', 'STUDIO-PC', 8],
      ['WithdrawPeerCommands', 'a', 'STUDIO-PC'], ['RevokeGuest', 'a', 'STUDIO-PC'],
    ]);
    // The person can answer the question while the window shows another project.
    await page.evaluate(() => {
      window.fail.AllowPeerCommands = '열려 있는 명령 실행 확인 창에 먼저 답하세요';
      window.hold.AllowPeerCommands = [];
    });
    await page.click(button('allow-commands'));
    await page.waitForFunction(() => window.hold.AllowPeerCommands.length === 1);
    await page.click('#show-welcome');
    await page.click('#home-project-b');
    await page.evaluate(() => window.release('AllowPeerCommands'));
    await page.waitForSelector('#notice[data-error="true"]');
    assert.ok((await page.textContent('#notice')).includes('Product workspace'));
    // An error about one device of a project also tells which project it is.
    await page.evaluate(() => {
      window.fail = { WithdrawPeerCommands: 'permission file in use' };
      window.hold.WithdrawPeerCommands = [];
      return window.desktop('AllowPeerCommands', ['a', 'STUDIO-PC']);
    });
    await page.click('#sidebar-project-a');
    await page.click(button('manage'));
    await page.click(button('withdraw-commands'));
    await page.click('#confirm-dialog .danger');
    await page.waitForFunction(() => window.hold.WithdrawPeerCommands.length === 1);
    await page.evaluate(() => { window.hold.Status = []; });
    await page.click('#sidebar-project-b');
    await page.waitForSelector('#notice[data-error="true"]', { state: 'hidden' });
    await page.evaluate(() => window.release('WithdrawPeerCommands'));
    await page.waitForSelector('#notice[data-error="true"]');
    assert.ok((await page.textContent('#notice')).includes('Product workspace'));
    // To try again, nobody has to wait for the state of the other project.
    await page.click('#sidebar-project-a');
    await page.waitForSelector(button('withdraw-commands') + ':not([aria-disabled])', { state: 'attached' });
  },

  // The commands of another PC go on while the engine is too busy to answer.
  async 'end commands without the sync engine'(page) {
    const row = '#peers [data-id="a/STUDIO-PC"]';
    const button = action => `${row} [data-action="${action}"]`;
    const end = async action => {
      await page.click(button(action));
      await page.click('#confirm-dialog .danger');
    };
    await page.evaluate(() => {
      window.fail.Status = '동기화 엔진이 응답하지 않습니다. 잠시 후 다시 시도하세요';
      return window.desktop('AllowPeerCommands', ['a', 'STUDIO-PC']);
    });
    await page.click('#home-project-a');
    await page.waitForSelector('#project-error:not([hidden])');
    assert.equal(await page.textContent(row + ' .record-title strong'), 'Studio PC');
    await page.snap('commands-without-engine');
    await end('stop-command');
    await page.waitForFunction(query => document.querySelectorAll(query).length === 1, row + ' .commands-running li');
    await end('stop-command');
    await page.waitForSelector(row + ' .commands-running', { state: 'hidden' });
    await page.click(button('manage'));
    assert.ok(await page.isHidden(button('revoke'))); // Whether it is still a member is open.
    // So is whether it can sign in over SSH.
    const signIn = await page.evaluate(() => import('/i18n.js').then(({ t }) => t('commandsSSHMayStay', { name: 'Studio PC' })));
    await page.click(button('withdraw-commands'));
    assert.ok((await page.textContent('#confirm-effect')).includes(signIn));
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector(row, { state: 'detached' });
    // The last state stays on the page when the engine falls silent later.
    await page.evaluate(() => { window.fail = {}; });
    await page.waitForSelector(button('allow-commands'), { state: 'attached' });
    await page.click(button('manage'));
    await page.click(button('allow-commands'));
    await page.waitForSelector(button('stop-command'));
    await page.evaluate(() => { window.fail.Status = 'status unavailable'; });
    await page.waitForSelector('#project-error:not([hidden])');
    await end('withdraw-commands');
    await page.waitForSelector(button('withdraw-commands'), { state: 'hidden' });
    // The permission outlives the sync, and so does the way to withdraw it.
    await page.evaluate(() => {
      window.fail = {};
      Object.assign(window.catalog.Projects.find(({ ID }) => ID === 'd'), { Role: 'guest', HostID: 'STUDIO-PC' });
      window.catalog.Commands = { d: { 'STUDIO-PC': { name: 'Studio PC', permission: 'allowed' }, 'NOTEBOOK': { name: 'Notebook', permission: 'denied' } } };
    });
    await page.click('#sidebar-project-d');
    const stopped = '#peers [data-id="d/STUDIO-PC"]';
    await page.click(stopped + ' [data-action="manage"]');
    assert.ok(await page.isVisible(stopped + ' [data-action="withdraw-commands"]'));
    assert.equal(await page.locator('#peers [data-id="d/NOTEBOOK"]').count(), 0);
    await page.click('#show-project-settings');
    await page.click('#remove-project');
    await page.waitForSelector('#remove-project-commands:not([hidden])');
    await page.click('#cancel-remove-project');
    // Another change can hold a project for minutes, and its state waits with it.
    await page.click('#show-welcome');
    await page.evaluate(() => {
      window.hold.Status = [];
      return window.desktop('AllowPeerCommands', ['a', 'STUDIO-PC']);
    });
    // Somebody who comes back waits as long as the first time.
    assert.ok(await page.evaluate(async () => {
      for (const pause of [1500, 700]) {
        document.getElementById('show-welcome').click();
        document.getElementById('sidebar-project-a').click();
        await new Promise(resolve => setTimeout(resolve, pause));
      }
      return document.getElementById('project-loading').checkVisibility();
    }));
    await end('stop-command');
    await page.waitForFunction(query => document.querySelectorAll(query).length === 1, row + ' .commands-running li');
    assert.ok(await page.isHidden('#project-error')); // Nothing has failed.
    assert.ok(await page.isVisible('#sync-about'));
    await page.waitForSelector('#peers [data-id="a/name/Old PC"]');
    assert.ok(await page.isHidden('#peers [data-id="a/name/Old PC"] .record-title .state')); // Nor is it known who takes part.
    await page.snap('commands-while-busy');
    // What fails can be tried again at once.
    await page.evaluate(() => { window.fail.WithdrawPeerCommands = 'permission file in use'; });
    await page.click(button('manage'));
    await end('withdraw-commands');
    await page.waitForFunction(() => document.getElementById('notice').textContent.includes('permission file in use'));
    await page.evaluate(() => { window.fail = {}; });
    await end('withdraw-commands');
    await page.waitForSelector(row + ' .commands-running', { state: 'hidden' });
    await page.evaluate(() => window.desktop('AllowPeerCommands', ['a', 'STUDIO-PC']));
    // The page follows the list until the state arrives.
    await page.evaluate(() => { window.catalog.Projects[0].Project.Name = 'Product studio'; });
    await page.waitForFunction(() => document.getElementById('project-name').textContent === 'Product studio');
    await page.evaluate(() => window.release('Status'));
    await page.waitForSelector('#sync-state[data-state="syncing"]');
    // The command ends by itself while the question about it is open. The keyboard stays with the devices.
    await page.focus(button('stop-command'));
    await page.keyboard.press('Enter');
    await page.waitForSelector('#confirm-dialog[open]');
    await page.evaluate(() => { window.catalog.Commands.a['STUDIO-PC'].running = []; });
    await page.waitForSelector(row + ' .commands-running', { state: 'hidden' });
    await page.keyboard.press('Escape');
    await page.focused('#members-title');
  },

  async 'use a project whose state is late'(page) {
    const hold = () => page.evaluate(() => { window.hold.Status = []; });
    const arrive = async () => {
      await page.evaluate(() => window.release('Status'));
      await page.waitForSelector('#sync-state[data-state="syncing"]');
    };
    // The tasks do not need it. They open at once and not later, over something else.
    await hold();
    await page.click('#project-needs [data-id="work/a"] button');
    await page.waitForSelector('#project-task-list > li');
    assert.equal(await page.textContent('#project-tasks-project'), 'Product workspace');
    // After one task, the next one can be completed.
    await page.check('#project-task-filters [value="working"]', { force: true });
    await page.click('#project-task-list [data-id="t1"] [data-action="complete"]');
    await page.fill('#task-completion-note', 'Checked');
    await page.click('#task-completion-submit');
    await page.waitForSelector('#task-completion-dialog:not([open])', { state: 'attached' });
    await page.waitForSelector('#task-completion-submit:not([aria-disabled])', { state: 'attached' });
    await page.keyboard.press('Escape');
    await page.waitForSelector('#sync-state[data-state="unknown"]');
    // The list has the marks of a folder change that is being made now.
    await page.evaluate(() => {
      Object.assign(window.catalog.Projects[0], { PendingFolderAdds: ['a1'], PendingFolderRemoves: ['a2'] });
      window.catalog.Projects[0].Project.Name = 'Product studio';
    });
    await page.waitForFunction(() => document.getElementById('project-name').textContent === 'Product studio');
    assert.ok(await page.isHidden('#folders-removed'));
    assert.ok(await page.isHidden('#folders [data-id="a/a1"] .state'));
    // The state brings the ID of a device and with it another row. The keyboard stays on the task.
    await page.focus('#peers [data-id="a/name/Studio PC"] [data-id="h1"] button');
    await arrive();
    await page.waitForSelector('#peers [data-id="a/name/Studio PC"]', { state: 'detached' });
    await page.focused('#peers [data-id="a/STUDIO-PC"] [data-id="h1"] button');
    assert.ok(await page.isHidden('#project-tasks-dialog'));
    // Whoever has gone on to the settings meanwhile stays there.
    await page.click('#show-welcome');
    await hold();
    await page.click('#home-project-a');
    await page.click('#show-settings');
    await page.evaluate(() => window.release('Status'));
    await page.waitForSelector('#sync-state[data-state="syncing"]', { state: 'attached' });
    assert.ok(await page.isVisible('#settings-query'));
    // A request that the page does not show yet is reviewed once it does, also
    // when the window has been to the tray and asks for the state again.
    await page.click('#show-welcome');
    await hold();
    await page.click('#home-needs [data-id="join/a/NEW-PC"] button');
    await page.evaluate(() => {
      document.dispatchEvent(new Event('visibilitychange'));
      window.hold.Status.shift()();
    });
    await arrive();
    await page.focused('#host-approval-code');
    // The list can tell of it before the state of an open page does.
    await page.evaluate(() => { window.requests = window.catalog.Requests.splice(0); });
    await page.waitForSelector('#pending', { state: 'hidden' });
    await hold();
    await page.evaluate(() => { window.catalog.Requests = window.requests; });
    for (let press = 0; press < 2; press++) await page.click('#strip [data-id="join/a/NEW-PC"] button');
    assert.equal(await page.evaluate(() => window.hold.Status.length), 1); // Pressing it puts nothing off.
    await arrive();
    await page.focused('#host-approval-code');
    // Another project waits neither for a change to this one nor with its page. The
    // state of b never comes.
    await page.evaluate(() => { window.hold.StopProject = []; });
    await page.click('#sync-toggle');
    await hold();
    await page.click('#sidebar-project-b');
    await page.evaluate(() => window.release('StopProject'));
    await page.click('#sidebar-project-a');
    await page.waitForSelector('#sync-state[data-state="unknown"]');
    await page.waitForSelector('#sync-toggle:not([aria-disabled])');
    await page.click('#sidebar-project-b');
    await page.waitForSelector('#sync-state[data-state="unknown"]');
    await page.evaluate(() => { delete window.hold.Status; });
    await page.click('#sidebar-project-a');
    await page.waitForSelector('#sync-state[data-state="stopped"]');
    await page.evaluate(() => { window.catalog.States.a = 'syncing'; });
    await page.waitForSelector('#sync-state[data-state="syncing"]');
    // The same holds when the change is over, and only its reading is still under way.
    await hold();
    await page.click('#sync-toggle');
    await page.changed(3);
    await page.evaluate(() => {
      window.earlier = window.hold.Status;
      window.hold.Status = [];
    });
    await page.click('#sidebar-project-b');
    await page.evaluate(() => {
      window.earlier.forEach(answer => answer());
      delete window.hold.Status;
    });
    await page.click('#sidebar-project-a');
    await page.waitForSelector('#sync-state[data-state="stopped"]');
    await page.waitForSelector('#sync-toggle:not([aria-disabled])');
    await page.evaluate(() => { window.catalog.States.a = 'syncing'; });
    // Nothing waits for the state only because somebody has looked at the question.
    await page.click('#show-welcome');
    await hold();
    await page.click('#home-project-a');
    await page.waitForSelector('#sync-state[data-state="unknown"]');
    await page.click('#show-project-settings');
    await page.click('#remove-project');
    await page.waitForSelector('#remove-project-dialog[open]');
    const mayReturn = await page.evaluate(async () => (await import('/i18n.js')).t('removalMayReturn'));
    assert.ok((await page.textContent('#remove-project-effect')).includes(mayReturn));
    await page.click('#cancel-remove-project');
    await page.waitForTimeout(2000); // The list is read meanwhile, and the controls are painted.
    assert.ok(await page.isVisible('#project'));
    assert.equal(await page.locator('#project [data-changes="project"][aria-disabled]').count(), 0);
    assert.deepEqual(await page.evaluate(() => window.changes), [['CompleteProjectTask', 'a', 't1', 2, 'Checked'], ['StopProject', 'a'], ['StopProject', 'a']]);
  },

  // Another change can hold up the end of a project for minutes.
  async 'go on while projects are disconnected'(page) {
    const hold = () => page.evaluate(() => { window.hold.RemoveProject = []; });
    const release = () => page.evaluate(() => window.release('RemoveProject'));
    const disconnect = async id => {
      await page.click('#sidebar-project-' + id);
      await page.click('#show-project-settings');
      await page.click('#remove-project');
      await page.click('#confirm-project-removal');
    };
    const failure = '다른 Syncworking 창에서 이 프로젝트의 동기화를 먼저 중지하세요';
    const [goesOn, done, failed] = await page.evaluate(async message => {
      const { t, translateError } = await import('/i18n.js');
      return [t('stillRemoving'), t('removed'), translateError(message)].map(text => ': ' + text);
    }, failure);
    const told = (place, ...lines) => page.waitForFunction(([selector, text]) => document.querySelector(selector).textContent === text, [place, lines.join('\n')]);
    // Nobody has to wait in the dialog, or on a page that has no use any more.
    await hold();
    await page.evaluate(message => { window.fail.RemoveProject = message; }, failure);
    await disconnect('a');
    await page.keyboard.press('Escape');
    await told('#notice', 'Product workspace' + goesOn);
    await page.focused('#home-title');
    // The result of another one does not hide that this one has failed.
    await page.evaluate(() => { delete window.fail.RemoveProject; });
    await disconnect('b');
    await page.evaluate(() => window.hold.RemoveProject.shift()());
    await told('#remove-project-dialog .notice', 'Product workspace' + failed);
    await release();
    await page.waitForSelector('#sidebar-project-b', { state: 'detached' });
    await told('#notice', 'Illustrations' + done, 'Product workspace' + failed);
    assert.ok(await page.isVisible('#welcome'));
    // Whoever has gone on to another project stays there.
    await hold();
    await disconnect('a');
    await page.click('#cancel-remove-project');
    await page.click('#sidebar-project-d');
    await page.waitForSelector('#notice', { state: 'hidden' });
    await release();
    await page.waitForSelector('#sidebar-project-a', { state: 'detached' });
    await told('#notice', 'Product workspace' + done);
    assert.equal(await page.textContent('#project-name'), 'Reference');
    // The settings of a project go with its page.
    await hold();
    await disconnect('d');
    await page.click('#cancel-remove-project');
    await page.click('#sidebar-project-d');
    await page.click('#show-project-settings');
    await release();
    await page.waitForSelector('#project-settings-dialog', { state: 'hidden' });
    await told('#notice', 'Reference' + done);
    assert.ok(await page.isVisible('#welcome'));
    // Those of the app stay open, with Home behind them.
    await page.evaluate(() => { window.hold.StopProject = []; });
    await page.click('#sidebar-project-e');
    await page.click('#project-error button');
    await page.click('#show-settings');
    await page.evaluate(() => window.release('StopProject'));
    await page.waitForSelector('#sidebar-project-e', { state: 'detached' });
    assert.ok(await page.isVisible('#settings-query'));
    await page.click('#close-settings');
    assert.ok(await page.isVisible('#welcome'));
    assert.deepEqual(await page.evaluate(() => window.changes),
      [['RemoveProject', 'b'], ['RemoveProject', 'a'], ['RemoveProject', 'd'], ['StopProject', 'e']]);
  },

  async 'show an unassigned folder without a local path'(page) {
    await page.evaluate(() => { delete window.catalog.Projects[3].Project.Folders[0].Path; });
    await page.click('#home-project-d');
    const row = '#folders [data-id="d/d0"]';
    await page.waitForSelector(row + ' [data-action="relocate"]');
    assert.ok(await page.isHidden(row + ' [data-action="open"]'));
    await page.click(row + ' [data-action="manage"]');
    assert.ok(await page.isHidden(row + ' [data-action="git"]'));
    assert.ok(await page.isVisible(row + ' [data-action="unshare"]'));
  },

  async 'show where a folder is now'(page) {
    await page.evaluate(() => {
      const missing = { ID: 'd0', State: 'missing', Error: '폴더를 찾을 수 없습니다. 드라이브 연결과 경로를 확인하세요' };
      window.sessions.d = { State: 'error', Sync: { running: true, deviceId: 'THIS-PC', folders: [missing] } };
    });
    await page.click('#home-project-d');
    const locate = '#folders [data-id="d/d0"] [data-action="relocate"]';
    const choose = async path => {
      await page.evaluate(chosen => { window.chosen = chosen; }, path);
      await page.click(locate);
    };
    await page.evaluate(() => { window.fail.IsMovedFolder = 'unavailable'; });
    await choose('/unverified/Archives');
    await page.waitForSelector(locate + ':not([aria-busy])');
    assert.ok(await page.isHidden('#confirm-dialog'));
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    await page.evaluate(() => { delete window.fail.IsMovedFolder; });
    await choose('/moved/Archives');
    await page.changed(1);
    // The files of any other folder go to every device.
    await choose('/copies/Archives');
    await page.waitForSelector('#confirm-dialog[open]');
    await page.snap('relocate');
    await page.click('#confirm-dialog .secondary');
    await choose('');
    await page.waitForSelector(locate + ':not([aria-busy])');
    assert.ok(await page.isHidden('#confirm-dialog'));
    await choose('/copies/Archives');
    await page.click('#confirm-dialog [value="confirm"]');
    await page.changed(2);
    assert.deepEqual(await page.evaluate(() => window.changes),
      ['/moved/Archives', '/copies/Archives'].map(path => ['RelocateFolder', 'd', 'd0', path]));
    assert.equal(await page.evaluate(() => window.offered), '');
    // Another folder can be there. A person looks at it and can go on with it.
    const place = await page.evaluate(() => {
      const [folder] = window.sessions.d.Sync.folders;
      folder.State = 'unrecognized';
      folder.Error = '이 경로에 다른 폴더가 있어 동기화를 멈췄습니다. 원래 폴더를 되돌려 놓거나, 이 폴더를 쓰려면 ‘폴더 위치 지정’에서 선택하세요';
      return window.catalog.Projects.find(project => project.ID === 'd').Project.Folders[0].Path;
    });
    await page.waitForSelector('#folders [data-id="d/d0"] [data-action="open"]');
    await page.snap('replaced');
    await choose(place);
    await page.click('#confirm-dialog [value="confirm"]');
    await page.changed(3);
    assert.equal(await page.evaluate(() => window.offered), place);
  },

  async 'connect the agents of this PC'(page) {
    await page.click('#home-project-a');
    const folder = '#folders [data-id="a/a0"]';
    await page.click(folder + ' [data-action="manage"]');
    const connection = `${folder} .agent-connections [data-id="codex"]`;
    await page.click(connection + ' button');
    await page.changed(1);
    // The same button connects the agent again and keeps the focus.
    await page.waitForFunction(() => window.catalog.AgentConnections.a.a0[0].state === 'removed');
    await page.focused(connection + ' button:not([aria-disabled])');
    await page.snap('agents');
    await page.keyboard.press('Enter');
    await page.changed(2);
    // There is nothing to disconnect for a client that is not installed.
    assert.ok(await page.isHidden(folder + ' .agent-connections [data-id="claude"] button'));
    // The offer to renew instructions ends once they are current.
    await page.click(folder + ' [data-action="instructions"]');
    await page.waitForSelector(folder + ' [data-action="instructions"]', { state: 'hidden' });
    await page.waitForSelector('#notice');
    await page.click('#show-settings');
    await page.click('[aria-controls="settings-device"]');
    // Devices that share their name differ in the ID, also for somebody who hears the button.
    await page.evaluate(() => { window.nearby.Devices = ['office-1', 'office-2'].map(ID => ({ ID, Name: 'Office PC', NameConflict: true })); });
    await page.waitForFunction(() => {
      const [one, two, more] = [...document.querySelectorAll('#nearby-devices button')].map(({ ariaLabel }) => ariaLabel);
      return one?.endsWith('Office PC · office-1') && two?.endsWith('Office PC · office-2') && !more;
    });
    await page.check('#model-review');
    await page.changed(4);
    assert.deepEqual(await page.evaluate(() => window.changes), [
      ['RemoveAgentSetup', 'a', 'a0', 'codex'], ['RestoreAgentSetup', 'a', 'a0', 'codex'], ['AddAgentInstructions', 'a', 'a0'], ['SetModelReview', true],
    ]);
    // A failed change shows the setting as it is.
    await page.evaluate(() => { window.fail.SetModelReview = '이 설정은 데스크톱 앱에서 바꿀 수 있습니다'; });
    await page.click('#model-review');
    await page.waitForSelector('#settings-notice[data-error="true"]');
    assert.ok(await page.isChecked('#model-review'));
  },

  async 'transfer Git commits'(page) {
    await page.click('#home-project-a');
    const folder = '#folders [data-id="a/a1"]';
    await page.click(folder + ' [data-action="manage"]');
    await page.click(folder + ' [data-action="git"]');
    // A transfer can take long, so it can be cancelled. That is no error.
    await page.evaluate(() => {
      window.hold.PullGitFolder = [];
      window.fail.PullGitFolder = ['Git 작업을 취소했습니다', 'git-cancelled'];
    });
    await page.click('#git-pull');
    await page.click('#cancel-git-transfer');
    await page.changed(1);
    await page.evaluate(() => window.release('PullGitFolder'));
    await page.waitForSelector('#git-folder-dialog .notice[data-error="false"]');
    assert.ok(await page.isHidden('#cancel-git-transfer'));
    // The drive of a checkout can be away. The dialog still names the place.
    await page.keyboard.press('Escape');
    await page.evaluate(() => { window.checkout = { Path: '' }; });
    await page.click(folder + ' [data-action="git"]');
    await page.waitForSelector('#git-folder-dialog .notice[data-error="true"]');
    assert.equal(await page.inputValue('#git-checkout-path'), '/projects/Documents');
    await page.keyboard.press('Escape');
    await page.evaluate(() => { delete window.checkout; });
    await page.click(folder + ' [data-action="git"]');
    await page.waitForSelector('#git-push');
    // It also goes on without the dialog. The result then names the folder.
    await page.evaluate(() => { window.hold.PushGitFolder = []; });
    await page.click('#git-push:not([aria-disabled])');
    await page.waitForSelector('#cancel-git-transfer');
    await page.keyboard.press('Escape');
    await page.evaluate(() => window.release('PushGitFolder'));
    await page.waitForFunction(() => document.getElementById('notice').textContent.startsWith('Documents: '));
    assert.deepEqual(await page.evaluate(() => window.changes), [['CancelGitFolder', 'a', 'a1'], ['PushGitFolder', 'a', 'a1']]);
    // What somebody types during a transfer stays when it fails.
    await page.click(folder + ' [data-action="git"]');
    await page.waitForSelector('#git-push');
    await page.evaluate(() => { window.hold.PushGitFolder = []; window.fail.PushGitFolder = 'no answer'; });
    await page.click('#git-push');
    await page.fill('#git-remote-branch', 'draft');
    await page.evaluate(() => window.release('PushGitFolder'));
    await page.waitForSelector('#save-git-folder:not([aria-disabled])');
    assert.equal(await page.inputValue('#git-remote-branch'), 'draft');
    await page.fill('#git-remote-branch', 'main');
    // A drive that goes away takes nothing from the dialog, so another try works once it is back.
    await page.evaluate(() => { window.checkout = { Path: '' }; });
    await page.setViewportSize({ width: 620, height: 460 });
    await page.evaluate(() => { document.getElementById('git-push').scrollIntoView({ block: 'end' }); });
    await page.click('#git-push');
    const missing = await page.evaluate(async () => (await import('/i18n.js')).t('gitCheckoutMissing'));
    const told = () => page.waitForFunction(text => document.querySelector('#git-folder-dialog .notice').textContent === text, missing);
    await told();
    assert.equal(await page.inputValue('#git-checkout-path'), '/projects/Documents');
    for (const part of ['.notice', '#git-push']) assert.ok(await page.inView('#git-folder-dialog ' + part), part);
    // Whoever scrolls on while it runs stays there.
    await page.evaluate(() => { window.hold.PushGitFolder = []; });
    await page.click('#git-push:not([aria-disabled])');
    await page.waitForFunction(() => window.hold.PushGitFolder.length);
    await page.evaluate(() => {
      document.querySelector('#git-folder-dialog .dialog-body').scrollTop = 0;
      window.release('PushGitFolder');
    });
    await told();
    assert.equal(await page.evaluate(() => document.querySelector('#git-folder-dialog .dialog-body').scrollTop), 0);
    // Another branch in the checkout stops a transfer. It can be saved right there. All that Git
    // writes about it leaves room for the rest, also in the smallest window with the largest text.
    assert.ok(await page.isHidden('#save-git-folder'));
    const lines = Array(10).fill('hint: The branch has changed').join('\n');
    await page.evaluate(text => {
      window.checkout = { Path: '/projects/Documents', Branch: 'draft', Remotes: ['origin'] };
      window.fail.PushGitFolder = text;
    }, lines);
    await page.setViewportSize({ width: 320, height: 256 });
    await page.click('#git-push:not([aria-disabled])');
    await page.waitForSelector('#save-git-folder');
    assert.equal(await page.textContent('#git-folder-dialog .notice'), lines);
    assert.ok(await page.inView('#git-folder-dialog .notice'));
    for (const [width, height] of [[320, 256], [413, 307]]) {
      await page.setViewportSize({ width, height });
      for (const control of ['#choose-git-checkout', '#git-remote', '#git-remote-branch']) {
        await page.focus(control);
        assert.ok(await page.inView(control), control);
      }
      assert.ok(await page.inView('label[for="git-remote-branch"]')); // A field shows its name.
    }
    // The keyboard can scroll it too, and the next one is read from its start again.
    assert.equal(await page.getAttribute('#git-folder-dialog .notice', 'tabindex'), '0');
    await page.evaluate(text => {
      document.querySelector('#git-folder-dialog .notice').scrollTop = 500;
      window.fail.SaveGitFolder = 'Not saved\n' + text;
    }, lines);
    await page.click('#save-git-folder:not([aria-disabled])');
    await page.waitForFunction(() => document.querySelector('#git-folder-dialog .notice').textContent.startsWith('Not saved'));
    assert.equal(await page.evaluate(() => document.querySelector('#git-folder-dialog .notice').scrollTop), 0);
    await page.setViewportSize({ width: 1130, height: 800 });
    await page.waitForSelector('#git-folder-dialog .notice:not([tabindex])'); // All of it fits now.
    await page.evaluate(() => { delete window.fail.SaveGitFolder; });
    await page.click('#save-git-folder:not([aria-disabled])');
    await page.waitForSelector('#git-push:not([aria-disabled])');
    // Somebody who has typed the name of a new branch meanwhile keeps the text and can go on in the
    // same way, also if the remote has another name by now.
    await page.evaluate(() => {
      window.checkout = { ...window.checkout, Branch: 'release', Remotes: ['mirror'] };
      window.hold.PushGitFolder = [];
    });
    await page.click('#git-push');
    await page.fill('#git-remote-branch', 'release');
    await page.evaluate(() => window.release('PushGitFolder'));
    await page.click('#save-git-folder:not([aria-disabled])');
    await page.waitForSelector('#git-push:not([aria-disabled])');
    assert.deepEqual([await page.inputValue('#git-remote'), await page.inputValue('#git-remote-branch')], ['mirror', 'release']);
    // On the page behind the dialog, a long one leaves room for the rest as well.
    await page.evaluate(() => { window.hold.PushGitFolder = []; });
    await page.click('#git-push');
    await page.waitForFunction(() => window.hold.PushGitFolder.length);
    await page.keyboard.press('Escape');
    await page.setViewportSize({ width: 310, height: 230 });
    await page.evaluate(() => window.release('PushGitFolder'));
    await page.waitForFunction(text => document.getElementById('notice').textContent.endsWith(text), lines);
    assert.ok(await page.inView('#notice'));
  },

  async 'look after the work of agents'(page) {
    // Devices without any task look idle, so the page says if it cannot tell.
    await page.evaluate(() => { window.fail.ProjectWork = 'task store unavailable'; });
    await page.click('#home-project-a');
    await page.waitForSelector('#members-failed');
    await page.evaluate(() => { window.fail = {}; });
    await page.waitForSelector('#members-failed', { state: 'hidden' });
    // Its last reports stay when a device has left or was renamed.
    await page.waitForSelector('#peers [data-id="a/name/Old PC"] .record-title .state');
    // The keyboard goes on at the next task when one ends, and not at a button of its device.
    await page.evaluate(() => {
      const [task] = window.work.tasks;
      window.work.tasks.unshift(...['n1', 'n2'].map(id => ({ ...task, id, title: 'Task ' + id })));
    });
    await page.focus('#peers [data-id="n1"] button');
    await page.evaluate(() => { window.work.tasks.shift(); });
    await page.waitForSelector('#peers [data-id="n1"]', { state: 'detached' });
    assert.ok(await page.evaluate(() => document.activeElement.closest('.peer-tasks')));
    await page.evaluate(() => { window.work.tasks.shift(); });
    const rows = count => page.waitForFunction(expected => document.querySelectorAll('#project-task-list > li').length === expected, count);
    const act = async (row, action, confirm) => {
      await page.click(`#project-task-list [data-id="${row}"] [data-action="${action}"]`);
      if (confirm) await page.click('#confirm-dialog [value="confirm"]');
    };
    await page.click('#show-project-tasks');
    await rows(33);
    await page.snap('tasks');
    // Only the newest finished work is loaded at first.
    await page.click('#older-project-tasks');
    await rows(35);
    assert.ok(await page.isHidden('#older-project-tasks'));
    // All that ended today is there, and the next click still adds as many as usual.
    await page.evaluate(() => {
      const { work } = window;
      const done = work.tasks.find(({ id }) => id === 'done0');
      work.tasks.unshift(...Array.from({ length: 70 }, (_, i) => ({ ...done, id: 'today' + i, updated_at: new Date().toISOString() })));
    });
    await rows(73);
    await page.click('#older-project-tasks');
    await rows(103);
    await page.evaluate(() => { window.work.tasks.splice(0, 70); });
    await rows(35);
    await page.check('#project-task-filters [value="issue"]', { force: true });
    await rows(2);
    // Whatever needs attention says what to do.
    assert.equal(await page.locator('#project-task-list .task-help:visible').count(), 2);
    // A report of another version can have a code that is unknown here. The rows after it stay as they are.
    await page.evaluate(() => {
      const [request] = window.work.handoffs;
      window.work.handoffs.unshift({ ...request, id: 'h0', state: 'issue', code: 'issue.later', inputs_changed: false, local_requester: false, local_worker: true, updated_at: new Date().toISOString() });
    });
    await rows(3);
    assert.ok((await page.locator('#project-task-list h3').allTextContents()).every(Boolean));
    await page.evaluate(() => { window.work.handoffs.shift(); });
    await rows(2);
    // Paths belong to a folder, and texts with a code are shown in the person's language.
    const fields = await page.textContent('#project-task-list [data-id="t2"] .task-fields');
    assert.ok(fields.includes('Documents') && !fields.includes('Stored text'), fields);
    // A failure is in view, however far down its row is.
    await page.evaluate(() => {
      const task = window.work.tasks.find(({ id }) => id === 't2');
      window.work.tasks.unshift(...Array.from({ length: 8 }, (_, i) => ({ ...task, id: 'lost' + i })));
    });
    await rows(10);
    for (const [width, height] of [[1130, 800], [320, 256]]) {
      await page.setViewportSize({ width, height });
      await page.evaluate(text => { window.fail.CloseProjectTask = text; }, 'no answer ' + width);
      await act('t2', 'close', true);
      await page.waitForFunction(text => document.querySelector('#project-tasks-dialog .notice').textContent === text, 'no answer ' + width);
      assert.ok(await page.inView('#project-tasks-dialog .notice'));
    }
    await page.setViewportSize({ width: 1130, height: 800 });
    await page.evaluate(() => {
      window.work.tasks.splice(0, 8);
      window.fail = {};
    });
    await rows(2);
    await act('h1', 'cancel', true);
    await rows(1);
    await act('t2', 'close', true);
    await rows(0);
    // What somebody has to answer can be read without opening anything.
    const ask = answer => page.evaluate(reply => {
      const task = window.work.tasks.find(({ id }) => id === 't1');
      task.questions = [{ kind: 'scope', question: 'Do the menus belong to it?', device: 'Studio PC', ...reply }];
    }, answer);
    await ask({});
    await rows(1);
    const question = await page.locator('#project-task-list [data-id="t1"] .task-question').innerText();
    assert.ok(question.includes('Do the menus belong to it?') && question.includes('Studio PC'), question);
    await ask({ answer: { outcome: 'working', text: 'Yes' } });
    await rows(0);
    await page.waitForSelector('#project-tasks-message');
    assert.notEqual(await page.evaluate(() => document.activeElement.tagName), 'BODY');
    await page.check('#project-task-filters [value="working"]', { force: true });
    await act('t1', 'complete');
    await page.focused('#task-completion-note');
    await page.fill('#task-completion-note', '가'.repeat(700));
    await page.click('#task-completion-submit');
    await page.waitForFunction(() => document.querySelector('#task-completion-dialog .notice').textContent.includes('18'));
    await page.fill('#task-completion-note', 'Checked every text');
    await page.click('#task-completion-submit');
    await page.waitForSelector('#task-completion-dialog:not([open])', { state: 'attached' });
    assert.deepEqual(await page.evaluate(() => window.changes), [
      ['CancelAgentHandoff', 'a', 'a0', 'h1'], ['CloseProjectTask', 'a', 't2', 1], ['CompleteProjectTask', 'a', 't1', 2, 'Checked every text'],
    ]);
  },

  async 'follow the changes of a file'(page) {
    const file = { FolderID: 'b0', Folder: 'Artwork', Path: 'notes/draft.md', AuthorVerified: true };
    const first = { ...file, Time: '2026-12-22T09:00:00Z', Comparison: 'baseline', After: 'first' };
    const second = { ...file, Time: '2026-12-22T10:00:00Z', Comparison: 'text', Before: 'first', After: 'second' };
    const contributors = files => [{ DeviceID: 'THIS-PC', Name: 'My PC', Files: files }];
    const recent = [{ ...second, DeviceID: 'NOTEBOOK', Device: 'Notebook' }];
    const answer = answers => page.evaluate(changes => Object.assign(window, changes), answers);
    await page.addInitScript(() => { window.indexing = true; });
    await page.reload();
    await answer({ activity: { Contributors: [], Indexing: true }, versions: { Versions: [first], Indexing: true } });
    await page.click('#home-project-b');
    // The last changes stand on the project page. A long history is taken in bit
    // by bit, and no answer without changes takes away what is already there.
    const nextAnswer = async answers => {
      await page.evaluate(() => { window.hold.RecentChanges = []; });
      await page.waitForFunction(() => window.hold.RecentChanges.length > 0);
      await page.evaluate(changes => { Object.assign(window, changes); window.release('RecentChanges'); }, answers);
    };
    await nextAnswer({ recent });
    await page.waitForSelector('#recent-changes button');
    await nextAnswer({ recent: [] });
    await nextAnswer({ recent: [] });
    assert.equal(await page.locator('#recent-changes button').count(), 1);
    assert.ok(await page.isVisible('#recent-status'));
    await nextAnswer({ recent, indexing: false });
    await page.waitForSelector('#recent-status', { state: 'hidden' });
    // They lead to their history.
    await page.click('#recent-changes button');
    await page.waitForSelector('#activity-history-dialog[open]');
    await page.keyboard.press('Escape');
    await page.click('#show-project-activity');
    // A long history shows what is ready while the rest is indexed.
    await page.waitForSelector('#project-activity-status');
    await answer({ activity: { Contributors: contributors([first]), Indexing: true } });
    await page.click('#activity-devices .activity-files button');
    await page.waitForSelector('#activity-history-diff');
    await page.waitForFunction(() => document.getElementById('activity-history-version').length === 1);
    // The newest version stays selected until the person picks another one.
    await answer({ activity: { Contributors: contributors([second]), Indexing: false }, versions: { Versions: [second, first], Indexing: false } });
    await page.waitForSelector('#activity-history-diff .diff-line');
    assert.equal(await page.inputValue('#activity-history-version'), second.Time);
    await page.selectOption('#activity-history-version', first.Time);
    await page.waitForSelector('#activity-history-diff .diff-line', { state: 'detached' });
    await page.click('#refresh-activity-history');
    await page.waitForFunction(() => document.getElementById('activity-history-diff').textContent.includes('Before'));
    assert.equal(await page.inputValue('#activity-history-version'), first.Time);
    await page.keyboard.press('Escape');
    await page.waitForSelector('#project-activity-status', { state: 'hidden' });
    assert.equal(await page.locator('#activity-devices time').getAttribute('datetime'), second.Time);
    // Nothing repaints this report while it is open, so its times are fixed.
    assert.match(await page.textContent('#activity-devices time'), /\d:\d\d/);
    // A message appears in front of the page behind the dialog.
    await page.click('#copy-project-activity');
    await page.waitForSelector('#project-activity-dialog .notice');
    await page.snap('activity');
    // It leaves room for the list, also in the smallest window with enlarged text.
    await page.setViewportSize({ width: 564, height: 418 });
    await page.locator('#activity-devices time').scrollIntoViewIfNeeded();
    for (const part of ['.notice', '#activity-devices summary', '#activity-devices time']) assert.ok(await page.inView('#project-activity-dialog ' + part), part);
    // Nothing moves if it does not cover what was just used.
    await page.setViewportSize({ width: 413, height: 307 });
    const before = await page.evaluate(() => {
      const dialog = document.getElementById('project-activity-dialog');
      const copy = document.getElementById('copy-project-activity');
      dialog.scrollTop += copy.getBoundingClientRect().top - dialog.getBoundingClientRect().top - 20;
      copy.focus({ preventScroll: true });
      copy.click();
      return dialog.scrollTop;
    });
    await page.waitForSelector('#project-activity-dialog .notice');
    assert.equal(await page.evaluate(() => document.getElementById('project-activity-dialog').scrollTop), before);
  },

  async 'invite a PC'(page) {
    await page.evaluate(() => { window.catalog.Requests = []; });
    await page.click('#home-project-a');
    await page.click('#toggle-invite');
    // A member that is connected needs no invitation. A history that cannot be saved keeps nobody from inviting.
    await page.evaluate(() => { window.nearby.Error = '주변 기기 이름 기록을 저장할 수 없습니다.'; });
    await page.waitForSelector('#direct-status');
    assert.equal(await page.locator('#direct-targets > li button:visible').count(), 1);
    // Without a LAN, that is the reason why nobody can be found.
    const waiting = await page.evaluate(async () => {
      window.nearby.Listening = false;
      return (await import('/i18n.js')).t('waitingForLan');
    });
    await page.waitForFunction(text => document.getElementById('direct-status').textContent === text, waiting);
    await page.evaluate(() => {
      window.nearby.Listening = true;
      delete window.nearby.Error;
    });
    await page.click('#issue-button');
    await page.waitForSelector('#issued-code');
    await page.click('#copy');
    await page.waitForFunction(() => window.clipboard === 'SW2-example');
    await page.click('#direct-targets button');
    await page.changed(2);
    await page.snap('invite');
    // Another PC has used the code. Its request takes the place of the options.
    await page.focus('#copy');
    await page.evaluate(() => {
      window.sessions = {};
      window.catalog.Requests = [{ Kind: 'join', ProjectID: 'a', DeviceID: 'NEW-PC', Name: 'New PC' }];
    });
    await page.focused('#pending-title');
    assert.ok(await page.isHidden('#invitation'));
    await page.waitForFunction(() => window.spoken.some(text => text.includes('New PC')));
    // A PC that left can return. One that is back as another device cannot.
    await page.evaluate(() => {
      window.catalog.Requests = [];
      const peers = [
        { id: 'OLD-OFFICE', name: 'Office PC', connected: false, nearbyId: 'office' },
        { id: 'OLD-STUDIO', name: 'Studio PC', connected: false, nearbyId: 'studio', replaced: true },
        { id: 'NEW-STUDIO', name: 'Studio PC', connected: true, nearbyId: 'studio' },
      ];
      window.sessions.a = { Sync: { running: true, deviceId: 'THIS-PC', peers } };
    });
    await page.waitForSelector('#peers [data-id="a/OLD-OFFICE"] [data-action="invite"]');
    const state = id => page.textContent(`#peers [data-id="a/${id}"] .record-title .state`);
    assert.ok(await page.isHidden('#peers [data-id="a/OLD-STUDIO"] [data-action="invite"]'));
    assert.notEqual(await state('OLD-STUDIO'), await state('OLD-OFFICE'));
    // The invitation waits above the devices. Whoever sent it from a row far
    // below sees that, and cannot send a second one.
    const again = '#peers [data-id="a/OLD-OFFICE"] [data-action="invite"]';
    await page.setViewportSize({ width: 620, height: 460 });
    await page.evaluate(selector => {
      document.querySelector(selector).scrollIntoView({ block: 'start' });
      window.hold.SendDirectInvitation = [];
    }, again);
    await page.click(again);
    await page.evaluate(() => {
      window.sessions.a.Sent = { Name: 'Office PC', Expires: Date.now() / 1000 + 300 };
      window.release('SendDirectInvitation');
    });
    await page.waitForSelector(again, { state: 'hidden' });
    await page.waitForFunction(() => {
      const [card, main] = ['sent-invitation', 'main'].map(id => document.getElementById(id).getBoundingClientRect());
      return card.top >= main.top && card.bottom <= main.bottom;
    });
    assert.notEqual(await page.evaluate(() => document.activeElement.tagName), 'BODY');
  },

  async 'follow another Manager'(page) {
    await page.evaluate(() => {
      Object.assign(window.catalog.Projects.find(project => project.ID === 'd'), { Role: 'guest', HostID: 'STUDIO-PC' });
      window.catalog.States.d = 'offline';
      window.sessions.d = { ManagerAway: true };
      window.known = { Name: 'Reference', Inviter: 'Office PC', DeviceID: 'OFFICE-PC', Recorded: true, SignsIn: true };
    });
    const keys = await page.evaluate(async () => (await import('/i18n.js')).t('removalSSH'));
    await page.click('#home-project-d');
    await page.waitForSelector('#take-over-project');
    const switchedOff = await page.textContent('#members-hint');
    await page.click('#show-join');
    await page.fill('#code', 'SW2-example');
    // The invitation is for a project that is already here. Nothing is shared
    // before a person has seen who sent it.
    await page.click('[form="join"]');
    await page.waitForSelector('#confirm-dialog[open]');
    // The previous Manager can keep a key that the app did not add.
    assert.ok((await page.textContent('#confirm-dialog')).includes(keys));
    await page.snap('reconnect');
    await page.keyboard.press('Escape');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    assert.equal(await page.inputValue('#code'), 'SW2-example');
    await page.click('[form="join"]');
    await page.click('#confirm-dialog [value="confirm"]');
    await page.waitForSelector('#confirm-reconnect');
    assert.equal(await page.inputValue('#code'), '');
    assert.ok(await page.isVisible('#project'));
    assert.ok(await page.isHidden('#take-over-project'));
    // The current Manager does not wait for the answer.
    assert.ok(await page.isVisible('#reconnect-manager-first'));
    assert.ok(await page.isVisible('#cancel-join-effect'));
    // The question stays on every page until it is answered.
    await page.click('#show-welcome');
    await page.click('#requests [data-id^="deletions/"] button');
    await page.focused('#waiting-state');
    // To disconnect instead also ends what other PCs run here.
    const ends = await page.evaluate(async () => {
      window.catalog.Commands = { d: { 'STUDIO-PC': { name: 'Studio PC', permission: 'allowed' } } };
      return (await import('/i18n.js')).t('removalCommands');
    });
    await page.waitForFunction(text => document.getElementById('keep-deleted-effect').textContent.includes(text), ends);
    await page.snap('deletions');
    // One click is not enough to delete files on every other PC.
    await page.click('#confirm-reconnect');
    await page.focused('#confirm-dialog .secondary');
    await page.keyboard.press('Enter');
    await page.waitForSelector('#confirm-dialog', { state: 'hidden' });
    await page.click('#confirm-reconnect');
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector('#confirm-reconnect', { state: 'hidden' });
    assert.ok(await page.isHidden('#cancel-join-effect'));
    await page.waitForSelector('#requests [data-id^="deletions/"]', { state: 'detached' });
    await page.click('#cancel-join');
    // A Manager that got the request cannot come back without an invitation.
    await page.waitForSelector('#take-over-project');
    assert.notEqual(await page.textContent('#members-hint'), switchedOff);
    await page.evaluate(() => { window.catalog.Devices.d = { Connected: 0, Total: 1, NeedsInvite: true }; });
    await page.click('#show-welcome');
    await page.click('#project-needs [data-id="invite/d"] button');
    // This PC can also become the Manager. The others then need an invitation.
    await page.click('#take-over-project');
    await page.waitForSelector('#confirm-dialog[open]');
    assert.match(await page.textContent('#confirm-dialog'), /Assets/); // This folder could not be checked.
    await page.snap('take-over');
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector('#invite');
    await page.waitForSelector('#take-over-project', { state: 'hidden' });
    await page.snap('new-manager');
    assert.deepEqual(await page.evaluate(() => window.changes), [
      ['ReconnectProject', 'SW2-example', ''], ['ConfirmReconnect', 'd', 2], ['CancelReconnect', 'd'], ['TakeOverProject', 'd'],
    ]);
    // Why a request ended stays on the page until it is closed.
    await page.evaluate(() => { window.sessions.d = { JoinError: 'Manager PC가 다시 연결되어 참여 요청을 취소했습니다' }; });
    await page.waitForSelector('#project-error');
    await page.click('#project-error button');
    await page.waitForSelector('#project-error', { state: 'hidden' });
  },

  async 'return to the Manager'(page) {
    const effect = await page.evaluate(async () => {
      window.known = { Name: 'Reference', Inviter: 'Studio PC', DeviceID: 'STUDIO-PC', Current: true };
      return (await import('/i18n.js')).t('reconnectCurrent', { project: 'Reference' });
    });
    await page.click('#show-join');
    await page.fill('#code', 'SW2-example');
    // The two PCs were apart. Each can still have what the other one deleted.
    await page.click('[form="join"]');
    await page.waitForSelector('#confirm-dialog[open]');
    assert.ok((await page.textContent('#confirm-dialog')).includes(effect));
    await page.snap('return');
    await page.keyboard.press('Escape');
    assert.deepEqual(await page.evaluate(() => window.changes), []);
    // Nothing is left to agree to while they are connected.
    await page.evaluate(() => { window.known.Connected = true; });
    await page.click('[form="join"]');
    await page.waitForSelector('#confirm-reconnect');
    // The Manager that sent the invitation waits for the answer.
    assert.ok(await page.isHidden('#reconnect-manager-first'));
    assert.deepEqual(await page.evaluate(() => window.changes), [['ReconnectProject', 'SW2-example', '']]);
    // This PC is a Manager as well, but nobody has to take over if it leaves.
    const [invites, takesOver, next] = await page.evaluate(async () => {
      const { t } = await import('/i18n.js');
      return [t('keepDeletedManager'), t('removalEffectManager'), t('askForInvite')];
    });
    const effects = await page.textContent('#keep-deleted-effect');
    assert.ok(effects.includes(invites) && !effects.includes(takesOver));
    // The question stays open until sync has ended, so that nothing is sent in between.
    await page.click('#keep-deleted');
    await page.waitForSelector('#sidebar-project-d', { state: 'detached' });
    assert.ok((await page.textContent('#notice')).includes(next));
    assert.deepEqual(await page.evaluate(() => window.changes.slice(1)), [['RemoveProject', 'd']]);
  },

  async 'recover from errors'(page) {
    const ends = await page.evaluate(async () => {
      window.unsent = {};
      window.catalog.Commands = { f: { 'STUDIO-PC': { name: 'Studio PC', permission: 'allowed' } } };
      return (await import('/i18n.js')).t('removalCommands');
    });
    await page.click('#home-project-c');
    await page.waitForSelector('#project-error');
    await page.click('#sync-toggle');
    await page.waitForSelector('#project-error', { state: 'hidden' });
    await page.waitForSelector('#sync-state[data-state="offline"]');
    // The app learns a state when the page reads it. The sidebar shows it as soon
    // as the page does, not after the next regular reading of the list.
    await page.evaluate(() => Object.assign(window.hold, { Status: [], Projects: [] }));
    await page.waitForFunction(() => window.hold.Status.length && window.hold.Projects.length);
    await page.evaluate(async () => {
      window.release('Projects');
      await new Promise(resolve => setTimeout(resolve));
      Object.defineProperty(window.sessions, 'c', { configurable: true, get: () => ({ State: window.catalog.States.c = 'current' }) });
      window.release('Status');
    });
    await page.waitForSelector('#sync-state[data-state="current"]');
    assert.equal(await page.getAttribute('#sidebar-project-c .state', 'data-state'), 'current');
    // It is not up to date while a connected device lacks something.
    await page.evaluate(() => { window.unsent = { 'STUDIO-PC': 3 }; });
    await page.click('#show-welcome');
    await page.waitForSelector('#home-project-c .state[data-state="syncing"]');
    assert.equal(await page.getAttribute('#sidebar-project-c .state', 'data-state'), 'syncing');
    // One folder with a problem does not hide what else happens in a project.
    await page.evaluate(() => { window.catalog.States.a = 'error'; });
    await page.waitForSelector('#sidebar-project-a .state[data-state="error"]');
    await page.waitForSelector('#project-needs [data-id="error/a"]');
    assert.ok(await page.isVisible('#project-needs [data-id="work/a"]'));
    await page.evaluate(() => { window.catalog.States.a = 'syncing'; });
    // What was connected and missing before is not known any more.
    const claims = page.locator('#sync-remaining:visible, #sync-peers:visible, #peers .record-title .state:visible, #folders .state:visible');
    await page.click('#home-project-a');
    await page.waitForSelector('#sync-peers');
    assert.ok(await claims.count() > 3);
    await page.evaluate(() => {
      window.fail.Status = 'status unavailable';
      const change = (DeviceID, Device) => ({ FolderID: 'b0', Folder: 'Artwork', Path: 'draft.md', Time: new Date().toISOString(), DeviceID, Device, AuthorVerified: true });
      window.recent = [change('THIS-PC', 'My PC'), change('STUDIO-PC', 'Studio PC')];
      localStorage.setItem('seen-changes/b', '["an earlier one"]');
    });
    await page.waitForSelector('#sync-state[data-state="unknown"]');
    assert.equal(await claims.count(), 0);
    await page.click('#sidebar-project-b');
    await page.waitForSelector('#project-error');
    assert.ok(await page.isHidden('#project-loading'));
    // The list still knows the project, and that its engine runs without an answer.
    const stop = await page.evaluate(async () => (await import('/i18n.js')).t('stopSync'));
    const toggle = page.locator('#sync-toggle:enabled', { hasText: stop });
    await toggle.waitFor();
    assert.equal(await page.locator('#folders > li').count(), 1);
    assert.equal(await claims.count(), 0);
    assert.ok(await page.isHidden('#toggle-invite'));
    // Which changes come from this PC is open, so none of them stands out. Home may
    // have read them a moment ago, and then the next reading takes ten seconds.
    await page.waitForSelector('#recent-changes button', { timeout: 20000 });
    assert.equal(await page.locator('.new-change').count(), 0);
    // The page follows what changes in the list.
    await page.click('#show-project-settings');
    // A folder that does not exist yet cannot be shown, so the message names the one that is.
    await page.click('#open-storage');
    await page.waitForFunction(() => document.querySelector('#project-settings-dialog .notice').textContent.endsWith('/projects'));
    await page.selectOption('#project-settings-space', 'two');
    await page.changed(2);
    await page.waitForSelector('#project-settings-space[aria-busy]', { state: 'detached' });
    await page.evaluate(() => { window.hold.Status = []; });
    await page.waitForFunction(() => window.hold.Status.length);
    await page.evaluate(() => window.release('Status'));
    assert.equal(await page.inputValue('#project-settings-space'), 'two');
    // The place of new folders is another one now. Reading it takes nothing away.
    const space = await page.locator('#project-settings-space option:checked').textContent();
    assert.ok((await page.textContent('#project-settings-dialog .notice')).includes(space));
    await page.keyboard.press('Escape');
    // This also holds for one that was starting when it was read last.
    await page.evaluate(() => {
      window.fail = {};
      delete window.sessions.c;
      window.catalog.States.c = 'starting';
    });
    await page.click('#sidebar-project-c');
    await page.waitForSelector('#sync-toggle:disabled');
    assert.ok(await page.isHidden('#members-hint')); // It would tell to start sync.
    await page.evaluate(() => { window.fail.Status = 'status unavailable'; window.catalog.States.c = 'unknown'; });
    await toggle.waitFor();
    assert.ok(await page.isHidden('#members-hint'));
    await toggle.click();
    await page.changed(3);
    assert.deepEqual(await page.evaluate(() => window.changes[2]), ['StopProject', 'c']);
    // A request that was approved in the meantime does not wait any more.
    await page.evaluate(() => {
      window.fail = {};
      window.catalog.Joins.push({ ID: 'g', SpaceID: 'one', Name: 'Campaign' });
      window.sessions.g = { State: 'waiting', WaitingID: 'THIS-PC', ApprovalCode: '42', Sync: { running: true } };
    });
    await page.click('#sidebar-project-g');
    await page.waitForSelector('#waiting');
    await page.evaluate(() => {
      window.catalog.Joins.pop();
      window.catalog.Projects.push({ ...window.catalog.Projects[3], ID: 'g', Role: 'guest' });
      window.catalog.States.g = 'unknown';
      window.fail.Status = 'status unavailable';
    });
    await toggle.waitFor();
    assert.ok(await page.isHidden('#waiting'));
    await page.click('#sidebar-project-b');
    await page.waitForSelector('#project-error');
    await page.evaluate(() => { window.fail = {}; });
    await page.click('#project-error button');
    await page.waitForSelector('#project-error', { state: 'hidden' });
    assert.equal(await page.textContent('#project-name'), 'Illustrations');
    await page.waitForFunction(() => document.querySelectorAll('.new-change').length === 1);
    // A join that ended says why until it is dismissed.
    await page.click('#sidebar-project-e');
    await page.waitForSelector('#project-error');
    await page.click('#project-error button');
    await page.waitForSelector('#welcome');
    await page.waitForSelector('#sidebar-project-e', { state: 'detached' });
    // A damaged registration can only be removed.
    await page.click('#home-project-f');
    await page.click('#project-error button');
    assert.ok((await page.textContent('#confirm-effect')).includes(ends));
    await page.click('#confirm-dialog .danger');
    await page.waitForSelector('#welcome');
    await page.waitForSelector('#home-project-f', { state: 'detached' });
    await page.evaluate(() => { window.fail.Projects = 'catalog unavailable'; });
    await page.waitForSelector('#catalog-error');
    await page.evaluate(() => {
      window.fail = {};
      Object.assign(window.catalog, { Projects: [], States: {}, Requests: [] });
    });
    await page.click('#catalog-error button');
    await page.waitForSelector('#home-start');
    await page.snap('empty');
  },

  async 'keep working while something runs'(page) {
    // A late failure from a previous project's poll must never cover the
    // project selected while that request was in flight.
    await page.click('#sidebar-project-b');
    await page.waitForSelector('#project');
    await page.evaluate(() => {
      window.hold.Status = [];
      window.fail.Status = 'late response';
    });
    await page.waitForFunction(() => window.hold.Status.length > 0);
    await page.evaluate(() => { window.held = window.hold.Status; window.fail = {}; delete window.hold.Status; });
    await page.click('#sidebar-project-d');
    await page.waitForSelector('#project');
    await page.evaluate(() => window.held.forEach(answer => answer()));
    assert.equal(await page.textContent('#project-name'), 'Reference');
    assert.ok(await page.isHidden('#project-error'));
    // A start that takes a while blocks only its own project.
    await page.evaluate(() => { window.hold.OpenProject = []; });
    await page.click('#sync-toggle');
    await page.waitForSelector('#sync-toggle[aria-busy="true"][aria-disabled="true"]');
    await page.focused('#sync-toggle');
    await page.click('#show-project-settings');
    await page.focus('#project-settings-space');
    await page.keyboard.press('ArrowDown');
    assert.equal(await page.inputValue('#project-settings-space'), 'two');
    await page.keyboard.press('Escape');
    await page.click('#sidebar-project-a');
    await page.click('#sync-toggle:not([aria-disabled])');
    await page.changed(1);
    await page.evaluate(() => window.release('OpenProject'));
    await page.changed(2);
    assert.deepEqual(await page.evaluate(() => window.changes.map(([method, id]) => [method, id])), [['StopProject', 'a'], ['OpenProject', 'd']]);
    assert.equal(await page.textContent('#project-name'), 'Product workspace');
    // What ends later leaves the page alone that someone has opened since.
    await page.evaluate(() => { window.hold.StopProject = []; });
    await page.click('#sidebar-project-e');
    await page.click('#project-error button');
    await page.click('#show-create');
    await page.evaluate(() => window.release('StopProject'));
    await page.waitForSelector('#sidebar-project-e', { state: 'detached' });
    assert.ok(await page.isVisible('#create-panel'));
  },

  async 'disconnect a project'(page) {
    // An answer that comes late never leads on in the settings of another project.
    await page.evaluate(() => { window.hold.ProjectLocalCopy = []; });
    await page.click('#sidebar-project-a');
    await page.click('#show-project-settings');
    await page.click('#remove-project');
    await page.keyboard.press('Escape');
    await page.evaluate(() => { window.sessions.b = { SSHApproved: true }; });
    await page.click('#sidebar-project-b');
    await page.click('#show-project-settings');
    await page.evaluate(() => window.release('ProjectLocalCopy'));
    await page.click('#remove-project:not([aria-busy])');
    await page.waitForSelector('#remove-project-dialog[open]');
    assert.match(await page.textContent('#remove-project-description'), /Illustrations/);
    // Another PC could still sign in to this one with a key that the app did not add.
    assert.match(await page.textContent('#remove-project-ssh'), /SSH/);
    await page.locator('#recycle-after-disconnect').check({ force: true });
    await page.snap('disconnect');
    await page.evaluate(() => { window.hold.RemoveProject = []; });
    await page.click('#confirm-project-removal');
    // The dialog knows what it is working on. It stays however often someone
    // presses Escape, and offers no "Cancel" that would not cancel anything.
    for (let i = 0; i < 6; i++) await page.keyboard.press('Escape');
    assert.ok(await page.isVisible('#remove-project-dialog'));
    assert.equal(await page.locator('#remove-project-dialog button:visible').count(), 1);
    await page.evaluate(() => window.release('RemoveProject'));
    await page.waitForSelector('#remove-project-dialog', { state: 'hidden' });
    await page.waitForSelector('#sidebar-project-b', { state: 'detached' });
    assert.ok(await page.isVisible('#welcome'));
    assert.deepEqual(await page.evaluate(() => window.changes), [['RemoveProject', 'b'], ['RecycleLocalCopy', { Path: '/copies/b', Identity: 'b' }]]);
    // Nobody receives what changes on a Manager that is stopped.
    await page.click('#sidebar-project-d');
    await page.click('#show-project-settings');
    await page.click('#remove-project');
    await page.waitForSelector('#remove-project-manager:not([hidden])');
    const [unknown, unsent, uncounted, more, sending] = await page.evaluate(() => import('/i18n.js').then(({ t }) => {
      window.catalog.States.a = 'current';
      return [t('removalUnknown'), t('removalUnsent', { count: '3' }), t('removalUncounted'), t('removalMore'), t('about-sending')];
    }));
    assert.ok((await page.textContent('#remove-project-effect')).includes(unknown));
    await page.click('#cancel-remove-project');
    // The device that is connected to this Manager still lacks something.
    await page.click('#sidebar-project-a');
    await page.waitForFunction(text => document.getElementById('sync-about').textContent.includes(text), sending);
    await page.click('#show-project-settings');
    await page.click('#remove-project');
    await page.waitForSelector('#remove-project-manager:not([hidden])');
    assert.ok((await page.textContent('#remove-project-effect')).includes(unsent));
    await page.click('#cancel-remove-project');
    // It has everything that was counted. What is in a folder is not counted before it was read.
    for (const [count, State, warnings] of [[0, 'idle', []], [0, 'scanning', [uncounted]], [3, 'scanning', [unsent, more]]]) {
      await page.evaluate(async ([count, State]) => {
        window.unsent = { 'STUDIO-PC': count };
        delete window.sessions.a;
        const state = await window.desktop('Status', ['a']);
        state.Sync.folders[1].State = State;
        window.sessions.a = state;
        document.dispatchEvent(new Event('visibilitychange')); // Counts again at once.
      }, [count, State]);
      await page.waitForFunction(([text, sends]) => document.getElementById('sync-about').textContent.includes(text) === sends, [sending, count > 0]);
      if (State !== 'idle') await page.waitForSelector('#folders [data-id="a/a1"] [data-state="scanning"]');
      await page.click('#show-project-settings');
      await page.click('#remove-project');
      await page.waitForSelector('#remove-project-manager:not([hidden])');
      const effect = await page.textContent('#remove-project-effect');
      assert.deepEqual([unknown, unsent, uncounted, more].filter(text => effect.includes(text)), warnings);
      await page.click('#cancel-remove-project');
    }
  },

  async 'create a project'(page) {
    await page.click('#show-create');
    await page.focused('#name');
    await page.click('#create-project');
    await page.waitForSelector('#name-error');
    await page.waitForSelector('#choose-folder-error');
    await page.fill('#name', 'Brand refresh');
    await page.waitForSelector('#name-error', { state: 'hidden' });
    // The new space is chosen, also if the next regular reading of the list
    // overtakes the one after the change.
    await page.click('#add-space');
    await page.fill('#space-name', 'Campaigns');
    await page.evaluate(() => { window.hold.Projects = []; });
    await page.click('#space-dialog .dialog-footer [type="submit"]');
    await page.waitForFunction(() => window.hold.Projects.length > 1);
    await page.evaluate(() => window.hold.Projects.shift()());
    await page.evaluate(() => window.release('Projects'));
    await page.waitForSelector('#space-dialog', { state: 'hidden' });
    assert.equal(await page.inputValue('#create-space'), 'new-space');
    await page.click('#choose-folder');
    await page.click('#add-folder-form [type="submit"]');
    assert.notEqual(await page.evaluate(() => document.getElementById('new-folder-name').validationMessage), '');
    await page.fill('#new-folder-name', '   ');
    await page.keyboard.press('Enter');
    assert.ok(await page.isVisible('#new-folder-name'));
    assert.equal(await page.locator('#selected-folders > li').count(), 0);
    await page.fill('#new-folder-name', 'Drafts');
    await page.keyboard.press('Enter');
    await page.waitForFunction(() => document.querySelector('#selected-folders .path')?.textContent === '/projects/Brand refresh/Drafts');
    await page.evaluate(() => { window.chosen = '/library/Logos'; });
    await page.click('#choose-folder');
    await page.click('#link-existing-folder');
    await page.click('#selected-folders [data-id="/library/Logos"] [data-action="open"]');
    await page.waitForFunction(() => window.opened === '/library/Logos');
    assert.equal(await page.locator('#selected-folders [data-action="open"]:visible').count(), 1);
    await page.snap('create');
    await page.click('#selected-folders [data-id="/library/Logos"] [data-action="remove"]');
    await page.click('#create-project');
    await page.waitForSelector('#project');
    assert.equal(await page.textContent('#project-name'), 'Brand refresh');
    // Nobody shares the new project yet, so inviting a PC comes next.
    await page.waitForSelector('#invite');
    await page.snap('created');
    // A code in there may be on its way already, whatever happens to a folder.
    await page.evaluate(() => {
      const folders = [{ ID: 'new0', State: 'missing', Error: '폴더를 찾을 수 없습니다' }];
      window.sessions.new = { State: 'error', Sync: { running: true, deviceId: 'THIS-PC', lan: [], folders } };
    });
    await page.waitForSelector('#project-error');
    assert.ok(await page.isVisible('#invite'));
    assert.deepEqual(await page.evaluate(() => window.changes),
      [['SaveProjectSpace', '', 'Campaigns'], ['CreateProjectWithFolders', 'new-space', 'Brand refresh', [], ['Drafts'], '']]);
  },

  async 'arrange spaces and change settings'(page) {
    const names = () => page.locator('#projects > li h3 span').allTextContents();
    await page.locator('#projects > li:nth-child(2) .space-heading button').press('Alt+ArrowUp');
    assert.deepEqual(await names(), ['Studio', 'Design', 'Archive']);
    // Only an empty space can be removed.
    await page.click('#projects > li:nth-child(1) .space-heading button');
    assert.ok(await page.isHidden('#remove-space'));
    await page.keyboard.press('Escape');
    await page.click('#projects > li:nth-child(3) .space-heading button');
    await page.click('#remove-space');
    await page.waitForSelector('#space-dialog:not([open])', { state: 'attached' });
    assert.deepEqual(await names(), ['Studio', 'Design']);
    assert.notEqual(await page.evaluate(() => document.activeElement.tagName), 'BODY');
    await page.click('#show-settings');
    await page.waitForSelector('#update-current-version');
    await page.fill('#settings-query', 'moonlight');
    assert.equal(await page.locator('.settings-row:visible').count(), 1);
    await page.snap('settings');
    await page.keyboard.press('Escape');
    assert.equal(await page.inputValue('#settings-query'), '');
    await page.keyboard.press('Escape');
    await page.focused('#show-settings');
    await page.keyboard.press('Control+b');
    assert.ok(await page.locator('#workspace-sidebar').evaluate(node => node.inert));
  },

  async 'work without a mouse'(page) {
    // One key leads past all the projects in the sidebar, and back to the open one.
    await page.click('#sidebar-project-b');
    await page.waitForSelector('#project');
    await page.keyboard.press('F6');
    await page.focused('#show-project-settings');
    await page.keyboard.press('Tab');
    await page.focused('#show-cluster');
    await page.keyboard.press('F6');
    await page.focused('#sidebar-project-b');
    await page.click('#show-settings');
    await page.keyboard.press('F6');
    await page.focused('#settings-query');
    await page.keyboard.press('F6');
    await page.focused('#settings-sidebar [aria-current]');
    await page.keyboard.press('Escape');
    // A folded sidebar still has the way to Home.
    await page.keyboard.press('Control+b');
    await page.locator('#show-project-settings').focus();
    await page.keyboard.press('F6');
    await page.focused('#show-welcome');
    await page.keyboard.press('Control+b');
    // A larger size stays for the next start.
    await page.keyboard.press('Control+=');
    await page.keyboard.press('Control++');
    assert.equal(await page.evaluate(() => window.zoom), 1.25);
    await page.keyboard.press('Control+-');
    await page.reload();
    await page.waitForFunction(() => window.zoom === 1.1);
    await page.keyboard.press('Control+0');
    assert.equal(await page.evaluate(() => window.zoom), 1);
    // A larger size can fold the sidebar in which somebody is.
    await page.focus('#sidebar-project-a');
    await page.setViewportSize({ width: 645, height: 457 });
    await page.focused('#toggle-sidebar');
    // The largest size leaves this much of a small window, and nothing is out of
    // reach for a wheel, which cannot scroll everything that a script can.
    const reach = async (part, x, y) => {
      const isInView = () => page.evaluate(query => {
        const { left, top, right, bottom } = document.querySelector(query).getBoundingClientRect();
        return left >= 0 && top >= 0 && right <= innerWidth && bottom <= innerHeight;
      }, part);
      await page.mouse.move(100, 128);
      for (let turn = 0; turn < 10 && !await isInView(); turn++) {
        await page.mouse.wheel(x, y); // It scrolls the list of projects first.
        await page.waitForTimeout(100);
      }
      assert.ok(await isInView(), part);
    };
    await page.setViewportSize({ width: 320, height: 256 });
    await page.waitForSelector('.sidebar-collapsed');
    await page.keyboard.press('Control+b');
    await page.click('#add-space');
    await page.waitForSelector('#space-dialog[open]');
    await page.keyboard.press('Escape');
    // A question is read from its start, although the focus is on its last line.
    await page.evaluate(() => { import('/ui.js').then(({ confirmChange }) => confirmChange({ action: 'Remove', name: 'Campaign', effect: ['What it does. '.repeat(30)] })); });
    await page.focused('#confirm-dialog .secondary');
    assert.ok(await page.inView('#confirm-title'));
    await reach('#confirm-dialog .secondary', 0, 100);
    await page.keyboard.press('Escape');
    await reach('#show-settings', 0, 1000);
    await reach('#main', 1000, 0);
    await page.click('#show-settings');
    await page.waitForSelector('#settings-query');
  },
};

(async () => {
  const browser = await chromium.launch({ channel: process.env.UI_BROWSER || 'chrome' });
  const jobs = ['ko', 'en', 'ja', 'zh-Hans'].flatMap(language => Object.entries(flows).map(([name, flow]) => ({ language, name, flow })));
  const failures = [];
  const run = async () => {
    for (let job; (job = jobs.shift());) {
      const page = await openWindow(browser, job.language);
      try {
        await job.flow(page);
        assert.deepEqual(page.errors, []);
      } catch (error) {
        failures.push(`${job.language}, ${job.name}: ${error.message}\n${page.errors.join('\n')}`);
      }
      await page.close();
    }
  };
  try {
    await Promise.all(Array.from({ length: 6 }, run));
  } finally {
    await browser.close();
  }
  if (failures.length) throw new Error(failures.join('\n'));
  console.log('The window passed in all four languages.');
})().catch(error => { console.error(error.message); process.exitCode = 1; });
