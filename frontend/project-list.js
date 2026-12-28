import { t } from './i18n.js';
import { createSidebarOrder } from './sidebar-order.js';
import { el, setCurrent, setLabel, setState, setText, updateRows } from './ui.js';

// The projects by space in the order that the person gave them. Home keeps it too.
export function createProjectList({ openProject, editSpace }) {
  const root = el('projects');
  const order = createSidebarOrder(root);

  function setupSpace(group) {
    const { id } = group.item;
    const [title, list] = [group.querySelector('h3'), group.querySelector('ul')];
    title.id = 'space-' + id;
    list.id = 'space-projects-' + id;
    list.setAttribute('aria-labelledby', title.id);
    group.querySelector('button').addEventListener('click', () => editSpace(group.item));
  }

  function setupProject(row) {
    const { id } = row.item;
    const open = row.querySelector('button');
    open.id = 'sidebar-project-' + id;
    open.addEventListener('click', () => openProject(id));
  }

  function paintProject(row, item) {
    const open = row.querySelector('button');
    const waiting = item.needs ? t('needsCount', { count: item.needs }) : '';
    setLabel(open, [item.name, t('state-' + item.state), waiting].filter(Boolean).join(' · '));
    setCurrent(open, item.current);
    setState(open.querySelector('.state'), item.state);
    open.querySelector('.state').hidden = false;
    setText(open.querySelector('.project-tab-name'), item.name);
    setText(open.querySelector('.count'), item.needs ? String(item.needs) : '');
  }

  function group(spaces, items) {
    const bySpace = new Map();
    for (const item of items) {
      if (!bySpace.has(item.spaceID)) bySpace.set(item.spaceID, []);
      bySpace.get(item.spaceID).push(item);
    }
    const groups = spaces.map(({ ID: id, Name: name }) => {
      const members = bySpace.get(id) ?? [];
      return { id, name, items: order.sort('space-projects-' + id, members), removable: id !== 'default' && !members.length };
    });
    return order.sort(root.id, groups);
  }

  return {
    sort(spaces, items) {
      const sorted = group(spaces, items).flatMap((space) => space.items);
      const placed = new Set(sorted);
      return [...sorted, ...items.filter((item) => !placed.has(item))];
    },
    render(spaces, items, selected) {
      updateRows(root, group(spaces, items), 'sidebar-space', setupSpace, (row, space) => {
        setText(row.querySelector('h3 span'), space.name);
        row.querySelector('h3').title = space.name;
        setLabel(row.querySelector('button'), t('projectSpaceSettings'), space.name);
        const members = space.items.map((item) => ({ ...item, current: item.id === selected }));
        updateRows(row.querySelector('ul'), members, 'sidebar-project', setupProject, paintProject);
      });
    },
  };
}
