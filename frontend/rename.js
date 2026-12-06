import { t } from './i18n.js';
import { el } from './ui.js';

export function createRenameDialog({ perform, clearNotice, refresh }) {
  const dialog = el('rename-dialog');
  const input = el('rename-name');
  const submit = el('rename-submit');
  let target;
  let reviewing = false;
  let saving = false;

  function updateControls(busy) {
    submit.disabled = busy || !target || !input.value.trim() || input.value.trim() === target.name;
  }

  function render() {
    if (!target) return;
    const project = target.kind === 'project';
    el('rename-title').textContent = reviewing
      ? t(project ? 'reviewProjectRename' : 'reviewSpaceRename')
      : t(project ? 'renameProject' : 'renameProjectSpace');
    el('rename-impact').textContent = t(project ? 'projectRenameImpact' : 'spaceRenameImpact');
    el('rename-before').textContent = target.name;
    el('rename-after').textContent = input.value.trim();
    el('rename-preview').hidden = !reviewing;
    el('rename-edit').hidden = reviewing;
    input.disabled = reviewing;
    el('back-rename').hidden = !reviewing;
    submit.textContent = t(reviewing ? 'changeName' : 'reviewRename');
    updateControls(saving);
  }

  function open(kind, name, apply) {
    target = { kind, name, apply };
    reviewing = false;
    input.value = name;
    input.setCustomValidity('');
    clearNotice();
    render();
    dialog.showModal();
    input.focus();
    input.setSelectionRange(name.length, name.length);
  }

  input.addEventListener('input', () => updateControls(saving));
  submit.addEventListener('click', (event) => {
    // A double-click on Review must not also confirm the change.
    if (reviewing && event.detail > 1) event.preventDefault();
  });
  el('back-rename').addEventListener('click', () => {
    reviewing = false;
    clearNotice();
    render();
    input.focus();
  });
  el('cancel-rename').addEventListener('click', () => dialog.close());
  dialog.addEventListener('cancel', (event) => {
    if (saving) event.preventDefault();
  });
  dialog.addEventListener('close', () => {
    target = null;
    clearNotice();
  });
  el('rename-form').addEventListener('submit', (event) => {
    event.preventDefault();
    if (!target || submit.disabled) return;
    if (!reviewing) {
      reviewing = true;
      render();
      el('back-rename').focus();
      return;
    }
    perform(async () => {
      saving = true;
      try {
        await target.apply(input.value.trim());
        dialog.close();
        await refresh();
      } finally {
        saving = false;
      }
    });
  });
  return { open, render, updateControls };
}
