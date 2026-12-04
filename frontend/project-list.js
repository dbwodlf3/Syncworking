import { t } from './i18n.js';
import { button, el } from './ui.js';

export const projectName = (entry) => entry?.LocalName || entry?.Project?.DisplayName || entry?.Project?.Name || '';

export function renderProjectList(result, selected, actions) {
  if (!result) return;
  const open = new Set(result.Open || []);
  const spaces = result.Spaces || [];
  const items = (result.Projects || []).map((entry) => ({
    id: entry.ID, spaceID: entry.SpaceID, name: projectName(entry),
    status: open.has(entry.ID) ? 'running' : 'stopped',
  }));
  for (const id of result.Waiting || []) {
    if (!items.some((item) => item.id === id)) {
      items.push({ id, spaceID: result.WaitingSpaces?.[id], name: t('requestToJoin'), status: 'waitingApproval' });
    }
  }
  el('empty-projects').hidden = items.length > 0;
  const focused = document.activeElement;
  const restoreFocus = el('projects').contains(focused);
  el('projects').replaceChildren(...spaces.map((space) => {
    const group = document.createElement('li');
    const heading = document.createElement('div');
    heading.className = 'space-heading';
    const title = document.createElement('h3');
    title.id = 'space-' + space.ID;
    title.textContent = space.Name;
    title.title = space.Name;
    const edit = button('✎', () => actions.editSpace(space));
    edit.classList.add('space-action');
    edit.dataset.spaceId = space.ID;
    edit.title = t('renameProjectSpace');
    edit.setAttribute('aria-label', t('renameProjectSpace') + ' · ' + space.Name);
    edit.setAttribute('aria-haspopup', 'dialog');
    heading.append(title, edit);
    const list = document.createElement('ul');
    list.setAttribute('aria-labelledby', title.id);
    for (const item of items.filter((item) => item.spaceID === space.ID)) {
      const count = projectConflicts(result, item.id).length;
      list.append(projectTab(item, selected, count, actions));
    }
    group.append(heading, list);
    return group;
  }));
  for (const id of ['create-space', 'join-space', 'project-settings-space']) {
    const select = el(id);
    const previous = select.value;
    select.replaceChildren(...spaces.map((space) => new Option(space.Name, space.ID)));
    if (spaces.some((space) => space.ID === previous)) select.value = previous;
  }
  actions.refreshControls();
  if (restoreFocus && focused.dataset.spaceId) {
    el('projects').querySelector(`[data-space-id="${CSS.escape(focused.dataset.spaceId)}"]`)?.focus();
  } else if (restoreFocus) {
    focusProjectButton(focused.dataset.conflictId || focused.dataset.id, Boolean(focused.dataset.conflictId));
  }
}

function projectTab(item, selected, conflictCount, actions) {
  const line = document.createElement('li');
  const control = button('', () => actions.openProject(item.id));
  const name = document.createElement('span');
  name.textContent = item.name;
  control.className = 'project-tab';
  control.dataset.id = item.id;
  control.dataset.status = item.status;
  control.title = item.name + ' · ' + t(item.status);
  control.setAttribute('aria-label', control.title);
  if (selected === item.id) control.setAttribute('aria-current', 'page');
  control.append(name);
  line.append(control);
  if (conflictCount) {
    const badge = button(t('conflictCount', { count: conflictCount }), () => actions.openConflicts(item.id));
    badge.classList.add('conflict-badge');
    badge.dataset.conflictId = item.id;
    badge.setAttribute('aria-label', item.name + ' · ' + t('fileConflictCount', { count: conflictCount }));
    badge.setAttribute('aria-haspopup', 'dialog');
    line.append(badge);
  }
  return line;
}

export function focusProjectButton(id, preferBadge) {
  const buttons = [...el('projects').querySelectorAll('button')];
  const badge = preferBadge && buttons.find((control) => control.dataset.conflictId === id);
  (badge || buttons.find((control) => control.dataset.id === id))?.focus();
}

export function projectConflicts(projects, id) {
  return projects?.FileConflicts?.[id] || [];
}
