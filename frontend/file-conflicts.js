import { call } from './desktop.js';
import { dateFormat, fileSize, t, timeAgo } from './i18n.js';
import { baseName, projectConflicts, projectItems } from './project.js';
import { diffHunks, plainText, versionMarks } from './text-diff.js';
import { el, nameActions, openDialog, setLabel, setText, updateRows } from './ui.js';

const modes = { same: 'sameConflictText', binary: 'binaryConflictComparison', large: 'largeConflictComparison' };
const shortID = (deviceID) => deviceID.slice(0, 7);

// Syncthing keeps the previous content of a file under a name that says when
// that happened and which device made the version that took its place.
function originOf(path) {
  const [, year, month, day, hour, minute, second, device] =
    baseName(path).match(/^.*\.sync-conflict-(\d{4})(\d\d)(\d\d)-(\d\d)(\d\d)(\d\d)-([A-Z2-7]{7})(?:\.[^.]*)?$/s) ?? [];
  return { device, time: year && new Date(year, month - 1, day, hour, minute, second) };
}

export function createFileConflicts({ attempt, report }) {
  const dialog = el('file-conflicts-dialog');
  const detail = el('conflict-detail-dialog');
  const files = el('conflict-detail-files');
  const content = el('conflict-detail-content');
  let project = '';
  let catalog = null;
  let request = 0;
  let own = ''; // This PC and the names of the others, by the start of their IDs.
  let names = null;

  const show = (path) => attempt(() => call('ShowConflictFile', project, path));

  async function loadNames() {
    const id = project;
    const [status, recent] = await Promise.allSettled([call('Status', id), call('RecentChanges', id, 100)]);
    if (id !== project) return;
    const { deviceId = '', peers } = status.value?.Sync ?? {};
    own = shortID(deviceId);
    names = new Map([
      ...(recent.value?.Changes ?? []).map(({ DeviceID, Device }) => [shortID(DeviceID), Device]),
      ...(peers ?? []).map((peer) => [shortID(peer.id), peer.displayName || peer.name]),
    ]);
    renderList();
  }

  function reasonFor(device) {
    if (!device) return '';
    if (!names) return '\u00a0'; // Keeps the line free for the name.
    return device === own ? t('conflictReasonOwn') : t('conflictReason', { device: names.get(device) || device });
  }

  function setupCopy(row) {
    const on = (action, handler) => row.querySelector(`[data-action="${action}"]`).addEventListener('click', handler);
    on('compare', () => compare(row.item.original, row.item.id));
    on('copy', () => openFile(row.item.id, true));
    on('show', () => show(row.item.id));
  }

  function paintCopy(row, { id, missing }) {
    const { device, time } = originOf(id);
    setText(row.querySelector('.conflict-copy-origin'), [t('conflictCopy'), time && timeAgo(time)].filter(Boolean).join(' · '));
    row.querySelector('.conflict-copy-origin').title = [time && dateFormat().format(time), baseName(id)].filter(Boolean).join('\n');
    setText(row.querySelector('.conflict-reason'), missing ? t('conflictReasonMissing') : reasonFor(device));
    row.querySelector('[data-action="compare"]').hidden = missing;
    nameActions(row, baseName(id));
  }

  function setupConflict(row) {
    row.querySelector('[data-action="original"]').addEventListener('click', () => openFile(row.item.id));
  }

  function paintConflict(row, { id, copies, missing }) {
    const name = baseName(id);
    setText(row.querySelector('.conflict-name'), name);
    setText(row.querySelector('.path'), id.slice(0, -name.length - 1)); // In full, because parallel folders have the same end.
    nameActions(row.querySelector('.record'), name);
    row.querySelector('[data-action="original"]').hidden = missing;
    updateRows(row.querySelector('ul'), copies, 'conflict-copy-row', setupCopy, paintCopy);
  }

  function renderList() {
    const conflicts = projectConflicts(catalog, project);
    el('no-file-conflicts').hidden = conflicts.length > 0;
    // It ends with deleting the copy, which can be all that is left of a file.
    setText(el('file-conflicts-help'), conflicts.some(({ Missing }) => !Missing) && t('conflictHelp'));
    updateRows(el('file-conflict-list'), conflicts.map(({ Original, Copies, Missing: missing = false }) => ({
      id: Original, missing, copies: Copies.map((path) => ({ id: path, original: Original, missing })),
    })), 'conflict-row', setupConflict, paintConflict);
  }

  function setupFile(row) {
    const on = (action, handler) => row.querySelector(`[data-action="${action}"]`).addEventListener('click', handler);
    on('open', () => attempt(() => call('OpenConflictFile', project, row.item.id, true)));
    on('show', () => show(row.item.id));
  }

  function paintFile(row, { id, version, copy }) {
    const label = t(copy ? 'conflictCopy' : 'originalFile');
    const name = row.querySelector('strong');
    setText(name, label);
    name.dataset.kind = copy ? 'copy' : 'original';
    setText(row.querySelector('.file-version'), version && [
      t('modifiedAt', { time: dateFormat('medium').format(new Date(version.Modified)) }), fileSize(version.Size),
    ].join(' · '));
    setText(row.querySelector('.path'), id);
    row.querySelector('[data-action="show"]').hidden = !copy;
    for (const [action, key] of [['open', 'openInSystem'], ['show', 'showInFolder']]) {
      setLabel(row.querySelector(`[data-action="${action}"]`), t(key), label);
    }
  }

  const renderFiles = (rows) => updateRows(files, rows, 'conflict-file-row', setupFile, paintFile);

  function openDetail(kind, rows) {
    setText(el('conflict-detail-kind'), t(kind));
    setText(el('conflict-detail-title'), baseName(rows[0].id));
    setText(el('conflict-detail-message'), '');
    files.classList.toggle('versions', rows.length > 1);
    content.replaceChildren();
    renderFiles(rows);
    openDialog(detail);
  }

  // Shows a text file here and hands anything else to its own program.
  async function openFile(path, copy = false) {
    const latest = ++request;
    await attempt(async () => {
      const result = await call('OpenConflictFile', project, path, false);
      if (latest !== request || !dialog.open || result?.Mode !== 'text') return;
      openDetail('filePreview', [{ id: path, copy }]);
      content.replaceChildren(plainText(result.Text));
    });
  }

  async function compare(original, copy) {
    const latest = ++request;
    openDetail('compareFiles', [{ id: original }, { id: copy, copy: true }]);
    setText(el('conflict-detail-message'), t('loadingComparison'));
    try {
      const { Mode, Hunks, Original, Copy } = await call('CompareConflictFiles', project, original, copy);
      if (latest !== request || !detail.open) return;
      renderFiles([{ id: original, version: Original }, { id: copy, copy: true, version: Copy }]);
      setText(el('conflict-detail-message'), modes[Mode] && t(modes[Mode]));
      if (Mode === 'diff') content.replaceChildren(...diffHunks(Hunks, versionMarks));
    } catch (error) {
      if (latest !== request || !detail.open) return;
      setText(el('conflict-detail-message'), '');
      report(error);
    }
  }

  dialog.addEventListener('close', () => { request++; });
  detail.addEventListener('close', () => {
    request++;
    content.replaceChildren();
  });

  return {
    open(id, latest) {
      if (id !== project) names = null;
      project = id;
      catalog = latest;
      setText(el('conflict-project-name'), projectItems(catalog, '').find((item) => item.id === id)?.name);
      renderList();
      openDialog(dialog);
      loadNames();
    },
    render({ id, catalog: latest }) {
      catalog = latest;
      const count = projectConflicts(catalog, id).length;
      const notice = el('project-conflicts');
      notice.hidden = !count;
      setText(notice.querySelector('.state'), t('fileConflictCount', { count }));
      if (dialog.open) renderList();
    },
  };
}
