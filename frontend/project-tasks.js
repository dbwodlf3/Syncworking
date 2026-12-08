import { call } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { projectName } from './project.js';
import { el, setMessage } from './ui.js';

const dialog = el('project-tasks-dialog');
const filters = el('project-task-filters');
const list = el('project-task-list');
let current = null;

const states = { working: 'tasksWorking', completed: 'tasksCompleted', requested: 'handoffRequested', issue: 'handoffIssue', declined: 'handoffDeclined' };
const currentCheck = task => task.status === 'working' && task.questions?.find(q => q.kind === 'completion' && q.task_revision === task.revision);
const awaitingOwner = task => {
  const check = currentCheck(task);
  return check && (!check.answer || check.answer.outcome === 'unknown');
};
const active = task => !task.needs_confirmation && !awaitingOwner(task) && ['working', 'requested', 'issue'].includes(task.status);
const needsAttention = task => task.needs_confirmation || awaitingOwner(task) || task.status === 'issue' || task.app_step?.status === 'error';

function statusLabel(task) {
  if (task.app_stopping) return 'appStopping';
  if (task.app_step?.status === 'error') return 'appScriptError';
  const check = currentCheck(task);
  if (check) {
    if (!check.answer) return 'taskCheckingOwner';
    if (check.answer.outcome === 'unknown') return 'taskEvidencePending';
    if (check.answer.outcome === 'working' && !task.needs_confirmation) return 'taskOwnerWorking';
  }
  if (task.awaiting_report) return 'taskAwaitingReport';
  return task.needs_confirmation ? 'taskUnconfirmed' : states[task.status];
}

function taskRow(task, dates) {
  const item = el('project-task-row').content.firstElementChild.cloneNode(true);
  item.dataset.status = needsAttention(task) ? 'issue' : task.status;
  item.querySelector('h3').textContent = task.title;
  item.querySelector('.task-state').textContent = t(statusLabel(task));
  const owner = [task.agent, task.device].filter(Boolean).join(' · ');
  const worker = [task.worker_agent, task.worker_device].filter(Boolean).join(' · ');
  item.querySelector('.task-owner').textContent = worker ? owner + ' → ' + worker : owner;
  const time = item.querySelector('time');
  time.dateTime = task.updated_at;
  time.textContent = t('taskUpdatedAt', { time: dates.format(new Date(task.updated_at)) });
  const scope = item.querySelector('.task-scope');
  const showInputs = task.service && !task.output_paths?.length;
  if (task.worker_id) scope.previousElementSibling.dataset.i18n = showInputs ? 'handoffInputs' : 'handoffOutputs';
  if (task.service?.startsWith('app.')) scope.previousElementSibling.dataset.i18n = 'appInputs';
  scope.textContent = showInputs ? task.input_paths?.join('\n') : task.output_paths?.join('\n') ?? task.scope;
  const note = item.querySelector('.task-note');
  const step = task.app_step;
  note.textContent = step?.error
    ? (step.line ? t('appErrorLine', { line: step.line, error: step.error }) : step.error)
    : task.note;
  note.parentElement.hidden = !note.textContent;
  const reply = item.querySelector('.task-reply');
  reply.textContent = task.reply ?? '';
  reply.parentElement.hidden = !task.reply;
  const fields = [
    ['.task-changes', task.checkpoint?.changed_paths?.join('\n')],
    ['.task-next', task.status === 'working' && task.checkpoint?.next_step],
  ];
  if (task.worker_id && task.output_paths?.length && task.status === 'completed') {
    const text = task.delivery
      ? t('handoffVerifiedDelivery', { time: dates.format(new Date(task.delivery.verified_at)) })
      : t('handoffCheckingDelivery');
    fields.push(['.task-delivery', text]);
  }
  for (const [selector, text] of fields) {
    const field = item.querySelector(selector);
    field.textContent = text || '';
    field.parentElement.hidden = !text;
  }
  const messages = item.querySelector('.task-questions');
  const revisions = new Set();
  for (const question of task.questions ?? []) {
    const verification = question.kind === 'completion';
    if (verification && revisions.has(question.task_revision)) continue;
    if (verification) revisions.add(question.task_revision);
    const line = el('task-question-row').content.cloneNode(true);
    line.querySelector('dt').textContent = t('taskQuestionFrom', { device: question.device });
    line.querySelector('.question-text').textContent = verification ? t('taskCompletionQuestion') : question.question;
    const answer = question.answer;
    const source = answer?.source === 'interactive' ? t('taskOwnerAgent') : answer?.source;
    const reply = answer?.outcome === 'superseded' ? t('taskCheckSuperseded') : answer?.text;
    line.querySelector('.question-answer').textContent = answer ? [source, reply].filter(Boolean).join(' · ') : t('taskAnswerPending');
    messages.append(line);
  }
  const complete = item.querySelector('.complete-task');
  complete.hidden = !task.can_complete;
  if (task.can_complete) complete.addEventListener('click', () => showCompletion(task));
  const stop = item.querySelector('.stop-app-session');
  stop.hidden = !task.stop_folder;
  if (task.stop_folder) stop.addEventListener('click', async () => {
    const view = current;
    stop.disabled = true;
    try {
      await call('StopProjectAppSession', view.id, task.stop_folder, task.id);
      await refreshProjectTasks();
    } catch (error) {
      if (current === view) setMessage('project-tasks-message', translateError(error?.message || String(error)));
    } finally {
      stop.disabled = false;
    }
  });
  for (const label of item.querySelectorAll('[data-i18n]')) {
    label.textContent = t(label.dataset.i18n);
  }
  return item;
}

function render() {
  const { tasks, error } = current;
  const filter = filters.querySelector(':checked').value;
  const key = JSON.stringify([locale(), filter, tasks, error]);
  if (key === current.rendered) return;
  current.rendered = key;

  const total = tasks?.length ?? 0;
  const counts = { all: total, working: 0, issue: 0, completed: 0 };
  for (const task of tasks ?? []) {
    if (active(task)) counts.working++;
    if (needsAttention(task)) counts.issue++;
    if (task.status === 'completed') counts.completed++;
  }
  for (const label of filters.querySelectorAll('label')) {
    label.querySelector('.task-count').textContent = tasks ? counts[label.control.value].toLocaleString(locale()) : '';
  }
  const visible = (tasks ?? []).filter(task => filter === 'all' || (filter === 'working' ? active(task) : filter === 'issue' ? needsAttention(task) : task.status === filter));
  const dates = new Intl.DateTimeFormat(locale(), { dateStyle: 'medium', timeStyle: 'short' });
  const rows = document.createDocumentFragment();
  for (const task of visible) rows.append(taskRow(task, dates));
  list.replaceChildren(rows);

  let message = '';
  if (error) message = t('tasksLoadFailed', { error: translateError(error) });
  else if (!tasks) message = t('tasksLoading');
  else if (!total) message = t('tasksEmpty');
  else if (!visible.length) message = t({working: 'tasksNoneWorking', issue: 'tasksNoIssues', completed: 'tasksNoneCompleted'}[filter]);
  el('project-tasks-message').dataset.error = Boolean(error);
  setMessage('project-tasks-message', message);
}

export async function refreshProjectTasks() {
  const view = current;
  if (!dialog.open || !view || view.pending || document.hidden) return;
  view.pending = true;
  try {
    const [tasks, handoffs] = await Promise.all([call('ProjectTasks', view.id), call('ProjectHandoffs', view.id)]);
    view.tasks = [...tasks, ...handoffs].sort((a, b) => Number(active(b)) - Number(active(a)) || Date.parse(b.updated_at) - Date.parse(a.updated_at));
    view.error = '';
  } catch (error) {
    view.error = error?.message || String(error);
  } finally {
    view.pending = false;
    // A request for a closed dialog can resolve after another project opens.
    if (view === current && dialog.open) render();
  }
}

const completion = el('task-completion-dialog');
let selectedTask = null;
function showCompletion(task) {
  selectedTask = { project: current.id, task };
  el('task-completion-title').textContent = task.title;
  el('task-completion-note').value = '';
  el('task-completion-submit').disabled = false;
  setMessage('task-completion-error', '');
  completion.showModal();
}

el('task-completion-form').addEventListener('submit', async event => {
  event.preventDefault();
  const selection = selectedTask;
  const { project, task } = selection;
  const note = el('task-completion-note').value.trim();
  if (!note || new TextEncoder().encode(note).length > 2048) {
    setMessage('task-completion-error', t('taskResultLength'));
    return;
  }
  const submit = el('task-completion-submit');
  submit.disabled = true;
  try {
    await call('CompleteProjectTask', project, task.id, task.revision, note);
    if (selection === selectedTask && completion.open) completion.close();
    await refreshProjectTasks();
  } catch (error) {
    if (selection === selectedTask) setMessage('task-completion-error', translateError(error?.message || String(error)));
  } finally {
    if (selection === selectedTask) submit.disabled = false;
  }
});
el('cancel-task-completion').addEventListener('click', () => completion.close());

export function updateTaskDialog(entry, running) {
  if (!dialog.open) return;
  if (entry?.ID !== current?.id) {
    if (completion.open) completion.close();
    dialog.close();
    return;
  }
  el('project-tasks-project').textContent = projectName(entry);
  el('project-tasks-offline').hidden = running;
  render();
}

export function showProjectTasks(entry, running) {
  if (!entry) return;
  current = { id: entry.ID, tasks: null, error: '', pending: false, rendered: '' };
  filters.querySelector('[value="all"]').checked = true;
  dialog.showModal();
  updateTaskDialog(entry, running);
  el('project-tasks-results').scrollTop = 0;
  void refreshProjectTasks();
}

filters.addEventListener('change', () => {
  render();
  el('project-tasks-results').scrollTop = 0;
});
el('refresh-project-tasks').addEventListener('click', refreshProjectTasks);
dialog.addEventListener('close', () => {
  if (!dialog.open) current = null;
});
