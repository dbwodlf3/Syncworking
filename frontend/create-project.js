import { call, errorText } from './desktop.js';
import { t, translateError } from './i18n.js';
import { baseName } from './project.js';
import { el, nameActions, setProblem, setText, updateRows } from './ui.js';

export function createProjectForm({ attempt, perform, notice, binary, openResult }) {
  const form = el('host');
  const nameField = el('name');
  const spaceField = el('create-space');
  let draft = []; // A folder with a path exists already. The others are created with the project.
  let attempted = false;
  let preview = null;
  let previewKey = '';

  const plannedNames = () => draft.filter(({ path }) => !path).map(({ name }) => name);

  function renderValidation() {
    for (const [field, missing] of [
      [nameField, !nameField.value.trim()], [el('choose-folder'), !draft.length],
    ]) setProblem(field, el(field.id + '-error'), attempted && missing);
    el('create-folders-hint').hidden = attempted;
  }

  function setupRow(row) {
    row.querySelector('[data-action="open"]').addEventListener('click', () => attempt(() => call('OpenFolder', row.item.path, false)));
    row.querySelector('[data-action="remove"]').addEventListener('click', () => {
      draft = draft.filter((folder) => folder !== row.item);
      render();
    });
  }

  function paintRow(row, { name, path }) {
    setText(row.querySelector('strong'), name);
    row.querySelector('.record-title small').hidden = Boolean(path);
    setText(row.querySelector('.path'), path || preview?.Paths?.[name] ||
      (preview?.Directory && t('storageBaseFolder', { path: preview.Directory })));
    row.querySelector('[data-action="open"]').hidden = !path;
    nameActions(row, name);
  }

  function render() {
    renderValidation();
    updateRows(el('selected-folders'), draft, 'draft-folder-row', setupRow, paintRow);
    el('create-folders-empty').hidden = draft.length > 0;
    setText(el('create-storage-problem'), translateError(preview?.problem));
    refreshPreview();
  }

  // Asks where the new folders will be. The last answer stays until the next one
  // arrives, so the page does not flicker while a name is typed.
  async function refreshPreview() {
    const request = [spaceField.value, nameField.value.trim(), plannedNames()];
    const key = JSON.stringify([request, spaceField.selectedOptions[0]?.text]);
    if (!spaceField.value || key === previewKey) return;
    previewKey = key;
    let result;
    try {
      result = await call('PreviewProjectFolders', ...request);
    } catch (error) {
      result = { problem: errorText(error) };
    }
    if (key !== previewKey) return;
    preview = result;
    render();
  }

  spaceField.addEventListener('change', render);
  nameField.addEventListener('input', render);
  form.addEventListener('submit', (event) => {
    event.preventDefault();
    attempted = true;
    render();
    const missing = form.querySelector('[aria-invalid="true"]');
    if (missing) {
      notice();
      missing.focus();
      return;
    }
    const open = openResult();
    const spaceID = spaceField.value;
    const submitted = draft;
    const name = nameField.value;
    const paths = draft.flatMap(({ path }) => path ?? []);
    perform(el('create-project'), async () => {
      const { Entry } = await call('CreateProjectWithFolders', spaceID, name.trim(), paths, plannedNames(), binary());
      // A slow start may finish after the person has begun a new draft.
      if (draft !== submitted || nameField.value !== name || spaceField.value !== spaceID) return;
      attempted = false;
      draft = [];
      form.reset();
      spaceField.value = spaceID;
      open(Entry.ID);
    });
  });

  return {
    render,
    directory: () => preview?.Directory ?? '',
    folderCount: () => draft.length,
    resetValidation() { attempted = false; },
    addNewFolder(name) {
      const id = 'new/' + name.toLocaleLowerCase();
      if (draft.some((folder) => folder.id === id)) throw new Error('프로젝트 저장 경로에 같은 이름의 폴더가 있습니다');
      draft = [...draft, { id, name }];
      render();
    },
    linkFolder(path) {
      const name = baseName(path);
      if (!draft.some((folder) => folder.id === path)) draft = [...draft, { id: path, name, path }];
      // Most projects are called what their folder is called already.
      if (!nameField.value.trim()) nameField.value = name.slice(0, nameField.maxLength);
      render();
    },
  };
}
