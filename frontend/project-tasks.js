import { call, errorText } from './desktop.js';
import { agentName } from './cluster.js';
import { dateFormat, locale, t, timeAgo, translateError, translates } from './i18n.js';
import { overlapText } from './project-members.js';
import { isStopped, projectName } from './project.js';
import { closeAfter, confirmChange, el, focusHeading, nameActions, openDialog, setMessage, setText, updateRows } from './ui.js';
import { openQuestions, sortWork, workFilters, workState } from './work.js';

const emptyTexts = { working: 'tasksNoneWorking', issue: 'tasksNoIssues', finished: 'tasksNoneFinished' };
const olderEntries = 30;

const formatTime = (value) => dateFormat().format(new Date(value));
const pathsOf = (paths) => paths?.map((path) => path === '.' ? t('wholeFolder') : path).join('\n');

// Texts that Syncworking wrote itself come with a code. Agents and other
// versions write their own text.
function noteOf(work) {
  const { app_step: step, code, params, note } = work;
  if (step?.error && workState(work).open) return step.line ? t('appErrorLine', { line: step.line, error: step.error }) : step.error;
  return translates('job-' + code) ? t('job-' + code, params) : note;
}

function answerText({ code, report, text }) {
  const lines = report ? [t('lastReport', {
    state: t(report.status === 'completed' ? 'work-completed' : 'work-working'), time: formatTime(report.updated_at),
  }), report.note] : [];
  if (translates('answer-' + code)) lines.push(t('answer-' + code));
  return lines.filter(Boolean).join('\n') || text;
}

const questionText = ({ kind, code, question }) => translates('question-' + (code ?? kind)) ? t('question-' + (code ?? kind)) : question;

// What somebody has to answer stands in the list itself. The details keep every
// question with its answer.
const askedOf = (task) => openQuestions(task).filter(({ automatic }) => !automatic)
  .map((asked) => t('taskAsked', { device: asked.device, question: questionText(asked) })).join('\n');

function questionsOf(task) {
  const checked = new Set(); // A completion check is asked again until the owner answers.
  return (task.questions ?? []).filter(({ kind, task_revision: revision }) => {
    if (kind !== 'completion') return true;
    if (checked.has(revision)) return false;
    return checked.add(revision);
  }).flatMap(({ kind, code, device, question, answer }) => [
    [t('taskQuestionFrom', { device }), questionText({ kind, code, question })],
    [t('taskOwnerAnswer'), answer ? [answer.source === 'interactive' ? t('taskOwnerAgent') : answer.source, answerText(answer)]
      .filter(Boolean).join(' · ') : t('taskAnswerPending')],
  ]);
}

function fieldsOf(work, folder) {
  const { checkpoint, delivery, worker_id: worker, output_paths: outputs, input_paths: inputs, service } = work;
  const { open } = workState(work);
  // A task that no agent has described yet covers no known files.
  let scope = [t('taskScope'), !work.provisional && pathsOf(work.scope?.split('\n'))];
  if (service?.startsWith('app.')) scope = [t('appInputs'), pathsOf(inputs)];
  else if (outputs?.length) scope = [t('handoffOutputs'), pathsOf(outputs)];
  else if (worker) scope = [t('handoffInputs'), pathsOf(inputs)];
  const returned = outputs?.length && work.state === 'completed';
  return [
    [t('activityFolder'), folder],
    scope,
    [t('handoffReply'), work.reply],
    [t('taskChangedFiles'), pathsOf(checkpoint?.changed_paths)],
    [t('taskNextStep'), open && checkpoint?.next_step],
    [t('handoffDelivery'), returned && (delivery ?
      t('handoffVerifiedDelivery', { time: formatTime(delivery.verified_at) }) : t('handoffCheckingDelivery'))],
    ...questionsOf(work),
  ].filter(([, text]) => text);
}

export function createProjectTasks({ perform, notice }) {
  const dialog = el('project-tasks-dialog');
  const filters = el('project-task-filters');
  const results = el('project-tasks-results');
  const older = el('older-project-tasks');
  const completion = el('task-completion-dialog');
  const note = el('task-completion-note');
  let view = null; // The project in the open dialog, with its work once loaded.
  let completing = null;

  function setup(row) {
    const [complete, close, cancel] = ['complete', 'close', 'cancel'].map((action) => row.querySelector(`[data-action="${action}"]`));
    close.dataset.changes = cancel.dataset.changes = 'task/' + row.item.id;
    complete.addEventListener('click', () => {
      completing = row.item;
      setText(el('task-completion-title'), titleOf(completing));
      note.value = '';
      openDialog(completion);
    });
    close.addEventListener('click', async () => {
      const { id, revision } = row.item;
      if (!await confirmChange({ action: t('closeTask'), name: titleOf(row.item), effect: t('closeTaskEffect') })) return;
      perform(close, () => change('CloseProjectTask', id, revision));
    });
    cancel.addEventListener('click', async () => {
      const { folder_id: folder, id, service } = row.item;
      const effect = t(service ? 'cancelHandoffEffect' : 'cancelAgentRequestEffect');
      // "Cancel" beside "Cancel request" would read like the same thing.
      const dismiss = service?.startsWith('app.') ? t('cancel') : t('keepRequest');
      if (!await confirmChange({ action: cancel.textContent, name: titleOf(row.item), effect, danger: true, dismiss })) return;
      perform(cancel, () => change('CancelAgentHandoff', folder, id));
    });
  }

  const titleOf = (work) => work.provisional ? t('taskUntitled') : work.title;
  // Paths are relative to their folder, so a project with several names it.
  const folderOf = (work) => view.folders.length > 1 && view.folders.find(({ ID }) => ID === work.folder_id)?.Name;

  async function change(method, ...args) {
    await call(method, view.id, ...args);
    await load();
  }

  function paint(row, work) {
    const { label, tone, help } = workState(work);
    row.querySelector('.state').dataset.state = tone;
    setText(row.querySelector('h3'), titleOf(work));
    const state = row.querySelector('.task-state');
    state.dataset.state = tone;
    setText(state, t(label));
    const people = [[agentName(work.agent, work.profile), work.device], [agentName(work.worker_agent, work.worker_profile), work.worker_device]];
    setText(row.querySelector('.task-owner'), people.map((names) => names.filter(Boolean).join(' · ')).filter(Boolean).join(' → '));
    const time = row.querySelector('time');
    time.dateTime = work.updated_at;
    time.title = t('taskUpdatedAt', { time: formatTime(work.updated_at) });
    setText(time, timeAgo(work.updated_at));
    setText(row.querySelector('.task-note'), work.inputs_changed ? '' : noteOf(work));
    setText(row.querySelector('.task-question'), help === 'help-question' ? askedOf(work) : '');
    setText(row.querySelector('.task-help'), translates(help) ? t(help) : '');
    setText(row.querySelector('.task-overlap'), overlapText(work));
    const fields = fieldsOf(work, folderOf(work));
    row.querySelector('details').hidden = !fields.length;
    updateRows(row.querySelector('.task-fields'), fields.map(([name, text], index) => ({ id: String(index), name, text })),
      'task-field', () => {}, (field, { name, text }) => {
        setText(field.querySelector('dt'), name);
        setText(field.querySelector('dd'), text);
      });
    row.querySelector('[data-action="complete"]').hidden = !work.can_complete;
    row.querySelector('[data-action="close"]').hidden = !work.can_close;
    const cancel = row.querySelector('[data-action="cancel"]');
    setText(cancel, work.can_cancel && t(work.service?.startsWith('app.') ? 'stopAppSession' : 'cancelHandoff'));
    nameActions(row, titleOf(work));
  }

  function renderList() {
    const { work, finished, error } = view;
    const states = work?.map((item) => workState(item)) ?? [];
    const count = (filter) => states.filter(workFilters[filter]).length;
    const omitted = work ? finished - states.filter(({ open }) => !open).length : 0; // Only the latest finished work is loaded.
    for (const label of filters.querySelectorAll('label')) {
      const filter = label.control.value;
      const total = count(filter) + (['all', 'finished'].includes(filter) ? omitted : 0);
      setText(label.querySelector('.task-count'), work && total.toLocaleString(locale()));
    }
    const filter = filters.querySelector(':checked').value;
    const visible = work?.filter((_, index) => workFilters[filter](states[index])) ?? [];
    updateRows(el('project-task-list'), visible, 'project-task-row', setup, paint);
    older.hidden = !omitted || !['all', 'finished'].includes(filter);
    let message = '';
    if (error) message = t('tasksLoadFailed', { error: translateError(error) });
    else if (!work) message = t('tasksLoading');
    else if (!visible.length) message = t(work.length ? emptyTexts[filter] : 'tasksEmpty');
    setMessage('project-tasks-message', message, Boolean(error));
    if (view.wanted) showWanted();
  }

  async function load() {
    const current = view;
    if (!dialog.open || current.pending || document.hidden) return;
    current.pending = true;
    try {
      const { tasks, handoffs, finished } = await call('ProjectWork', current.id, current.limit);
      current.work = sortWork({ tasks, handoffs });
      current.finished = finished;
      current.error = '';
    } catch (error) {
      current.error = errorText(error);
    } finally {
      current.pending = false;
    }
    // A request for a closed dialog can answer after another project has opened.
    if (current === view && dialog.open) renderList();
  }

  function showWanted() {
    const row = [...el('project-task-list').children].find(({ dataset }) => dataset.id === view.wanted);
    if (!row) return;
    view.wanted = '';
    row.querySelector('details').open = true;
    row.scrollIntoView({ block: 'nearest' });
    focusHeading(row);
  }

  filters.addEventListener('change', () => {
    renderList();
    results.scrollTop = 0;
  });
  older.addEventListener('click', () => perform(older, () => {
    const shown = view.work.filter((item) => !workState(item).open).length; // More than asked for if many ended today.
    view.limit = Math.max(view.limit, shown) + olderEntries;
    return load();
  }));
  el('task-completion-form').addEventListener('submit', (event) => {
    event.preventDefault();
    const { id, revision } = completing;
    const result = note.value.trim();
    // The service takes 2,048 bytes.
    const surplus = result.length - new TextEncoder().encodeInto(result, new Uint8Array(2048)).read;
    if (surplus) {
      notice('taskResultTooLong', { values: { count: surplus.toLocaleString(locale()) }, error: true });
      note.focus();
      return;
    }
    perform(el('task-completion-submit'), async () => {
      const close = closeAfter(completion);
      await call('CompleteProjectTask', view.id, id, revision, result);
      close();
      await load();
    });
  });

  return {
    load,
    render({ id, state }) {
      if (!dialog.open || view.id !== id || !state?.Entry) return;
      setText(el('project-tasks-project'), projectName(state.Entry));
      el('project-tasks-offline').hidden = !isStopped(state);
      view.folders = state.Entry.Project.Folders ?? [];
    },
    // Opens the list, or one task of it, with what the page knows already.
    open(project, { wanted = '', filter = 'all' } = {}) {
      view = { id: project.id, limit: olderEntries, folders: [], wanted };
      filters.querySelector(`[value="${filter}"]`).checked = true;
      openDialog(dialog);
      this.render(project);
      renderList();
      load();
    },
  };
}
