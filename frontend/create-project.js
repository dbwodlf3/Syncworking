import { call } from './desktop.js';
import { t } from './i18n.js';
import { maxProjectFolders } from './project.js';
import { el, setMessage } from './ui.js';

export function createProjectForm({ openFolderButton, perform, notice, showError, binary, onCreated }) {
  const draft = [];
  let attempted = false;
  let busy = false;
  let previewRequest = 0;

  function resetValidation() {
    attempted = false;
  }

  function paintValidation() {
    const name = el('name');
    const space = el('create-space');
    for (const [field, missing] of [
      [name, !name.value.trim()],
      [space, !space.value],
      [el('choose-folder'), !draft.length],
    ]) {
      const invalid = attempted && missing;
      const error = el(field.id + '-error');
      if (error.hidden === !invalid) continue;
      error.hidden = !invalid;
      if (invalid) {
        field.setAttribute('aria-invalid', 'true');
        field.setAttribute('aria-describedby', error.id);
      } else {
        field.removeAttribute('aria-invalid');
        field.removeAttribute('aria-describedby');
      }
    }
    el('create-folders-hint').hidden = attempted && !draft.length;
  }

  function updateControls(disabled) {
    busy = disabled;
    paintValidation();
    el('choose-folder').disabled = busy || draft.length >= maxProjectFolders;
    for (const open of el('selected-folders').querySelectorAll('.open-folder')) {
      open.disabled = busy || !open.dataset.path;
    }
    for (const remove of el('selected-folders').querySelectorAll('.draft-folder-remove')) {
      remove.disabled = busy;
    }
  }

  function addNamedFolder(name) {
    if (draft.some((folder) => folder.name?.toLocaleLowerCase() === name.toLocaleLowerCase())) {
      throw new Error('프로젝트 저장 경로에 같은 이름의 폴더가 있습니다');
    }
    draft.push({ name });
    render();
  }

  function linkFolder(path) {
    if (!draft.some((folder) => folder.path === path)) draft.push({ path });
    render();
  }

  function render() {
    const list = el('selected-folders');
    list.replaceChildren(...draft.map(({ name, path }, index) => {
      const segments = path?.split(path.includes('/') ? '/' : '\\').filter(Boolean);
      const title = name || segments.at(-1) || path;
      const item = el('draft-folder-row').content.firstElementChild.cloneNode(true);
      item.querySelector('strong').textContent = title;
      const status = item.querySelector('.draft-folder-name span');
      status.hidden = !name;
      if (name) status.textContent = t('plannedFolder');
      item.querySelector('.draft-folder-path').textContent = path || '';
      item.querySelector('.draft-folder-actions').prepend(openFolderButton(title, path || '', Boolean(name)));
      const remove = item.querySelector('.draft-folder-remove');
      remove.title = t('removeFromList');
      remove.setAttribute('aria-label', `${remove.title} · ${title}`);
      remove.addEventListener('click', () => {
        draft.splice(index, 1);
        render();
        const remaining = list.querySelectorAll('.draft-folder-remove');
        (remaining[index] || remaining[index - 1] || el('choose-folder')).focus();
      });
      return item;
    }));
    list.hidden = !draft.length;
    el('create-folders-empty').hidden = Boolean(draft.length);
    updateControls(busy);
    refreshStorage();
  }

  function paintStorage(preview) {
    const directory = preview?.Directory || '';
    el('create-storage-default').hidden = Boolean(directory);
    setMessage('create-storage-path', directory);
    const rows = el('selected-folders').children;
    draft.forEach(({ name }, index) => {
      if (!name) return;
      const path = preview?.Paths?.[name];
      const detail = rows[index].querySelector('.draft-folder-path');
      detail.textContent = path || (directory ? t('storageBaseFolder', { path: directory }) : '');
      const open = rows[index].querySelector('.open-folder');
      open.dataset.path = path || directory;
      open.disabled = busy || !open.dataset.path;
    });
  }

  async function refreshStorage() {
    paintValidation();
    const request = ++previewRequest;
    const name = el('name').value.trim();
    const space = el('create-space').value;
    paintStorage(null);
    if (!space) return;
    try {
      const names = draft.flatMap(({ name }) => name ? [name] : []);
      const preview = await call('PreviewProjectFolders', space, name, names);
      if (request === previewRequest) paintStorage(preview);
    } catch (error) {
      if (request === previewRequest && !el('create-panel').hidden) showError(error);
    }
  }

  el('create-space').addEventListener('change', refreshStorage);
  el('name').addEventListener('input', refreshStorage);

  el('host').addEventListener('submit', (event) => {
    event.preventDefault();
    if (busy) return;
    attempted = true;
    paintValidation();
    const missing = el('host').querySelector('[aria-invalid="true"]');
    if (missing) {
      notice();
      missing.focus();
      return;
    }
    perform(createProject);
  });

  async function createProject() {
    const spaceID = el('create-space').value;
    const paths = draft.flatMap(({ path }) => path ? [path] : []);
    const names = draft.flatMap(({ name }) => name ? [name] : []);
    const created = await call('CreateProjectWithFolders', spaceID, el('name').value.trim(), paths, names, binary());
    attempted = false;
    draft.length = 0;
    el('host').reset();
    el('create-space').value = spaceID;
    render();
    await onCreated(created);
  }

  return { addNamedFolder, linkFolder, render, refreshStorage, resetValidation, updateControls };
}
