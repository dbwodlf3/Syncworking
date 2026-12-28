import { call, errorText } from './desktop.js';
import { dateFormat, t, translateError } from './i18n.js';
import { changeMarks, diffHunks, plainText } from './text-diff.js';
import { el, openDialog, setMessage, setOptions, setText } from './ui.js';

const modeTexts = {
  baseline: 'activityBaseline', binary: 'activityBinary', large: 'activityLimit',
  same: 'sameConflictText', pending: 'activityPending',
};

// A clock can give several edits the same timestamp. Keep the selection
// with the recorded text even when another version arrives during indexing.
const versionKey = ({ Time, Comparison, Before, After }) => [Time, Comparison, Before, After].join('/');

// The app indexes a long history in steps, and each answer holds what is ready.
// Asks until all of it is there or the person has gone on to something else.
export async function readHistory(method, args, isCurrent, show) {
  for (;;) {
    if (document.hidden) {
      await new Promise((resolve) => document.addEventListener('visibilitychange', resolve, { once: true }));
      if (!isCurrent()) return;
      continue;
    }
    const answer = await call(method, ...args);
    if (!isCurrent()) return;
    show(answer);
    if (!answer.Indexing) return;
    await new Promise((resolve) => setTimeout(resolve, 250));
    if (!isCurrent()) return;
  }
}

export function createActivityHistory() {
  const dialog = el('activity-history-dialog');
  const select = el('activity-history-version');
  const content = el('activity-history-diff');
  const legend = el('activity-history-legend');
  let view = null;
  let versions = [];
  let compared = ''; // The version whose text is shown.
  let reading = 0;
  let comparing = 0;

  function show(message, nodes = [], error = false) {
    setMessage('activity-history-status', message, error);
    legend.hidden = true;
    content.replaceChildren(...nodes);
  }

  async function showVersion() {
    const latest = ++comparing;
    const { Comparison: comparison, Before: before, After: after } = versions[select.selectedIndex];
    compared = versionKey(versions[select.selectedIndex]);
    const first = comparison === 'baseline' && after;
    if (!first && comparison !== 'text') {
      show(t(modeTexts[comparison] ?? 'activityMetadataOnly'));
      return;
    }
    show(t('loadingComparison'));
    try {
      const result = first ? await call('ActivityVersionPreview', view.project, after) :
        await call('CompareActivityVersions', view.project, before, after);
      if (latest !== comparing) return;
      if (result.Mode === 'diff') {
        show('', diffHunks(result.Hunks, changeMarks));
        legend.hidden = false;
      } else if (first && result.Mode === 'text') show(t('activityBaseline'), [plainText(result.Text)]);
      else show(t(modeTexts[result.Mode] ?? 'activityMetadataOnly'));
    } catch (error) {
      if (latest === comparing) show(translateError(errorText(error)), [], true);
    }
  }

  function showVersions({ Versions, Indexing }) {
    if (!Versions.length && Indexing) {
      if (!versions.length) show(t('activityIndexing'));
      return;
    }
    const previous = select.selectedIndex > 0 && versionKey(versions[select.selectedIndex]);
    versions = Versions;
    const dates = dateFormat('medium');
    const times = versions.map(({ Time }) => dates.format(new Date(Time)));
    let ordinal = 0;
    setOptions(select, versions.map(({ Time, AuthorVerified }, i) => {
      const time = times[i];
      ordinal = time === times[i - 1] ? ordinal + 1 : 1;
      const suffix = ordinal > 1 || time === times[i + 1] ? ` · #${ordinal}` : '';
      const label = time + suffix;
      return [Time + suffix, AuthorVerified ? label : `${label} · ${t('activityUnverified')}`];
    }));
    select.disabled = versions.length < 2;
    if (!versions.length) {
      comparing++;
      compared = '';
      show(t('activityEmpty'));
      return;
    }
    select.selectedIndex = previous ? Math.max(0, versions.findIndex(v => versionKey(v) === previous)) : 0;
    if (versionKey(versions[select.selectedIndex]) !== compared) showVersion();
  }

  async function load() {
    const latest = ++reading;
    const isCurrent = () => latest === reading;
    const { project, device, file, days } = view;
    comparing++;
    compared = '';
    show(t('activityLoading'));
    try {
      await readHistory('ProjectFileHistory', [project, device, file.FolderID, file.Path, days], isCurrent, showVersions);
    } catch (error) {
      if (isCurrent()) show(translateError(errorText(error)), [], true);
    }
  }

  select.addEventListener('change', showVersion);
  el('refresh-activity-history').addEventListener('click', load);
  dialog.addEventListener('close', () => {
    reading++;
    comparing++;
    show('');
  });

  return function open(project, { name, device, file }, days) {
    view = { project, device, file, days };
    versions = [];
    setOptions(select, []);
    select.disabled = true;
    setText(el('activity-history-device'), name);
    setText(el('activity-history-title'), file.Path.slice(file.Path.lastIndexOf('/') + 1));
    setText(el('activity-history-path'), `${file.Folder}/${file.Path}`);
    openDialog(dialog);
    load();
  };
}
