import { call } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { focusProjectButton, projectConflicts, projectName } from './project-list.js';
import { button, el, row, setMessage } from './ui.js';

let conflictProject = '';
const conflictDialog = el('file-conflicts-dialog');
const conflictDetail = el('conflict-detail-dialog');
let conflictListKey = '';
let conflictRequest = 0;

export function renderFileConflicts(projects, selected) {
  const count = projectConflicts(projects, selected).length;
  el('project-file-conflicts').hidden = !count;
  el('project-file-conflicts').textContent = t('fileConflictCount', { count });
  if (conflictDialog.open) renderConflictList(projects);
}

function renderConflictList(projects) {
  const entry = projects?.Projects?.find((entry) => entry.ID === conflictProject);
  el('conflict-project-name').textContent = projectName(entry);
  const conflicts = projectConflicts(projects, conflictProject);
  const key = JSON.stringify([conflictProject, locale(), conflicts]);
  if (key === conflictListKey) return;
  conflictListKey = key;
  el('no-file-conflicts').hidden = conflicts.length > 0;
  el('file-conflict-list').replaceChildren(...conflicts.map((conflict) => {
    const projectID = conflictProject;
    const item = row(conflict.Original, '', button(t('openOriginal'), () => openConflictContent(projectID, conflict.Original)));
    const copies = document.createElement('ul');
    copies.className = 'records conflict-copies';
    for (const copy of conflict.Copies) {
      const actions = document.createElement('div');
      actions.className = 'conflict-actions';
      actions.append(
        button(t('openConflictCopy'), () => openConflictContent(projectID, copy)),
        button(t('compareFiles'), () => compareConflictContent(projectID, conflict.Original, copy)),
      );
      copies.append(row(t('conflictCopy'), copy, actions));
    }
    item.append(copies);
    return item;
  }));
}

function conflictError(error, target = 'file-conflict-error') {
  setMessage(target, translateError(error?.message || String(error)));
}

function showConflictDetail(title, projectID, files) {
  el('conflict-detail-title').textContent = t(title);
  setMessage('conflict-detail-message');
  el('conflict-detail-content').replaceChildren();
  el('conflict-detail-files').replaceChildren(...files.map(({ label, path }) =>
    row(t(label), path, button(t('openInSystem'), async () => {
      setMessage('conflict-detail-message');
      try { await call('OpenConflictFile', projectID, path, true); }
      catch (error) { conflictError(error, 'conflict-detail-message'); }
    }))
  ));
  conflictDetail.showModal();
}

async function openConflictContent(projectID, path) {
  const request = ++conflictRequest;
  setMessage('file-conflict-error');
  try {
    const result = await call('OpenConflictFile', projectID, path, false);
    if (request !== conflictRequest || !conflictDialog.open || result?.Mode !== 'text') return;
    showConflictDetail('filePreview', projectID, [{ label: 'filePath', path }]);
    const preview = document.createElement('pre');
    preview.className = 'conflict-preview';
    preview.textContent = result.Text || '';
    el('conflict-detail-content').append(preview);
  } catch (error) {
    if (request === conflictRequest && conflictDialog.open) conflictError(error);
  }
}

function diffLine(line) {
  const display = document.createElement('div');
  display.className = 'conflict-diff-line';
  display.dataset.kind = line.Kind;
  const mark = line.Kind === 'original' ? '−' : line.Kind === 'copy' ? '+' : ' ';
  for (const value of [line.OriginalLine || '', line.CopyLine || '', mark, line.Text]) {
    const field = document.createElement('span');
    field.textContent = value;
    display.append(field);
  }
  return display;
}

function diffHunk(lines) {
  const group = document.createElement('div');
  group.className = 'conflict-diff-hunk';
  group.append(...lines.map(diffLine));
  return group;
}

async function compareConflictContent(projectID, original, copy) {
  const request = ++conflictRequest;
  showConflictDetail('compareFiles', projectID, [
    { label: 'originalFile', path: original },
    { label: 'conflictCopy', path: copy },
  ]);
  const content = el('conflict-detail-content');
  setMessage('conflict-detail-message', t('loadingComparison'));
  try {
    const result = await call('CompareConflictFiles', projectID, original, copy);
    if (request !== conflictRequest || !conflictDetail.open) return;
    const messages = { same: 'sameConflictText', binary: 'binaryConflictComparison', large: 'largeConflictComparison' };
    setMessage('conflict-detail-message', messages[result.Mode] ? t(messages[result.Mode]) : '');
    if (result.Mode !== 'diff') return;
    content.replaceChildren(...result.Hunks.map(diffHunk));
  } catch (error) {
    if (request === conflictRequest && conflictDetail.open) conflictError(error, 'conflict-detail-message');
  }
}

export function showFileConflicts(id, projects) {
  conflictRequest++;
  conflictProject = id;
  setMessage('file-conflict-error');
  conflictDialog.showModal();
  renderConflictList(projects);
}

conflictDialog.addEventListener('close', () => {
  if (conflictDialog.open) return;
  if (document.activeElement === document.body) focusProjectButton(conflictProject, true);
  conflictProject = '';
});
conflictDetail.addEventListener('close', () => {
  if (!conflictDetail.open) el('conflict-detail-content').replaceChildren();
});
