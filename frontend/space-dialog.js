import { call } from './desktop.js';
import { t } from './i18n.js';
import { closeAfter, el, fill, openDialog, setText } from './ui.js';

// Creates a project space, or renames and removes one. A space groups projects
// on this PC only.
export function createSpaceDialog({ perform, onCreated }) {
  const dialog = el('space-dialog');
  const field = el('space-name');
  const remove = el('remove-space');
  let space = null;

  el('space-form').addEventListener('submit', (event) => {
    event.preventDefault();
    const known = space?.id ?? '';
    perform(event.submitter, async () => {
      const close = closeAfter(dialog);
      const saved = await call('SaveProjectSpace', known, field.value.trim());
      if (!known) await onCreated(saved.ID);
      close();
    });
  });
  remove.addEventListener('click', () => perform(remove, async () => {
    const close = closeAfter(dialog);
    await call('RemoveProjectSpace', space.id);
    close();
  }));

  return {
    open(existing = null) {
      space = existing;
      setText(el('space-dialog-title'), t(space ? 'projectSpaceSettings' : 'newProjectSpace'));
      setText(el('space-hint'), t(space ? 'spaceRenameImpact' : 'spaceHint'));
      fill(field, space?.name ?? '');
      remove.hidden = !space?.removable;
      openDialog(dialog);
      field.select();
    },
  };
}
