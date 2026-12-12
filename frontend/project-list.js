import { t } from './i18n.js';
import { createSidebarOrder } from './sidebar-order.js';
import { button, el } from './ui.js';

let pendingRender;
const sidebarOrder = createSidebarOrder(el('projects'), () => {
  pendingRender?.();
  pendingRender = null;
});

export function renderProjectList(result, items, selected, actions) {
  if (!result) return;
  // Keep the native drag source in the DOM while project status updates arrive.
  if (sidebarOrder.dragging) {
    pendingRender = () => renderProjectList(result, items, selected, actions);
    return;
  }
  const spaces = result.Spaces || [];
  el('empty-projects').hidden = items.length > 0;
  const focused = document.activeElement;
  const restoreFocus = el('projects').contains(focused);
  const groups = spaces.map((space) => {
    const group = el('sidebar-space').content.firstElementChild.cloneNode(true);
    group.dataset.orderId = space.ID;
    const title = group.querySelector('h3');
    title.id = 'space-' + space.ID;
    title.querySelector('span').textContent = space.Name;
    title.title = space.Name;
    const edit = group.querySelector('button');
    edit.id = 'sidebar-rename-' + space.ID;
    edit.title = t('renameProjectSpace');
    edit.setAttribute('aria-label', t('renameProjectSpace') + ' · ' + space.Name);
    edit.addEventListener('click', () => actions.editSpace(space));
    const list = group.querySelector('ul');
    list.id = 'space-projects-' + space.ID;
    list.setAttribute('aria-labelledby', title.id);
    const rows = items.filter((item) => item.spaceID === space.ID)
      .map((item) => projectTab(item, selected, actions));
    sidebarOrder.replaceRows(list, rows);
    return group;
  });
  sidebarOrder.replaceRows(el('projects'), groups);
  for (const id of ['create-space', 'join-space', 'project-settings-space']) {
    const select = el(id);
    const previous = select.value;
    select.replaceChildren(...spaces.map((space) => new Option(space.Name, space.ID)));
    if (spaces.some((space) => space.ID === previous)) select.value = previous;
  }
  actions.refreshControls();
  if (restoreFocus) {
    const replacement = el(focused.id);
    if (replacement) replacement.focus({ preventScroll: true });
    else if (focused.dataset.conflictId) focusProjectButton(focused.dataset.conflictId);
  }
}

function projectTab(item, selected, actions) {
  const conflictCount = item.conflicts;
  const line = document.createElement('li');
  line.className = 'project-row sidebar-row';
  line.dataset.orderId = item.id;
  const control = button('', () => actions.openProject(item.id));
  const name = document.createElement('span');
  name.textContent = item.name;
  control.className = 'project-tab';
  control.id = 'sidebar-project-' + item.id;
  control.draggable = true;
  control.setAttribute('aria-keyshortcuts', 'Alt+ArrowUp Alt+ArrowDown');
  control.dataset.id = item.id;
  control.dataset.status = item.status;
  control.toggleAttribute('data-attention', item.issue || item.approval);
  control.title = [item.name, t(item.status), item.issue && t('syncIssue'), item.approval && t('reviewJoin')].filter(Boolean).join(' · ');
  control.setAttribute('aria-label', control.title);
  if (selected === item.id) control.setAttribute('aria-current', 'page');
  control.append(name);
  line.append(control);
  if (conflictCount) {
    const badge = button(t('conflictCount', { count: conflictCount }), () => actions.openConflicts(item.id));
    badge.classList.add('conflict-badge');
    badge.id = 'sidebar-conflicts-' + item.id;
    badge.dataset.conflictId = item.id;
    badge.setAttribute('aria-label', item.name + ' · ' + t('fileConflictCount', { count: conflictCount }));
    badge.setAttribute('aria-haspopup', 'dialog');
    line.append(badge);
  }
  if (item.status !== 'waitingApproval') {
    const settings = button('⋯', () => actions.editProject(item.id));
    settings.id = 'sidebar-settings-' + item.id;
    settings.className = 'sidebar-action';
    settings.title = t('projectSettings');
    settings.setAttribute('aria-label', settings.title + ' · ' + item.name);
    settings.setAttribute('aria-haspopup', 'dialog');
    settings.setAttribute('aria-controls', 'project-settings-dialog');
    line.append(settings);
  }
  return line;
}

export function focusProjectButton(id, preferBadge) {
  const badge = preferBadge && el('sidebar-conflicts-' + id);
  (badge || el('sidebar-project-' + id))?.focus();
}
