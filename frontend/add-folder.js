import { call } from './desktop.js';
import { locale } from './i18n.js';
import { el, setMessage } from './ui.js';

export function createAddFolderDialog({ perform, submitAction, notice, createForm, update }) {
  const dialog = el('add-folder-dialog');
  let projectID = '';

  function open(id = '') {
    projectID = id;
    el('add-folder-form').reset();
    const path = el(id ? 'settings-storage-path' : 'create-storage-path').textContent;
    setMessage('folder-storage-path', path);
    el('folder-storage-default').hidden = Boolean(path);
    notice();
    dialog.showModal();
  }

  el('cancel-add-folder').addEventListener('click', () => dialog.close());
  dialog.addEventListener('close', () => notice());
  submitAction('add-folder-form', async () => {
    const name = el('new-folder-name').value.trim();
    if (!name) throw new Error('폴더 이름을 1~100자로 입력하세요');
    if (projectID) {
      const result = await call('AddProjectFolder', projectID, name);
      setMessage('settings-storage-path', await call('ProjectStorage', projectID, '', ''));
      dialog.close();
      await update(result);
    } else {
      createForm.addNamedFolder(name);
      dialog.close();
    }
  });
  el('link-existing-folder').addEventListener('click', () => perform(async () => {
    const path = await call('ChooseProjectFolder', locale(), el('folder-storage-path').textContent);
    if (!path) return;
    if (projectID) {
      const result = await call('ChangeFolder', projectID, path, '');
      dialog.close();
      await update(result);
    } else {
      createForm.linkFolder(path);
      dialog.close();
    }
  }));

  return { open };
}
