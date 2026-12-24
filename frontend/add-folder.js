import { call } from './desktop.js';
import { closeAfter, el, openDialog, setPath } from './ui.js';

// Adds a folder to a project or, without one, to the form for a new project.
export function createAddFolderDialog({ attempt, perform, createForm }) {
  const dialog = el('add-folder-dialog');
  const form = el('add-folder-form');
  const link = el('link-existing-folder');
  const create = form.querySelector('[type="submit"]');
  let project = '';
  let directory = '';

  function setDirectory(path) {
    directory = path;
    setPath(el('folder-storage-path'), path);
    el('new-folder-location').hidden = !path;
  }

  form.addEventListener('submit', (event) => {
    event.preventDefault();
    const name = el('new-folder-name').value.trim();
    perform(create, async () => {
      const close = closeAfter(dialog);
      if (project) await call('AddProjectFolder', project, name);
      else createForm.addNewFolder(name);
      close();
    });
  });
  link.addEventListener('click', () => perform(link, async () => {
    const target = project;
    const close = closeAfter(dialog);
    const path = await call('ChooseFolder', directory);
    if (!path) return;
    if (target) await call('ChangeFolder', target, path, '');
    else createForm.linkFolder(path);
    close();
  }));

  return {
    open({ projectID = '', directory: known = '', stopped = false }) {
      project = projectID;
      create.dataset.changes = link.dataset.changes = projectID ? 'project' : 'create';
      form.reset();
      setDirectory(known);
      el('add-folder-hint').hidden = !stopped;
      openDialog(dialog);
      if (projectID) attempt(async () => {
        const path = await call('ProjectStorage', projectID, '', '');
        if (project === projectID) setDirectory(path);
      });
    },
  };
}
