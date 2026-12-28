import { agentName, canAssign, clusterRows, managed, ongoing } from './cluster.js';
import { createSessionSettings } from './session-settings.js';
import { call, copyText, errorText } from './desktop.js';
import { dateFormat, fileSize, locale, t, timeAgo, translateError, translates } from './i18n.js';
import { isStopped, projectName } from './project.js';
import { closeAfter, confirmChange, el, nameActions, openDialog, setMessage, setOptions, setText, topDialog, updateRows } from './ui.js';

const readiness = {
  ready: 'clusterReady', busy: 'clusterBusy', local: 'thisPC', disconnected: 'notConnected',
  unavailable: 'clusterUnavailable', stale: 'clusterStale', unknown: 'state-unknown',
};
const actions = {
  answer_task_question: 'duty-answer', review_request: 'duty-accept', reply_handoff: 'duty-answer',
  confirm_task: 'duty-silent', review_task: 'duty-close',
  check_inputs: 'duty-inputs', check_worker: 'work-issue', verify_outputs: 'clusterVerify',
};
const reports = { unconfirmed: 'taskUnconfirmed', question: 'taskAnswerPending', awaiting_report: 'taskAwaitingReport' };
const decisions = { solo: 'sessionSolo', disabled: 'sessionDisabled', simple: 'sessionSimple', capacity: 'sessionCapacity',
  parallel: 'sessionParallel', explicit: 'sessionExplicit', helper: 'sessionSpecialist', no_capacity: 'sessionNoCapacity' };
const seatLabels = { missing: 'sessionMissing', signed_out: 'sessionSignedOut', paused: 'clusterUnavailable',
  checking: 'sessionChecking', provider_limit: 'sessionProviderLimit', cooldown: 'sessionCooldown', quota: 'sessionQuota', unavailable: 'state-unknown' };
const lines = field => field.value.split(/\r?\n/).map(line => line.trim()).filter(Boolean);
const workerName = row => agentName(row.agent, row.profile);
const targetName = row => agentName(row.worker_agent, row.worker_profile);
const join = (...parts) => parts.filter(Boolean).join(' · ');
const shortage = (items = []) => join(items.includes('cpu') && t('clusterLowCPU'), items.includes('memory') && t('clusterLowRAM'));

export function createCluster({ getProject, tasks, perform, notice, attempt }) {
  const dialog = el('cluster-dialog');
  const filters = el('cluster-filters');
  const search = el('cluster-search');
  const folder = el('cluster-folder');
  const form = el('assignment-form');
  const assignment = el('assignment-dialog');
  const title = el('assignment-title');
  const note = el('assignment-note');
  const inputs = el('assignment-inputs');
  const outputs = el('assignment-outputs');
  let view, draft;
  const configure = createSessionSettings({ perform, attempt, notice, reload: load });
  el('cluster-settings').addEventListener('click', () => configure(view.project, folder.value));

  const folderName = row => view.folders.get(row.folder_id);
  const showTasks = wanted => tasks.open(view.project, { wanted });
  const copy = (text, key) => attempt(async () => {
    await copyText(text);
    notice(key);
  });

  function setupWork(row) {
    const solo = row.querySelector('[data-action="solo"]');
    solo.addEventListener('click', async () => {
      const { id, folder_id, title, revision } = row.item;
      const project = view.project.id;
      if (!await confirmChange({ action: t('sessionKeepSolo'), name: title, effect: t('sessionKeepSoloEffect') })) return;
      perform(solo, async () => {
        await call('KeepTaskSolo', project, folder_id, id, revision);
        await load();
      });
    });
    row.querySelector('.cluster-open').addEventListener('click', () => showTasks(row.item.id));
    row.querySelector('[data-action="reply"]').addEventListener('click', () => compose(row.item, true));
    const stop = row.querySelector('[data-action="stop"]');
    stop.addEventListener('click', async () => {
      const { id, title, folder_id } = row.item;
      const project = view.project.id;
      if (!await confirmChange({ action: t('sessionStop'), name: title, effect: t('sessionStopHelp'), danger: true })) return;
      perform(stop, async () => {
        await call('CancelAgentHandoff', project, folder_id, id);
        await load();
      });
    });
  }

  function paintWork(row, item) {
    const issue = item.replied ? 'clusterReplied' : 'workIssueElsewhere';
    const label = actions[item.action] ?? reports[item.state] ?? (item.state === 'issue' ? issue : 'work-' + item.state);
    row.dataset.depth = item.depth ?? '';
    row.dataset.tone = item.action || (item.state === 'issue' && !item.replied) ? 'attention' : item.state;
    setText(row.querySelector('.cluster-status'), item.depth === 0 ? t('sessionLead', { done: item.done, total: item.total }) :
      t(translates(label) ? label : 'state-unknown'));
    const why = decisions[item.decision || item.session?.reason];
    setText(row.querySelector('small'), join(folderName(item), why && t(why)));
    const time = row.querySelector('time');
    time.dateTime = item.updated_at;
    time.title = dateFormat().format(new Date(item.updated_at));
    setText(time, timeAgo(item.updated_at));
    const subject = item.provisional ? t('taskUntitled') : item.title;
    setText(row.querySelector('.cluster-open'), subject);
    row.querySelector('.cluster-open').disabled = Boolean(item.synthetic);
    const from = join(workerName(item), item.device);
    const to = join(targetName(item), item.worker_device);
    setText(row.querySelector('.cluster-route'), to ? from + ' → ' + to : from || t('sessionAwaitingParent'));
    const message = translates('job-' + item.code) ? t('job-' + item.code, item.params) : item.note;
    setText(row.querySelector('.cluster-note'), item.action === 'check_inputs' ? t('help-inputs') :
      item.session && item.state === 'completed' ? '' : message);
    setText(row.querySelector('.cluster-next'), item.next_step && join(t('taskNextStep'), item.next_step));
    const path = item.state === 'completed' && item.output;
    setText(row.querySelector('.cluster-output'), path && join(t(item.delivered ? 'sessionDelivered' : 'clusterVerify'), path));
    row.querySelector('[data-action="reply"]').hidden = item.action !== 'reply_handoff' || (item.service && !item.session);
    const stop = row.querySelector('[data-action="stop"]');
    stop.hidden = !item.session || !ongoing(item) || !(item.local || item.local_worker);
    stop.dataset.changes = 'task/' + item.id;
    const solo = row.querySelector('[data-action="solo"]');
    solo.hidden = !item.can_keep_solo || !(item.depth === 0 || view.board.session_policies?.some(p => p.folder_id === item.folder_id && p.auto));
    solo.dataset.changes = stop.dataset.changes;
    nameActions(row, subject);
  }

  function setupWorker(row) {
    row.querySelector('[data-action="assign"]').addEventListener('click', () => {
      compose(row.item, false, row.closest('#cluster-devices > li').item.shortOf);
    });
    row.querySelector('[data-action="copy"]').addEventListener('click', () => copy(row.item.id, 'clusterCopied'));
  }

  function paintWorker(row, worker) {
    const name = worker.service && !managed(worker) ? join(worker.service, worker.service === 'review' && workerName(worker)) : workerName(worker);
    row.dataset.tone = worker.readiness;
    setText(row.querySelector('strong'), name);
    const seat = worker.seat;
    const status = seat && !['stale', 'disconnected', 'unknown'].includes(worker.readiness) && seatLabels[seat.status];
    setText(row.querySelector('.cluster-status'), t(status || readiness[worker.readiness] || 'state-unknown'));
    setText(row.querySelector('.cluster-description'), seat ? join(t('sessionUsage', {
      active: seat.running, max: seat.slots, left: seat.remaining, limit: seat.daily_limit,
    }), seat.provider?.known && t('sessionRemaining', { value: seat.provider.remaining_percent })) : worker.capabilities);
    setText(row.querySelector('.cluster-scope'), join(folderName(worker), worker.tags?.join(', '),
      worker.pending_jobs && t('clusterQueued', { count: worker.pending_jobs }), timeAgo(worker.updated_at)));
    row.querySelector('[data-action="assign"]').hidden = !canAssign(worker);
    const control = row.querySelector('[data-action="copy"]');
    setText(control, t('clusterCopyID', { id: worker.id.slice(0, 8) }));
    control.title = worker.id;
    nameActions(row, join(name, worker.device, folderName(worker)));
  }

  function paintDevice(row, { name, local, id, resources, gpu, shortOf, offers }) {
    setText(row.querySelector('strong'), name || t('unnamedDevice'));
    setText(row.querySelector('small'), local ? t('thisPC') : !id.startsWith('offer/') && id.split('-')[0]);
    const cpu = resources?.cpu_idle_percent;
    const memory = resources?.available_memory_mib;
    const load = row.querySelector('.cluster-load');
    const low = shortage(shortOf);
    load.dataset.low = Boolean(low);
    setText(load, join(low, cpu != null && t('clusterCPU', { value: cpu }),
      memory != null && t('clusterRAM', { value: fileSize(memory * 1024 ** 2) }),
      gpu && t('sessionGPU', { idle: gpu.idle_percent, free: fileSize(gpu.free_mib * 1024 ** 2) })));
    load.title = resources ? dateFormat().format(new Date(resources.sampled_at)) : '';
    const agents = offers.filter(w => !w.service || managed(w));
    const services = offers.filter(w => w.service && !managed(w));
    updateRows(row.querySelector('ul'), agents, 'cluster-worker-row', setupWorker, paintWorker);
    const details = row.querySelector('details');
    details.hidden = !services.length;
    const names = [...new Set(services.map(w => w.service))];
    setText(details.querySelector('summary'), join(t('clusterServices', { count: services.length }), names.join(', ')));
    updateRows(details.querySelector('ul'), services, 'cluster-worker-row', setupWorker, paintWorker);
  }

  function render() {
    const { board, error, project } = view;
    setText(el('cluster-project'), projectName(project.state.Entry));
    setOptions(folder, [['', t('clusterAllFolders')], ...view.folders]);
    el('cluster-settings').hidden = !project.state.Entry.Project.Folders?.some(f => f.Path);
    folder.hidden = view.folders.size <= 1;
    const paused = isStopped(project.state);
    const current = board?.connections_known && !error && !paused;
    const warning = paused ? 'tasksSyncPaused' : !board ? 'tasksLoading' : !current ? 'clusterUnknown' : '';
    setMessage('cluster-message', error ? t('tasksLoadFailed', { error: translateError(error) }) : warning && t(warning), Boolean(error));
    el('cluster-columns').hidden = filters.hidden = !board;
    setText(el('cluster-as-of'), board && t('clusterUpdated', { time: new Date(board.checked_at).toLocaleTimeString(locale()) }));
    const policies = board?.session_policies?.filter(p => !folder.value || p.folder_id === folder.value) ?? [];
    const on = policies.filter(p => p.auto).length;
    const autoState = el('cluster-auto-state');
    autoState.dataset.enabled = on > 0;
    setText(autoState, policies.length && t(!on ? 'sessionAutoOff' : on === policies.length ? 'sessionAutoOn' : 'sessionAutoMixed'));
    if (!board) return;
    if (!view.loaded && board.sessions?.some(ongoing)) filters.querySelector('[value="tree"]').checked = true;
    view.loaded = true;
    const filter = filters.querySelector(':checked').value;
    const snapshot = current ? board : { ...board, workers: board.workers.map(w => w.readiness === 'ready' ? { ...w, readiness: 'unknown' } : w) };
    const { options, work, devices } = clusterRows(snapshot, folder.value, search.value, filter);
    for (const label of filters.querySelectorAll('label')) {
      const option = label.control.value;
      const count = option === 'tree' ? options.tree.filter(row => row.session).length : options[option].length;
      setText(label.querySelector('strong'), count.toLocaleString(locale()));
    }
    el('cluster-assignments').hidden = filter === 'ready';
    el('cluster-offers').hidden = filter === 'action' || filter === 'handoff';
    setText(el('cluster-work-title'), t(filter === 'tree' ? 'sessionTree' : 'clusterActivity'));
    el('cluster-tree-help').hidden = filter !== 'tree';
    updateRows(el('cluster-work'), work, 'cluster-work-row', setupWork, paintWork);
    updateRows(el('cluster-devices'), devices, 'cluster-device-row', () => {}, paintDevice);
    const filtered = search.value.trim() || folder.value;
    setText(el('cluster-work-empty'), !work.length && t(filtered ? 'clusterNoMatch' : filter === 'tree' ? 'sessionNone' : filter === 'action' ? 'tasksNoIssues' : 'tasksNoneWorking'));
    const onlyServices = !devices.some(d => d.offers.some(w => !w.service || managed(w)));
    setText(el('cluster-workers-empty'), !devices.length ? t(filtered ? 'clusterNoMatch' : 'clusterNoWorkers') :
      onlyServices && !filtered && t('clusterAgentHelp'));
  }

  async function load() {
    const here = view;
    if (topDialog() !== dialog || document.hidden || here.pending) return;
    const project = getProject();
    if (project.id !== here.project.id || !project.state?.Entry) return dialog.close();
    here.project = project;
    here.folders = new Map((project.state.Entry.Project.Folders ?? []).map(f => [f.ID, f.Name]));
    here.pending = true;
    try {
      here.board = await call('ProjectCluster', project.id);
      here.error = '';
    } catch (error) {
      here.error = errorText(error);
    } finally {
      here.pending = false;
    }
    if (view === here && dialog.open) render();
  }

  function compose(item, reply, shortOf) {
    // One private retry key per form. Never put it in a report or the clipboard.
    draft = { item, reply, project: view.project.id, key: reply ? '' : crypto.randomUUID().replaceAll('-', '') };
    form.reset();
    for (const field of [title, inputs, outputs]) field.disabled = field.hidden = field.labels[0].hidden = reply;
    el('assignment-path-help').hidden = reply;
    setText(el('assignment-heading'), t(reply ? 'clusterReply' : 'clusterAssign'));
    setText(el('assignment-worker'), join(reply ? targetName(item) : workerName(item), reply ? item.worker_device : item.device, folderName(item)));
    const low = shortage(shortOf);
    setText(el('assignment-warning'), low && join(low, t('clusterCheckCapacity')));
    setText(el('assignment-context'), reply ? [item.title, item.note].join('\n') : item.capabilities);
    setText(note.labels[0], t(reply ? 'handoffReply' : 'clusterInstructions'));
    openDialog(assignment);
    (reply ? note : title).focus();
  }

  form.addEventListener('submit', event => {
    event.preventDefault();
    const { project, item, key, reply } = draft;
    const message = note.value.trim();
    const source = lines(inputs);
    const results = lines(outputs);
    if (!message || (!reply && (!title.value.trim() || !results.length))) {
      notice('clusterRequired', { error: true });
      return;
    }
    const limit = reply ? 2048 : 4096;
    if (new TextEncoder().encode(message).length > limit) {
      notice('clusterTooLong', { values: { bytes: limit.toLocaleString(locale()) }, error: true });
      note.focus();
      return;
    }
    if (!reply && (source.length > 16 || results.length > 16)) {
      notice('clusterTooMany', { error: true });
      (source.length > 16 ? inputs : outputs).focus();
      return;
    }
    const close = closeAfter(assignment);
    perform(el('assignment-send'), async () => {
      if (reply) await call('ReplyAgentWork', project, item.folder_id, item.id, item.revision, item.reply_revision ?? 0, message);
      else await call('RequestAgentWork', project, item.folder_id, {
        request_key: key, worker_id: item.id, title: title.value.trim(), instructions: message,
        input_paths: source, output_paths: results,
      });
      if (close()) {
        filters.querySelector('[value="all"]').checked = true;
        search.value = '';
        notice('clusterSent');
        await load();
      }
    });
  });
  el('cluster-copy-guide').addEventListener('click', () => copy(t('clusterGuide'), 'clusterGuideCopied'));
  el('cluster-history').addEventListener('click', () => showTasks(''));
  filters.addEventListener('change', render);
  folder.addEventListener('change', render);
  search.addEventListener('input', render);
  return {
    load,
    open() {
      const project = getProject();
      if (!project.state?.Entry) return;
      view = { project, folders: new Map() };
      search.value = folder.value = '';
      filters.querySelector('[value="all"]').checked = true;
      openDialog(dialog);
      render();
      load();
    },
  };
}
