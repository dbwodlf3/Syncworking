import { locale, t, timeAgo, translateError } from './i18n.js';
import { filterProjects, isSyncing } from './project.js';
import { el, setLabel, setState, setText, updateRows } from './ui.js';
import { countWork } from './work.js';

const needs = {
  error: { state: 'error', action: 'openProblem' },
  invite: { state: 'request', action: 'openProblem' },
  conflicts: { state: 'request', action: 'reviewConflicts' },
  work: { state: 'request', action: 'reviewTasks' },
  stopped: { state: 'request', action: 'startSync' },
};

// Home answers three questions at a glance: whether something needs this
// person, how each project is and what the others are doing in it.
export function createProjectHome({ openProject, openConflicts, openIssues, startAgain, leaveStopped, nearby }) {
  const search = el('home-query');
  let items = [];
  let now = () => ({});

  const count = (number) => number.toLocaleString(locale());

  function setupNeed(row) {
    const [act, dismiss] = row.querySelectorAll('button');
    if (row.item.kind === 'stopped') act.dataset.changes = dismiss.dataset.changes = 'last-running';
    act.addEventListener('click', () => {
      const { kind, item, items: stopped } = row.item;
      if (kind === 'conflicts') openConflicts(item.id);
      else if (kind === 'work') openIssues(item.id);
      else if (kind === 'stopped') startAgain(act, stopped.map(({ id }) => id));
      else openProject(item.id);
    });
    dismiss.addEventListener('click', leaveStopped);
  }

  function needText({ kind, item, count: number }) {
    if (kind === 'error') return translateError(item.reason);
    if (kind === 'invite') return t('managerNeedsInvite');
    if (kind === 'conflicts') return t('conflictNeed', { count: count(number), meaning: t('conflictMeaning') });
    if (kind === 'work') return t('workNeeds', { count: count(number) });
    return t('stoppedSince');
  }

  function paintNeed(row, need) {
    const { state, action } = needs[need.kind];
    const [act, dismiss] = row.querySelectorAll('button');
    const names = (need.items ?? [need.item]).map(({ name }) => name).join(', ');
    row.querySelector('.state').dataset.state = state;
    setText(row.querySelector('strong'), names);
    setText(row.querySelector('small'), needText(need));
    setText(act, t(action));
    act.classList.toggle('secondary', need.kind !== 'stopped');
    setLabel(act, act.textContent, names);
    dismiss.hidden = need.kind !== 'stopped';
    setLabel(dismiss, t('leaveStopped'), names);
  }

  function setup(row) {
    const { id } = row.item;
    const open = row.querySelector('button');
    open.id = 'home-project-' + id;
    open.addEventListener('click', () => openProject(id));
  }

  // Only what runs now is known to be true now.
  function facts(item) {
    const { state, join, file, reason, devices, manages, folders } = item;
    if (join || file) return [];
    if (!isSyncing(item)) return [t('folderCount', { count: count(folders.length) })];
    const { work, changes } = now(item.id);
    const unfinished = countWork(work, 'all') - countWork(work, 'finished');
    const last = !changes?.Indexing && changes?.Changes[0];
    // Any member can write a record without a signature in another one's name.
    const author = last && last.AuthorVerified && { device: last.Device || last.DeviceID.split('-')[0] };
    return [
      reason && state !== 'error' && t('checkedHourly'),
      devices.Total && manages && state !== 'offline' && t('peerCount', { connected: count(devices.Connected), total: count(devices.Total) }),
      unfinished && t('workOpen', { count: count(unfinished) }),
      last && t(author ? 'lastChange' : 'lastChangeTime', { time: timeAgo(last.Time), ...author }),
    ];
  }

  function paintRow(row, item) {
    const mark = row.querySelector('.state');
    setState(mark, item.state);
    mark.hidden = false;
    setText(row.querySelector('strong'), item.name);
    setText(row.querySelector('.home-space'), item.space);
    const state = row.querySelector('.home-state');
    state.dataset.state = item.state;
    setText(state, t('state-' + item.state));
    setText(row.querySelector('.home-facts'), facts(item).filter(Boolean).map((fact) => ` · ${fact}`).join(''));
  }

  function paintRows() {
    const matches = filterProjects(items, search.value, locale());
    updateRows(el('home-projects'), matches, 'home-project-row', setup, paintRow);
    setText(el('home-empty'), matches.length || !items.length ? '' : t('noMatchingProjects'));
  }

  search.addEventListener('input', paintRows);

  // Whether this PC knows by now if a project needs somebody.
  function isKnown(item) {
    const { work, workFailed } = now(item.id);
    return !['starting', 'unknown'].includes(item.state) && (!isSyncing(item) || Boolean(work && !workFailed));
  }

  // Answers the first question, for the title and the tray. There is no
  // all-clear before everything is known, and it does not hide a project whose
  // changes reach nobody now.
  function answer(waiting, reading) {
    if (waiting) return ['request', t('needsCount', { count: count(waiting) })];
    if (reading || !items.length || !items.every(isKnown)) return [];
    const alone = items.filter(({ state }) => state === 'offline').length;
    if (alone) return ['offline', [t('needsNone'), t('offlineCount', { count: count(alone) })].join(' · ')];
    return [items.every(({ state, reason }) => state === 'current' && !reason) ? 'current' : '', t('needsNone')];
  }

  // Whoever invites this PC looks for its name.
  function network() {
    const name = nearby.ownName();
    const devices = nearby.names();
    if (nearby.problem()) return nearby.problem();
    return devices.length ? t('homeNearby', { name, devices: devices.join(', ') }) : t('homeNearbyNone', { name });
  }

  return function render({ projects, open, stopped, requests, nowOf, outdated, searching, trayOnly }) {
    items = projects;
    now = nowOf;
    // One click starts the sync again, on which everything below it depends.
    const rows = [...stopped.length ? [{ id: 'stopped', kind: 'stopped', items: stopped }] : [], ...open];
    const waiting = requests + rows.length;
    const heading = el('home-title');
    const [state = '', text = ''] = answer(waiting, outdated || searching);
    setState(heading, state, text || t(items.length || outdated ? 'projects' : 'homeStart'));
    heading.classList.toggle('state', Boolean(state));
    if (trayOnly) return text;
    updateRows(el('project-needs'), rows, 'project-need', setupNeed, paintNeed);
    el('home-start').hidden = items.length > 0;
    setText(el('home-network'), network());
    setText(el('home-invites'), nearby.receiveHint());
    el('home-library').hidden = !items.length;
    // A few projects are found faster by looking than by typing.
    const few = items.length < 6;
    if (few) search.value = '';
    search.parentElement.hidden = few;
    setText(el('home-count'), items.length ? count(items.length) : '');
    const home = el('show-welcome');
    setText(el('needs-count'), waiting ? count(waiting) : '');
    setLabel(home, t('home'), waiting ? t('needsCount', { count: count(waiting) }) : '');
    paintRows();
    return text;
  };
}
