import { call } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { diffHunk } from './text-diff.js';
import { el, setMessage } from './ui.js';

const dialog = el('activity-history-dialog');
const select = el('activity-history-version');
const content = el('activity-history-diff');
const legend = dialog.querySelector('.history-legend');
const modeMessages = new Map([
  ['baseline', 'activityBaseline'], ['binary', 'activityBinary'], ['large', 'activityLimit'],
  ['same', 'sameConflictText'], ['pending', 'activityPending'],
]);
let view = null;
let request = 0;

function message(text, error = false) {
  el('activity-history-status').dataset.error = error;
  setMessage('activity-history-status', text);
  content.replaceChildren();
  legend.hidden = true;
}

async function showVersion() {
  const selected = view?.versions[select.selectedIndex];
  if (!selected) return;
  const token = ++request;
  const baseline = selected.Comparison === 'baseline' && selected.After;
  if (!baseline && selected.Comparison !== 'text') {
    message(t(modeMessages.get(selected.Comparison) ?? 'activityMetadataOnly'));
    return;
  }
  message(t('loadingComparison'));
  try {
    const result = baseline ? await call('ActivityVersionPreview', view.project, selected.After) :
      await call('CompareActivityVersions', view.project, selected.Before, selected.After);
    if (token !== request || !dialog.open) return;
    if (result.Mode === 'diff') {
      message('');
      content.replaceChildren(...result.Hunks.map(diffHunk));
      legend.hidden = false;
    } else if (baseline && result.Mode === 'text') {
      message(t('activityBaseline'));
      const preview = document.createElement('pre');
      preview.className = 'conflict-preview';
      preview.textContent = result.Text;
      content.append(preview);
    } else {
      message(t(modeMessages.get(result.Mode) ?? 'activityMetadataOnly'));
    }
  } catch (error) {
    if (token === request && dialog.open) message(translateError(error.message ?? String(error)), true);
  }
}

async function loadHistory() {
  const token = ++request;
  const priorTime = view.versions[select.selectedIndex]?.Time;
  const { project, device, file, days } = view;
  select.disabled = true;
  message(t('activityLoading'));
  try {
    const versions = await call('ProjectFileHistory', project, device, file.FolderID, file.Path, days);
    if (token !== request || !dialog.open) return;
    view.versions = versions ?? [];
    const dates = new Intl.DateTimeFormat(locale(), { dateStyle: 'medium', timeStyle: 'medium' });
    select.replaceChildren(...view.versions.map(v => {
      const date = dates.format(new Date(v.Time));
      return new Option(v.AuthorVerified ? date : date + ' · ' + t('activityUnverified'), v.Time);
    }));
    if (!view.versions.length) {
      message(t('activityEmpty'));
      return;
    }
    if (view.versions.some(v => v.Time === priorTime)) select.value = priorTime;
    select.disabled = view.versions.length < 2;
    await showVersion();
  } catch (error) {
    if (token === request && dialog.open) message(translateError(error.message ?? String(error)), true);
  }
}

export function showActivityHistory(project, name, device, file, days) {
  view = { project, device, file, days, versions: [] };
  el('activity-history-device').textContent = name || device.split('-')[0];
  el('activity-history-title').textContent = file.Path.split('/').at(-1);
  el('activity-history-path').textContent = file.Folder + '/' + file.Path;
  select.replaceChildren();
  dialog.showModal();
  dialog.querySelector('.report-results').scrollTop = 0;
  void loadHistory();
}

select.addEventListener('change', showVersion);
el('refresh-activity-history').addEventListener('click', loadHistory);
dialog.addEventListener('close', () => {
  if (dialog.open) return;
  request++;
  view = null;
  content.replaceChildren();
});
