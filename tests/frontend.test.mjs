import assert from 'node:assert/strict';
import { readFile, readdir } from 'node:fs/promises';
import test from 'node:test';
import { appErrors } from '../frontend/app-errors.js';
import { agentName, clusterRows } from '../frontend/cluster.js';
import { dateFormat, fileSize, setLocale, timeAgo, translateError } from '../frontend/i18n.js';
import { createLastRunning } from '../frontend/last-running.js';
import { messages } from '../frontend/messages.js';
import { canManage, filterProjects, isSyncing, missingAt, projectItems, projectNeeds } from '../frontend/project.js';
import { countWork, currentWork, lastFinished, workFilters, workState } from '../frontend/work.js';

const frontend = new URL('../frontend/', import.meta.url);
const internal = new URL('../internal/', import.meta.url);
const read = (name, folder = frontend) => readFile(new URL(name, folder), 'utf8');

test('the cluster distinguishes worker IDs, PCs and public profiles', () => {
  const profile = { tool: 'Codex', account_alias: 'blue' };
  const row = { folder_id: 'src', device_id: 'a', device: 'Studio', agent: 'Codex', profile, readiness: 'ready' };
  const board = {
    work: [{ ...row, kind: 'task' }, { kind: 'handoff', worker_profile: profile, action: 'reply_handoff', folder_id: 'docs' }],
    workers: [
      { ...row, id: '1' }, { ...row, id: '2', profile: { ...profile, account_alias: 'green' } },
      { ...row, id: '3', device_id: 'b', readiness: 'stale' }, { ...row, id: '4', device_id: 'b', service: 'review' },
      { ...row, id: '5', device_id: '', local: true }, { ...row, id: '6', service: 'verify' },
    ],
  };
  assert.equal(agentName('Codex', profile), 'Codex · blue');
  assert.equal(agentName('UI / Codex', profile), 'Codex · blue · UI');
  assert.equal(agentName('Old client'), 'Old client');
  const { devices, options } = clusterRows(board, '', '', 'all');
  assert.deepEqual(devices.map(device => device.offers.length), [3, 2, 1]);
  assert.deepEqual(options.ready.map(worker => worker.id), ['1', '2']);
  assert.equal(clusterRows(board, 'src', 'BLUE codex', 'ready').devices[0].offers.length, 1);
  assert.equal(clusterRows(board, 'docs', 'blue', 'action').work.length, 1);
  assert.equal(clusterRows(board, 'src', 'blue', 'action').work.length, 0);
});

test('a filtered agent keeps its host’s latest resource warning, even from another service', () => {
  const host = { device: 'Workstation', device_id: 'studio', readiness: 'ready' };
  const board = { work: [], workers: [
    { ...host, id: 'reader', agent: 'Reviewer', resources: { sampled_at: '2026-01-01T00:01:00Z', available_memory_mib: 8192 } },
    { ...host, id: 'service', service: 'verify', resources: { sampled_at: '2026-01-01T00:02:00Z', available_memory_mib: 1024 }, short_of: ['memory'] },
    { ...host, id: 'older', readiness: 'stale', resources: { sampled_at: '2026-01-01T00:03:00Z' }, short_of: ['cpu'] },
    { ...host, id: 'other', device_id: 'another', resources: { sampled_at: '2026-01-01T00:04:00Z' }, short_of: ['cpu'] },
  ] };
  const { devices } = clusterRows(board, '', 'reviewer', 'ready');
  assert.equal(devices.length, 1);
  assert.deepEqual(devices[0].shortOf, ['memory']);
  assert.equal(devices[0].resources.available_memory_mib, 1024);
  assert.deepEqual(devices[0].offers.map(o => o.id), ['reader']);
});

test('session branches keep their origin across filtering and incomplete sync', () => {
  const session = { root_id: 'root', root_title: 'Campaign', parent_id: 'parent', depth: 2 };
  const board = { work: [], workers: [], sessions: [{ id: 'kid', title: 'Review', session, folder_id: 'a' }] };
  const view = (folder, query) => clusterRows(board, folder, query, 'tree').work;
  assert.deepEqual(view('', '').map(row => row.id), ['root', 'kid']);
  assert.ok(view('a', 'Review')[1].missing);
  assert.deepEqual(view('b', ''), []);
  board.sessions.push({ id: 'parent', folder_id: 'a', session: { ...session, parent_id: 'root', depth: 1 } });
  assert.deepEqual(view('a', 'review').map(row => row.depth), [0, 1, 2]);
});

const catalog = {
  Spaces: [{ ID: 'one', Name: 'Design' }, { ID: 'two', Name: 'Studio' }],
  Projects: [
    { ID: 'a', SpaceID: 'one', Project: { Name: 'Example', Folders: [{ Name: 'Assets' }] } },
    { ID: 'b', SpaceID: 'one', LocalName: '샘플', Project: { Name: 'Original' } },
    { ID: 'c', SpaceID: 'two', Project: { DisplayName: 'Display', Name: 'Another' } },
  ],
  States: { a: 'current', b: 'waiting', c: 'error', d: 'waiting', e: 'error' },
  Reasons: { c: 'ended' }, Devices: { a: { Connected: 1, Total: 2 } },
  Joins: [
    { ID: 'b', SpaceID: 'one' }, { ID: 'd', SpaceID: 'two', Name: '' },
    { ID: 'e', SpaceID: 'two', Name: 'Invited', Reason: 'expired' },
  ],
  Requests: [{ Kind: 'join', ProjectID: 'a' }, { Kind: 'ssh', ProjectID: 'c' }], FileConflicts: { b: [{}, {}] },
  Unreadable: [{ ID: 'f', File: 'f.json', Reason: 'damaged' }],
};

test('home and sidebar agree on registered, rejoining and pending projects', () => {
  const items = projectItems(catalog, 'Pending', 'Unreadable');
  assert.deepEqual(items.map(i => [i.name, i.space, i.state, i.reason]), [
    ['Example', 'Design', 'current', ''], ['샘플', 'Design', 'waiting', ''], ['Display', 'Studio', 'error', 'ended'],
    ['Pending', 'Studio', 'waiting', ''], ['Invited', 'Studio', 'error', 'expired'], ['Unreadable', '', 'error', 'damaged'],
  ]);
  // What waits for somebody does not hide how the sync is doing.
  assert.deepEqual(items.map(i => [i.requests, i.conflicts]), [[1, 0], [0, 2], [1, 0], [0, 0], [0, 0], [0, 0]]);
  assert.deepEqual(items[0].devices, { Connected: 1, Total: 2 });
  assert.deepEqual(projectItems({ Projects: null, States: null, Joins: null }, 'Pending'), []);
  assert.equal(projectItems({ ...catalog, States: {} }, 'Pending')[1].state, 'stopped');
});

test('a project is up to date once the connected devices have its changes too', () => {
  const state = now => projectItems(catalog, 'Pending', 'Unreadable', () => now)[0].state;
  assert.equal(state({ unsent: { STUDIO: 0, NOTEBOOK: 0 } }), 'current');
  assert.equal(state({ unsent: { STUDIO: 0, NOTEBOOK: 3 } }), 'syncing');
  // The last count holds if the engine is too busy for another.
  assert.equal(state({ unsent: { NOTEBOOK: 3 }, unsentFailed: true }), 'syncing');
  assert.equal(state({ unsent: {} }), 'current');
  // "Nothing is missing" ends with the next change on this PC, and without a connection.
  const missing = (connected, now) => missingAt({ id: 'NOTEBOOK', connected }, { Sequence: 7 }, now);
  assert.equal(missing(true, { unsent: { NOTEBOOK: 0 }, unsentAt: 7 }), 0);
  for (const now of [{}, { unsent: {}, unsentAt: 7 }, { unsent: { NOTEBOOK: 0 }, unsentAt: 6 }, { unsent: { NOTEBOOK: 0 }, unsentAt: null }, { unsent: { NOTEBOOK: 0 }, unsentAt: 7, unsentFailed: 'busy' }]) {
    assert.equal(missing(true, now), undefined);
  }
  assert.equal(missing(false, { unsent: { NOTEBOOK: 0 }, unsentAt: 7 }), undefined);
  assert.equal(missing(true, { unsent: { NOTEBOOK: 3 }, unsentAt: 6, unsentFailed: 'busy' }), 3);
  // Counts from before do not hide that something is wrong or stopped.
  const all = projectItems(catalog, 'Pending', 'Unreadable', () => ({ unsent: { NOTEBOOK: 3 } }));
  assert.deepEqual(all.map(item => item.state), ['syncing', 'waiting', 'error', 'waiting', 'error', 'error']);
  assert.deepEqual(all.filter(isSyncing).map(({ id }) => id), ['a']);
  // One folder with a problem does not end the sync, and a start is no sync yet.
  const items = states => projectItems({ ...catalog, States: states, Devices: { a: { Connected: 0, Total: 0 } } }, 'Pending', 'Unreadable');
  assert.deepEqual([{ a: 'error' }, { a: 'unknown' }, { a: 'starting' }].map(states => isSyncing(items(states)[0])), [true, true, false]);
  assert.ok(projectNeeds(items({ a: 'error' }), () => 3).some(({ id }) => id === 'work/a'));
});

test('a project needs somebody once for each kind of problem', () => {
  const needs = projectNeeds(projectItems(catalog, 'Pending', 'Unreadable'), id => id === 'a' ? 3 : 0);
  assert.deepEqual(needs.map(({ id, count }) => [id, count]), [
    ['error/c', 1], ['error/e', 1], ['error/f', 1], ['conflicts/b', 2], ['work/a', 3],
  ]);
  // A guest without a valid invitation waits for more than a PC that is away.
  const guest = (Role, state) => projectItems({
    ...catalog, Projects: [{ ...catalog.Projects[0], Role }], States: { a: state }, Devices: { a: { Connected: 0, Total: 1, NeedsInvite: true } },
  }, 'Pending', 'Unreadable');
  const kinds = items => projectNeeds(items, () => 0).filter(({ item }) => item.id === 'a').map(({ kind }) => kind);
  assert.deepEqual(kinds(guest('guest', 'offline')), ['invite']);
  assert.deepEqual(kinds(guest('guest', 'error')), ['error']);
  assert.deepEqual(kinds(guest('host', 'offline')), []);
  // The last known tasks of a stopped project call nobody.
  const stopped = projectItems({ ...catalog, States: {}, Devices: {} }, 'Pending', 'Unreadable');
  assert.deepEqual(projectNeeds(stopped, () => 3).map(({ id }) => id), ['error/f', 'conflicts/b']);
});

test('a PC manages the projects that it created or took over', () => {
  assert.deepEqual([{ Role: 'host' }, { Role: 'guest', Manages: true }, { Role: 'guest' }, undefined].map(canManage), [true, true, false, false]);
});

test('search combines normalized words across folders, names and spaces', () => {
  const items = projectItems({ ...catalog, Unreadable: null }, 'Pending');
  const ids = query => filterProjects(items, query, 'ko').map(item => item.id);
  assert.deepEqual(ids(' ＡＳＳＥＴＳ  example  Design'), ['a']);
  assert.deepEqual(ids('샘플'.normalize('NFD')), ['b']);
  assert.deepEqual(ids('original'), []);
  assert.deepEqual(ids('studio'), ['c', 'd', 'e']);
  assert.deepEqual(ids('  '), ['a', 'b', 'c', 'd', 'e']);
});

test('projects that ran when the app ended are offered again', t => {
  let stored = null;
  globalThis.localStorage = { getItem: () => stored, setItem: (key, value) => { stored = value; } };
  t.after(() => { delete globalThis.localStorage; });
  const all = { a: 'stopped', b: 'stopped', c: 'stopped' };
  const start = (...before) => {
    const lastRunning = createLastRunning();
    const offered = states => lastRunning.update(Object.entries(states).map(([id, state]) => ({ id, state }))).map(({ id }) => id);
    for (const states of [all, ...before]) assert.deepEqual(offered(states), [], 'before the app has started what it starts by itself');
    lastRunning.begin();
    return { offered, dismiss: lastRunning.dismiss };
  };
  // Versions up to 1.0.13 kept no record, so any stopped project may have run.
  let window = start();
  assert.deepEqual(window.offered({ ...all, c: 'current' }), ['a', 'b']);
  window = start();
  assert.deepEqual(window.offered({ ...all, c: 'current' }), ['a', 'b'], 'nobody has answered yet');
  window.dismiss();
  assert.deepEqual(window.offered(all), []);
  window = start();
  assert.deepEqual(window.offered({ ...all, a: 'current', b: 'offline' }), []);
  // Somebody who stops a project here knows about it.
  assert.deepEqual(window.offered({ ...all, a: 'current' }), []);
  window = start();
  assert.deepEqual(window.offered(all), ['a']);
  // It stays an open question until somebody answers it.
  window = start();
  assert.deepEqual(window.offered(all), ['a']);
  window.dismiss();
  assert.deepEqual(window.offered(all), []);
  assert.deepEqual(start().offered(all), []);
  window = start();
  window.offered({ ...all, b: 'syncing' });
  window = start();
  assert.deepEqual(window.offered({ ...all, b: 'starting' }), []);
  // Somebody can also stop a project while the app still starts the others.
  stored = '["a","b"]';
  window = start({ ...all, a: 'current', b: 'starting' }, { ...all, b: 'starting' });
  assert.deepEqual(window.offered({ ...all, b: 'current' }), []);
  // The app can end before it has started all of them.
  start({ ...all, a: 'current' });
  assert.deepEqual(start().offered(all), ['a', 'b']);
  // A damaged entry in the storage is no reason to show nothing.
  for (const damaged of ['{', '{}', '"abc"', 'true']) {
    stored = damaged;
    assert.deepEqual(start().offered(all), []);
  }
});

test('work needs attention where somebody can do something about it', () => {
  const now = Date.parse('2026-12-23T12:00:00Z');
  const hoursAgo = hours => new Date(now - hours * 60 * 60 * 1000).toISOString();
  const check = work => {
    const state = workState(work, now);
    assert.equal(state.attention, Boolean(state.help));
    assert.equal(state.tone === 'request', state.attention);
    assert.ok(messages[state.label] && (!state.help || messages[state.help]), state.help);
    return [state.label, state.help || state.tone, Object.keys(workFilters).filter(filter => workFilters[filter](state)).slice(1).join()];
  };
  const asked = { kind: 'completion', task_revision: 2 };
  const task = { status: 'working', revision: 2, updated_at: hoursAgo(1), note: 'Halfway' };
  const own = { ...task, can_complete: true };
  assert.deepEqual(check(task), ['work-working', 'working', 'working']);
  assert.deepEqual(check({ ...task, questions: [asked] }), ['taskCheckingOwner', 'waiting', 'working']);
  assert.deepEqual(check({ ...own, questions: [asked] }), ['duty-answer', 'help-question', 'issue']);
  // Nobody waits for the answer to a question that Syncworking asked by itself.
  assert.deepEqual(check({ ...own, questions: [{ ...asked, automatic: true }] }), ['taskCheckingOwner', 'waiting', 'working']);
  // An earlier check says nothing about the current report.
  assert.deepEqual(check({ ...own, questions: [{ ...asked, task_revision: 1 }] }), ['work-working', 'working', 'working']);
  const answer = { answer: { outcome: 'working' } };
  assert.deepEqual(check({ ...own, questions: [{ ...asked, ...answer }], completion_review: answer.answer }), ['taskOwnerWorking', 'working', 'working']);
  // A review that found too little is over, although the owner can still answer.
  const review = { ...asked, automatic: true, answer: { outcome: 'unknown', source: 'claude' } };
  assert.deepEqual(check({ ...own, questions: [review], completion_review: review.answer }), ['taskEvidencePending', 'waiting', 'working']);
  // A further question to the owner is still open.
  assert.deepEqual(check({ ...task, questions: [review, {}], completion_review: review.answer }), ['taskAnswerPending', 'waiting', 'working']);
  // An agent between two turns is nothing unusual. One that is silent for a day is.
  assert.deepEqual(check({ ...own, needs_confirmation: true, awaiting_report: true }), ['taskAwaitingReport', 'waiting', 'working']);
  assert.deepEqual(check({ ...own, needs_confirmation: true, updated_at: hoursAgo(25) }), ['duty-silent', 'help-silent', 'issue']);
  // Its agent has just confirmed that the work goes on.
  assert.deepEqual(check({ ...own, updated_at: hoursAgo(25), completion_review: { outcome: 'working' } }), ['taskOwnerWorking', 'working', 'working']);
  assert.deepEqual(check({ ...task, needs_confirmation: true, updated_at: hoursAgo(25) }), ['taskUnconfirmed', 'waiting', 'working']);
  // Another PC may only be switched off for the weekend.
  assert.deepEqual(check({ ...task, needs_confirmation: true, updated_at: hoursAgo(72), can_close: true }), ['taskUnconfirmed', 'waiting', 'working']);
  assert.deepEqual(check({ ...task, needs_confirmation: true, updated_at: hoursAgo(8 * 24), can_close: true }), ['duty-close', 'help-close', 'issue']);
  assert.deepEqual(check({ ...own, needs_confirmation: true, updated_at: hoursAgo(25), note: '', provisional: true }), ['taskUnconfirmed', 'waiting', 'working']);
  assert.deepEqual(check({ status: 'completed', completion_review: { outcome: 'closed' } }), ['taskClosed', 'completed', 'finished']);

  const job = { state: 'working', updated_at: hoursAgo(1) };
  const [requester, worker] = [{ local_requester: true }, { local_worker: true }];
  assert.deepEqual(check(job), ['work-working', 'working', 'working']);
  assert.deepEqual(check({ ...job, app_step: { status: 'error' } }), ['appScriptError', 'working', 'working']);
  assert.deepEqual(check({ ...job, state: 'requested' }), ['work-requested', 'waiting', 'working']);
  assert.deepEqual(check({ ...job, ...worker, state: 'requested' }), ['duty-accept', 'help-accept', 'issue']);
  // A program starts by itself.
  assert.deepEqual(check({ ...job, ...worker, state: 'requested', service: 'compute.render' }), ['work-requested', 'waiting', 'working']);
  assert.deepEqual(check({ ...job, state: 'waiting' }), ['work-waiting', 'waiting', 'working']);
  assert.deepEqual(check({ ...job, state: 'waiting', inputs_changed: true }), ['work-waiting', 'waiting', 'working']);
  assert.deepEqual(check({ ...job, ...requester, state: 'waiting', inputs_changed: true }), ['duty-inputs', 'help-inputs', 'issue']);
  // A question goes back and forth until the work can go on.
  const question = { ...job, state: 'issue' };
  assert.deepEqual(check({ ...question, ...worker }), ['workIssueElsewhere', 'waiting', 'working']);
  assert.deepEqual(check({ ...question, ...requester }), ['duty-answer', 'help-reply', 'issue']);
  assert.deepEqual(check({ ...question, ...worker, replied: true }), ['duty-accept', 'help-accept', 'issue']);
  assert.deepEqual(check({ ...question, ...requester, replied: true }), ['workIssueElsewhere', 'waiting', 'working']);
  // The PC that does the work settles what stops a program there.
  const stopped = { ...question, service: 'compute.render', code: 'issue.review' };
  assert.deepEqual(check({ ...stopped, ...worker }), ['work-issue', 'help-issue.review', 'issue']);
  assert.deepEqual(check({ ...stopped, ...requester }), ['workIssueElsewhere', 'waiting', 'working']);
  // A failure needs a look on the PC that asked, for a day.
  assert.deepEqual(check({ ...job, state: 'failed' }), ['work-failed', 'failed', 'finished']);
  assert.deepEqual(check({ ...job, ...requester, state: 'failed' }), ['work-failed', 'help-failed', 'issue']);
  assert.deepEqual(check({ ...job, ...requester, state: 'failed', updated_at: hoursAgo(25) }), ['work-failed', 'failed', 'finished']);
  assert.deepEqual(check({ ...job, ...requester, state: 'cancelled' }), ['work-cancelled', 'cancelled', 'finished']);
  assert.deepEqual(check({ ...job, state: 'of a newer version', status: 'working' }), ['work-working', 'working', 'working']);
});

test('every place counts the same work', () => {
  const ago = hours => new Date(Date.now() - hours * 3600000).toISOString();
  const answer = {
    tasks: [
      { id: 'running', status: 'working', updated_at: ago(1) },
      { id: 'silent', status: 'working', updated_at: ago(30), needs_confirmation: true, can_complete: true, note: 'Halfway' },
      { id: 'done', status: 'completed', updated_at: ago(2) }, { id: 'old', status: 'completed', updated_at: ago(30) },
    ],
    handoffs: [{ id: 'failed', state: 'failed', updated_at: ago(3), local_requester: true }],
  };
  const all = answer.tasks.length + answer.handoffs.length;
  assert.deepEqual(['all', 'working', 'issue', 'finished'].map(filter => countWork(answer, filter)), [all, 1, 2, 2]);
  assert.deepEqual(currentWork(answer).map(({ id }) => id), ['failed', 'silent', 'running']);
  assert.equal(lastFinished(answer), 1);
  assert.equal(countWork(undefined, 'issue') + lastFinished(undefined), 0);
});

test('times read as how long ago something happened', t => {
  t.after(() => setLocale('ko'));
  // Days follow the calendar of this PC: on Thursday morning, Tuesday was not yesterday.
  const now = new Date(2026, 11, 24, 9).getTime();
  const at = (...time) => timeAgo(new Date(2026, 11, ...time).toISOString(), now);
  const texts = language => {
    setLocale(language);
    return [at(24, 8, 59, 30), at(24, 8, 1), at(24, 6), at(23, 23), at(23, 8), at(22, 10), at(18, 10)];
  };
  assert.deepEqual(texts('ko'), ['방금', '59분 전', '3시간 전', '10시간 전', '어제', '그저께', '6일 전']);
  assert.deepEqual(texts('en'), ['just now', '59 minutes ago', '3 hours ago', '10 hours ago', 'yesterday', '2 days ago', '6 days ago']);
  // Neither an old time nor one from a clock that is far ahead is "ago".
  for (const time of [[16, 9], [24, 9, 30]]) assert.match(at(...time), /2026/);
  assert.equal(at(24, 9, 1), 'just now');
});

test('cached formats follow the selected language and time precision', () => {
  for (const language of ['ko', 'en', 'ja', 'zh-Hans', 'ko']) {
    setLocale(language);
    assert.equal(dateFormat().resolvedOptions().locale, new Intl.DateTimeFormat(language).resolvedOptions().locale);
    assert.equal(dateFormat().resolvedOptions().timeStyle, 'short');
    assert.equal(dateFormat('medium').resolvedOptions().timeStyle, 'medium');
    const size = new Intl.NumberFormat(language, { style: 'unit', unit: 'kilobyte', unitDisplay: 'narrow', maximumFractionDigits: 1 });
    assert.equal(fileSize(1536), size.format(1.5));
  }
});

test('all interface messages have four translations and matching placeholders', () => {
  const placeholders = value => (value.match(/\{\w+\}/g) || []).sort();
  for (const [key, translations] of Object.entries(messages)) {
    assert.equal(translations.length, 4, key);
    for (const text of translations) {
      assert.ok(text.trim(), key);
      assert.deepEqual(placeholders(text), placeholders(translations[0]), key);
    }
  }
});

test('service errors have translations in every language', async t => {
  const sources = new Map();
  for (const name of await readdir(internal, { recursive: true })) {
    const path = name.replaceAll('\\', '/');
    // Native Windows text has its own translations.
    if (!path.endsWith('.go') || path.endsWith('_test.go') || path.endsWith('/native_labels.go')) continue;
    const source = await read(path, internal);
    for (const [literal] of source.matchAll(/"(?:[^"\\\n]|\\.)*[가-힣](?:[^"\\\n]|\\.)*"/g)) sources.set(JSON.parse(literal), path);
  }
  t.after(() => setLocale('ko'));
  for (const [text, path] of sources) {
    const message = text.replace(/%[wvsq]/g, 'sample').replace(/%\d*[dX]/g, '80');
    for (const language of ['en', 'ja', 'zh-Hans']) {
      setLocale(language);
      assert.doesNotMatch(translateError(message), /[가-힣]/, `${path}: ${text}`);
    }
  }
  assert.deepEqual(Object.keys(appErrors).filter(text => !sources.has(text)), [], 'translations without a source');
  setLocale('en');
  assert.equal(translateError('작업을 찾을 수 없습니다\n파일을 열 수 없습니다'), 'Task not found.\n파일을 열 수 없습니다');
  // This one comes with the name of the other project.
  assert.match(translateError('다른 프로젝트가 사용하는 폴더 또는 그 상위·하위 폴더는 공유할 수 없습니다: Example'), /cannot be shared: Example$/);
});

test('every reason that a request or a program profile reports has a text', async () => {
  const names = (await readdir(new URL('handoff/', internal))).filter(name => name.endsWith('.go') && !name.endsWith('_test.go'));
  const source = (await Promise.all(names.map(name => read('handoff/' + name, internal)))).join('\n');
  const codes = [...source.matchAll(/"((?:waiting|working|issue|completed|declined|failed|timed-out|interrupted|cancelled|closed|profile)\.[a-z-]+)"/g)].map(([, code]) => code);
  assert.ok(codes.includes('failed.exit'));
  const written = ['completed.review', 'failed.app', 'failed.other']; // An agent or a program wrote the note.
  const keyOf = code => code.startsWith('profile.') ? code : 'job-' + code;
  const texts = Object.keys(messages).filter(key => /^(job-|profile\.)/.test(key));
  // A code that ends with a hyphen is the start of several.
  const covers = (code, key) => key === keyOf(code) || (code.endsWith('-') && key.startsWith(keyOf(code)));
  for (const code of codes) {
    assert.ok(written.includes(code) || texts.some(key => covers(code, key)), code);
    if (!code.startsWith('profile.')) assert.ok(messages['work-' + code.split('.')[0]], code);
    if (code.startsWith('issue.')) assert.ok(messages['help-' + code], code); // What to do about it.
  }
  assert.deepEqual(texts.filter(key => !codes.some(code => covers(code, key.replace(/-line$/, '')))), [], 'texts without a reason');
});

test('everything that an update waits for has a text', async () => {
  const [, texts] = (await read('desktop/interruption.go', internal)).match(/interruptionTexts = map\[string\]string\{([^}]+)\}/);
  const reasons = [...texts.matchAll(/^\t"([a-z]+)":/gm)].map(([, reason]) => 'update-after-' + reason);
  assert.ok(reasons.includes('update-after-work'));
  assert.deepEqual(Object.keys(messages).filter(key => key.startsWith('update-after-')).sort(), reasons.sort());
});

test('every project and folder state has a label', async () => {
  const source = await read('desktop/project_session.go', internal);
  const states = [...source.matchAll(/\bstate[A-Z]\w* *= "([a-z]+)"/g)].map(([, state]) => state);
  assert.ok(states.includes('current'));
  for (const state of states) assert.ok(messages['state-' + state], state);
});

test('markup, scripts and messages refer only to each other’s existing parts', async () => {
  const html = await read('index.html');
  const names = (await readdir(frontend)).filter(name => name.endsWith('.js') && !/^(messages|app-errors)/.test(name));
  const script = (await Promise.all(names.map(name => read(name)))).join('\n');
  const ids = new Set();
  for (const [, id] of html.matchAll(/\sid="([^"]+)"/g)) {
    assert.ok(!ids.has(id), id);
    ids.add(id);
  }
  for (const [, ref] of html.matchAll(/\s(?:aria-controls|aria-labelledby|aria-describedby|for|form)="([^"]+)"/g)) {
    for (const id of ref.split(' ')) assert.ok(ids.has(id), id);
  }
  for (const [, id] of script.matchAll(/\bel\('([^']+)'\)/g)) assert.ok(ids.has(id), id);
  const known = key => assert.ok(Object.hasOwn(messages, key), key);
  for (const [, key] of html.matchAll(/\sdata-(?:i18n(?:-[\w-]+)?|invalid)="([^"]+)"/g)) known(key);
  for (const [, key] of script.matchAll(/\b(?:t|notice)\('([\w-]+)'[,)]/g)) known(key);
  // Texts that nothing shows any more only cost translators time.
  const families = /^((state|about|client|update-after|work|help-issue|job|question|answer)[-.]|profile\.)/;
  for (const key of Object.keys(messages)) {
    assert.ok(families.test(key) || html.includes(`"${key}"`) || script.includes(`'${key}'`), 'unused message ' + key);
  }
});
