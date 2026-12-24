import { call } from './desktop.js';
import { t } from './i18n.js';
import { projectName } from './project.js';
import { closeAfter, el, fill, openDialog, setText } from './ui.js';

// The new name reaches every device, so it is shown beside the old one before
// it applies.
export function createRenameDialog({ perform }) {
  const dialog = el('rename-dialog');
  const field = el('rename-name');
  const submit = el('rename-submit');
  const back = el('back-rename');
  let entry;
  let reviewing;

  const name = () => field.value.trim();

  function render() {
    setText(el('rename-title'), t(reviewing ? 'reviewProjectRename' : 'renameProject'));
    setText(el('rename-before'), projectName(entry));
    setText(el('rename-after'), name());
    el('rename-preview').hidden = back.hidden = !reviewing;
    el('rename-edit').hidden = field.disabled = reviewing;
    setText(submit, t(reviewing ? 'changeName' : 'reviewRename'));
    submit.disabled = !name() || name() === projectName(entry);
  }

  field.addEventListener('input', render);
  submit.addEventListener('click', (event) => {
    // A double-click on Review must not also confirm the change.
    if (reviewing && event.detail > 1) event.preventDefault();
  });
  back.addEventListener('click', () => {
    reviewing = false;
    render();
    field.focus();
  });
  el('rename-form').addEventListener('submit', (event) => {
    event.preventDefault();
    if (!reviewing) {
      reviewing = true;
      render();
      back.focus();
      return;
    }
    perform(submit, async () => {
      const close = closeAfter(dialog);
      await call('RenameProject', entry.ID, name());
      close();
    });
  });

  return {
    open(project) {
      entry = project;
      reviewing = false;
      fill(field, projectName(entry));
      render();
      openDialog(dialog);
      field.select();
    },
  };
}
