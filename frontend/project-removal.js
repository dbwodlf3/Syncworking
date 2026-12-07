import { call } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { projectName } from './project.js';
import { el } from './ui.js';

export function createProjectRemoval({ perform, notice, disconnected }) {
  const dialog = el('remove-project-dialog');
  const option = el('recycle-after-disconnect');
  const confirm = el('confirm-project-removal');
  let project, copy, blocked, moved, working, didDisconnect;

  function shouldRecycleCopy() {
    return Boolean(copy?.Path && (!project || option.checked));
  }

  function render() {
    if (!dialog.open) return;
    const trash = shouldRecycleCopy();
    el('remove-project-title').textContent = t(project ? 'removeProject' : 'cleanLocalCopy');
    const description = el('remove-project-description');
    description.hidden = !project;
    description.textContent = project ? t('confirmRemove', { name: projectName(project) }) : '';
    el('remove-project-effect').hidden = !project && !didDisconnect;
    el('remove-project-effect').textContent = t(didDisconnect ? 'removed' : 'removalEffect');
    el('recycle-choice').hidden = !project || !copy?.Path;
    option.disabled = working;
    el('recycle-project-path').hidden = !trash;
    el('recycle-project-path').textContent = copy?.Path || '';
    el('recycle-project-scope').hidden = !trash;
    const result = el('recycle-project-result');
    result.hidden = !blocked;
    if (blocked) {
      const guidance = blocked.Apps?.length
        ? t('recycleApps', { apps: blocked.Apps.join(', ') }) : translateError(blocked.Detail);
      result.textContent = [t('recyclePartial', { count: moved, path: blocked.BlockedPath }), guidance].join('\n');
    }
    const action = project ? (trash ? 'disconnectRecycle' : 'disconnect') : (blocked ? 'recycleRetry' : 'recycleCopy');
    confirm.textContent = t(working ? 'recycleProgress' : action);
    confirm.classList.toggle('danger', trash);
    el('cancel-remove-project').textContent = t(didDisconnect || blocked ? 'close' : 'cancel');
  }

  function open(entry, target) {
    project = entry;
    copy = target;
    blocked = null;
    moved = 0;
    working = false;
    didDisconnect = false;
    option.checked = false;
    notice();
    dialog.showModal();
    render();
  }

  el('clean-local-copy').addEventListener('click', () => perform(async () => {
    const target = await call('ChooseLocalCopy', locale());
    if (target?.Path) open(null, target);
  }));
  option.addEventListener('change', render);
  el('cancel-remove-project').addEventListener('click', () => { if (!working) dialog.close(); });
  dialog.addEventListener('cancel', event => { if (working) event.preventDefault(); });
  el('remove-project-form').addEventListener('submit', event => {
    event.preventDefault();
    perform(async () => {
      const trash = shouldRecycleCopy();
      working = true;
      render();
      try {
        if (project) {
          const id = project.ID;
          await call('RemoveProject', id);
          project = null;
          didDisconnect = true;
          disconnected(id);
          if (!trash) {
            dialog.close();
            notice('removed');
            return;
          }
        }
        const result = await call('RecycleLocalCopy', copy);
        moved += result.Moved;
        if (result.BlockedPath) {
          blocked = result;
          return;
        }
        dialog.close();
        notice('recycleDone', { values: { count: moved } });
      } finally {
        working = false;
        render();
      }
    });
  });
  return {
    async openProject(entry) {
      const target = await call('ProjectLocalCopy', entry.ID);
      el('project-settings-dialog').close();
      open(entry, target);
    },
    render,
  };
}
