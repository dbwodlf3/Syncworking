import { call } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { projectName } from './project-list.js';
import { el, setMessage } from './ui.js';

const dialog = el('project-tasks-dialog');
const filters = el('project-task-filters');
const list = el('project-task-list');
let current = null;

const states = { working: 'tasksWorking', completed: 'tasksCompleted', requested: 'handoffRequested', issue: 'handoffIssue', declined: 'handoffDeclined' };
const active = task => ['working', 'requested', 'issue'].includes(task.status);

function taskRow(task, dates) {
  const item = el('project-task-row').content.firstElementChild.cloneNode(true);
  item.dataset.status = task.status;
  item.querySelector('h3').textContent = task.title;
  item.querySelector('.task-state').textContent = t(states[task.status]);
  const owner = [task.agent, task.device].filter(Boolean).join(' · ');
  const worker = [task.worker_agent, task.worker_device].filter(Boolean).join(' · ');
  item.querySelector('.task-owner').textContent = worker ? owner + ' → ' + worker : owner;
  const time = item.querySelector('time');
  time.dateTime = task.updated_at;
  time.textContent = t('taskUpdatedAt', { time: dates.format(new Date(task.updated_at)) });
  const scope = item.querySelector('.task-scope');
  if (task.output_paths) scope.previousElementSibling.dataset.i18n = 'handoffOutputs';
  scope.textContent = task.output_paths?.join('\n') ?? task.scope;
  const note = item.querySelector('.task-note');
  note.textContent = task.note;
  note.parentElement.hidden = !task.note;
  const reply = item.querySelector('.task-reply');
  reply.textContent = task.reply ?? '';
  reply.parentElement.hidden = !task.reply;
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
    if (task.status === 'issue' || task.status === 'completed') counts[task.status]++;
  }
  for (const label of filters.querySelectorAll('label')) {
    label.querySelector('.task-count').textContent = tasks ? counts[label.control.value].toLocaleString(locale()) : '';
  }
  const visible = (tasks ?? []).filter(task => filter === 'all' || (filter === 'working' ? active(task) : task.status === filter));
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

export function updateTaskDialog(entry, running) {
  if (!dialog.open) return;
  if (entry?.ID !== current?.id) {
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
