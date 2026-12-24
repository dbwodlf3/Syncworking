import { call } from './desktop.js';
import { lendsCommands } from './peer-commands.js';
import { projectName } from './project.js';
import { createRenameDialog } from './rename.js';
import { closeAfter, el, openDialog, setText } from './ui.js';

export function createProjectSettings({ attempt, perform, notice, report, removal }) {
  const dialog = el('project-settings-dialog');
  const space = el('project-settings-space');
  const rename = createRenameDialog({ perform });
  let page = ''; // The project whose page it was opened on.
  let entry = null;
  let state = null;
  let now = {};
  let catalog = null;
  let storageKey = '';

  // The location of new folders follows the name and the space of a project.
  async function refreshStorage() {
    const key = JSON.stringify([entry.ID, entry.SpaceID, projectName(entry)]);
    if (key === storageKey) return;
    storageKey = key;
    try {
      const path = await call('ProjectStorage', entry.ID, '', '');
      if (key === storageKey) setText(el('settings-storage-path'), path);
    } catch (error) {
      report(error);
    }
  }

  function render(project) {
    if (!dialog.open) return;
    // The page behind it goes when the project is disconnected.
    if (project.id !== page) {
      dialog.close();
      return;
    }
    if (project.state?.Entry) ({ state, now, catalog } = project);
    entry = state.Entry;
    setText(el('settings-project-name'), projectName(entry));
    // While the project moves, its new space is on show.
    if (!space.ariaBusy) space.value = entry.SpaceID;
    refreshStorage();
  }

  space.addEventListener('change', () => {
    const target = space.selectedOptions[0].text;
    perform(space, async () => {
      await call('MoveProjectToSpace', entry.ID, space.value);
      notice('projectMoved', { values: { space: target } });
    });
  });
  el('edit-project-name').addEventListener('click', () => rename.open(entry));
  el('open-storage').addEventListener('click', () => attempt(async () => {
    const path = el('settings-storage-path').textContent;
    const opened = await call('OpenFolder', path, true);
    if (opened !== path) notice('openedParentFolder', { values: { path: opened } });
  }));
  el('remove-project').addEventListener('click', () => attempt(async () => {
    const close = closeAfter(dialog);
    const copy = await call('ProjectLocalCopy', entry.ID);
    if (close()) removal.open(copy, state, now, lendsCommands(catalog, entry.ID));
  }));

  return {
    render,
    open(project) {
      page = project.id;
      storageKey = '';
      setText(el('settings-storage-path'), '');
      openDialog(dialog);
      render(project);
    },
  };
}
