const day = 24 * 60 * 60 * 1000;
const waitingStates = ['requested', 'waiting', 'issue'];
const openStates = [...waitingStates, 'working'];
const unsuccessful = ['declined', 'failed', 'timed-out', 'interrupted'];
const states = [...openStates, ...unsuccessful, 'completed', 'cancelled', 'closed'];

// Work needs attention only if somebody at this PC can do something about it,
// and the help says what. The state alone would read as if others were due.
const duties = {
  'help-accept': 'duty-accept', 'help-question': 'duty-answer', 'help-reply': 'duty-answer',
  'help-inputs': 'duty-inputs', 'help-silent': 'duty-silent', 'help-close': 'duty-close',
};

// The questions about a task that its owner still has to answer.
export function openQuestions({ questions, revision }) {
  return questions?.filter(({ answer, kind, task_revision: asked }) =>
    (!answer || (answer.outcome === 'unknown' && answer.source !== 'interactive')) && (kind !== 'completion' || asked === revision)) ?? [];
}

// An agent that has not reported since its last turn is nothing unusual, so a
// task has to stay silent for a day first. On another PC, which may only be
// switched off, somebody can judge that better, so it takes a week there.
function reportState(task, now) {
  const verdict = task.completion_review?.outcome;
  if (task.status !== 'working') {
    return { state: 'completed', label: verdict === 'closed' ? 'taskClosed' : 'work-completed' };
  }
  const unanswered = openQuestions(task);
  const asked = unanswered.some(({ automatic }) => !automatic);
  let label = 'work-working';
  // A review that lacked evidence is over, although the owner can still answer.
  if (verdict === 'unknown') label = unanswered.some(({ kind }) => kind !== 'completion') ? 'taskAnswerPending' : 'taskEvidencePending';
  else if (unanswered.some(({ kind }) => kind === 'completion')) label = 'taskCheckingOwner';
  else if (asked) label = 'taskAnswerPending';
  else if (task.awaiting_report) label = 'taskAwaitingReport';
  else if (task.needs_confirmation) label = 'taskUnconfirmed';
  else if (verdict === 'working') label = 'taskOwnerWorking';

  const silent = task.needs_confirmation ? now - Date.parse(task.updated_at) : 0;
  let help = '';
  if (task.can_complete && asked) help = 'help-question';
  // An entry without any report goes by itself on the PC that has it.
  else if (task.can_complete && silent >= day && (task.note || !task.provisional)) help = 'help-silent';
  else if (task.can_close && silent >= 7 * day) help = 'help-close';
  return { state: unanswered.length || task.needs_confirmation ? 'waiting' : 'working', label, help };
}

// How far a request to another PC has come. The receiving PC settles what stops
// it there, and the requesting PC answers and learns about a failure for a day.
function handoffState(job, now) {
  const state = states.includes(job.state) ? job.state : job.status; // A newer version may have more states.
  const { local_requester: requester, local_worker: worker } = job;
  let help = '';
  if (worker && !job.service && (state === 'requested' || (state === 'issue' && job.replied))) help = 'help-accept';
  else if (requester && job.inputs_changed) help = 'help-inputs';
  else if (state === 'issue' && job.code) help = worker ? 'help-' + job.code : '';
  else if (state === 'issue') help = requester && !job.replied ? 'help-reply' : '';
  else if (requester && unsuccessful.includes(state) && now - Date.parse(job.updated_at) < day) help = 'help-failed';

  let label = 'work-' + state;
  if (job.app_stopping) label = 'appStopping';
  else if (state === 'working' && job.app_step?.status === 'error') label = 'appScriptError';
  else if (state === 'issue' && !help) label = 'workIssueElsewhere';
  return { state, label, help };
}

// Tasks and requests share one list, so they also share their states.
export function workState(work, now = Date.now()) {
  const { state, label, help = '' } = 'state' in work ? handoffState(work, now) : reportState(work, now);
  const progress = waitingStates.includes(state) ? 'waiting' : state;
  return { label: duties[help] ?? label, help, open: openStates.includes(state), attention: Boolean(help), tone: help ? 'request' : progress };
}

// The device that has a task or request now, and whether it is this PC.
export function workPlace(work) {
  if (!('state' in work)) return { device: work.device, own: Boolean(work.can_complete) };
  if (work.worker_device) return { device: work.worker_device, own: Boolean(work.local_worker) };
  return { device: work.device, own: Boolean(work.local_requester) };
}

// What needs somebody at this PC comes first, then what still runs.
export function sortWork({ tasks, handoffs } = {}, currentOnly = false) {
  const now = Date.now();
  const rows = [];
  for (const list of [tasks, handoffs]) {
    for (const work of list ?? []) {
      const state = workState(work, now);
      if (currentOnly && workFilters.finished(state)) continue;
      rows.push({ work, rank: state.attention ? 0 : state.open ? 1 : 2, updated: Date.parse(work.updated_at) });
    }
  }
  return rows.sort((a, b) => a.rank - b.rank || b.updated - a.updated).map(({ work }) => work);
}

// Every place that counts or lists work uses these, so that the numbers agree.
export const workFilters = {
  all: () => true,
  working: ({ open, attention }) => open && !attention,
  issue: ({ attention }) => attention,
  finished: ({ open, attention }) => !open && !attention,
};

// Counts do not depend on the order of the rows. Use one reference time
// for all entries, including failures that stop needing attention after a day.
export function countWork({ tasks, handoffs } = {}, filter, now = Date.now(), since = null) {
  if (filter === 'all' && since === null) return (tasks?.length ?? 0) + (handoffs?.length ?? 0);
  const matches = workFilters[filter];
  let total = 0;
  for (const list of [tasks, handoffs]) {
    for (const work of list ?? []) {
      if (matches(workState(work, now)) && (since === null || Date.parse(work.updated_at) > since)) total++;
    }
  }
  return total;
}

export function currentWork(answer) {
  return sortWork(answer, true);
}

// What ended while the person was away for less than a day.
export function lastFinished(answer, now = Date.now()) {
  return countWork(answer, 'finished', now, now - day);
}
