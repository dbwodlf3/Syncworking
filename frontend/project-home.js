import { locale, t } from './i18n.js';
import { filterProjects, syncSummary } from './project.js';
import { button, el, setMessage } from './ui.js';

export function createProjectHome({ openProject, openConflicts }) {
  const search = el('home-query');
  const filter = el('home-attention');
  const list = el('home-projects');
  let items = [];
  let attentionOnly = false;
  let lastKey;

  function projectRow(item) {
    const row = el('home-project-row').content.firstElementChild.cloneNode(true);
    const open = row.querySelector('.home-project');
    open.id = 'home-project-' + item.id;
    open.addEventListener('click', () => openProject(item.id));
    const name = open.querySelector('strong');
    name.textContent = name.title = item.name;
    const detail = open.querySelector('small');
    detail.textContent = detail.title = [item.space, item.status !== 'waitingApproval' &&
      t('folderCount', { count: item.folders.length })].filter(Boolean).join(' · ');
    const status = open.querySelector('.home-state');
    status.dataset.status = item.issue ? 'issue' : item.status;
    status.textContent = t(item.issue ? 'syncIssue' : item.status);

    const actions = document.createElement('div');
    actions.className = 'home-row-actions';
    function action(label, kind, handler) {
      const control = button(label, handler);
      control.classList.add(kind);
      control.id = 'home-' + kind + '-' + item.id;
      control.setAttribute('aria-label', label + ' · ' + item.name);
      control.setAttribute('aria-haspopup', 'dialog');
      actions.append(control);
    }
    if (item.conflicts) {
      action(t('conflictCount', { count: item.conflicts }), 'conflict-badge', () => openConflicts(item.id));
    }
    if (item.approval) action(t('reviewJoin'), 'review-request', () => openProject(item.id, 'approval'));
    if (actions.childElementCount) row.append(actions);
    return row;
  }

  function paintRows() {
    const matches = filterProjects(items, search.value, attentionOnly, locale());
    const focused = list.contains(document.activeElement) ? document.activeElement : null;
    const fallback = focused?.closest('li').firstElementChild.id;
    list.replaceChildren(...matches.map(projectRow));
    if (focused) (el(focused.id) || el(fallback) || search).focus({ preventScroll: true });
    setMessage('home-empty', matches.length ? '' :
      t(attentionOnly && !search.value.trim() ? 'noProjectIssues' : 'noMatchingProjects'));
  }

  search.addEventListener('input', paintRows);
  filter.addEventListener('click', () => {
    attentionOnly = !attentionOnly;
    filter.setAttribute('aria-pressed', String(attentionOnly));
    paintRows();
  });

  return function render(next) {
    // Agent contacts and conflict contents can change without changing a row.
    const key = JSON.stringify([locale(), next]);
    if (key === lastKey) return;
    lastKey = key;
    items = next;
    if (!items.length) {
      search.value = '';
      attentionOnly = false;
      filter.setAttribute('aria-pressed', 'false');
    }
    el('home-intro').hidden = items.length > 0;
    el('home-library').hidden = !items.length;
    setMessage('home-count', items.length ? String(items.length) : '');
    el('attention-count').textContent = items.filter(item => item.needsAttention).length;
    paintRows();
  };
}

export function renderSyncSummary(state) {
  if (!state?.Entry) return;
  const sync = state.Sync;
  const summary = syncSummary(sync);
  const label = el('sync-state');
  label.dataset.status = summary;
  label.textContent = t(summary);
  setMessage('sync-remaining', sync.running && sync.remaining > 0 ? t('remaining', { count: sync.remaining }) : '');
  const peers = sync.peers || [];
  setMessage('sync-peers', sync.running && peers.length ?
    t('peerCount', { connected: peers.filter(peer => peer.connected).length, total: peers.length }) : '');
  el('review-join').hidden = !state.Pending || !sync.running;
}
