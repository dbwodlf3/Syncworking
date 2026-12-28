import { dateFormat, t, timeAgo } from './i18n.js';
import { recentLimit } from './project-now.js';
import { el, setLabel, setText, updateRows } from './ui.js';

const keyOf = ({ DeviceID, FolderID, Path, Time }) => [DeviceID, FolderID, Path, Time].join('/');

// The last changes of a project. After a break, the ones that were not here
// before stand out until the person leaves the page or the window.
export function createRecentChanges({ showHistory }) {
  let project = '';
  let seen = null; // What was listed at the last visit, or nothing on the first.
  let listed = [];

  function remember() {
    if (!project || !listed.length) return;
    try { localStorage.setItem('seen-changes/' + project, JSON.stringify(listed)); } catch { /* Every change looks known. */ }
  }

  function visit(id) {
    remember();
    project = id;
    listed = [];
    try { seen = JSON.parse(localStorage.getItem('seen-changes/' + id)); } catch { seen = null; }
    if (!Array.isArray(seen)) seen = null;
  }

  document.addEventListener('visibilitychange', () => {
    if (document.hidden) remember();
    else if (listed.length) seen = listed;
  });

  function setup(row) {
    row.querySelector('button').addEventListener('click', () => {
      const { change } = row.item;
      showHistory(project, { file: change, device: change.DeviceID, name: change.Device }, 7);
    });
  }

  function paint(row, item) {
    const { change, own, fresh } = item;
    const { Folder, Path, Time, DeviceID } = change;
    const parts = Path.split('/');
    const name = parts.pop();
    const names = [own ? t('thisPC') : change.Device || DeviceID.split('-')[0], !change.AuthorVerified && t('activityUnverified')];
    const device = names.filter(Boolean).join(' · ');
    row.classList.toggle('new-change', fresh);
    setText(row.querySelector('strong'), name);
    setText(row.querySelector('.path'), [Folder, ...parts].join('/'));
    setText(row.querySelector('.recent-origin span'), device);
    const time = row.querySelector('time');
    time.dateTime = Time;
    time.title = dateFormat().format(new Date(Time));
    setText(time, timeAgo(Time));
    setLabel(row.querySelector('button'), t('activityHistory'), [[Folder, Path].join('/'), device, time.textContent, fresh && t('newSinceVisit')].filter(Boolean).join(' · '));
  }

  return function render({ id, state, now: { changes, changesFailed } }) {
    if (id !== project) visit(id);
    if (!state?.Entry) return;
    // Until the engine has answered, this PC cannot tell its own changes from those of others.
    const { deviceId } = state.Sync;
    const items = (changes?.Changes ?? []).map((change) => {
      const [key, own] = [keyOf(change), change.DeviceID === deviceId];
      return { id: key, change, own, fresh: Boolean(seen && deviceId) && !own && !seen.includes(key) };
    });
    if (items.length && deviceId) listed = items.map(({ id }) => id);
    updateRows(el('recent-changes'), items, 'recent-change-row', setup, paint);
    let message = '';
    if (changesFailed) message = t('recentFailed');
    else if (!changes) message = t('activityLoading');
    else if (changes.Indexing) message = t('activityIndexing');
    else if (!items.length) message = t('recentEmpty');
    else if (items.length === recentLimit && items.at(-1).fresh) message = t('recentMore');
    setText(el('recent-status'), message);
  };
}
