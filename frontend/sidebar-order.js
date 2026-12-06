// Sidebar order is a local preference. Each list stores its own sequence of stable IDs.
export function createSidebarOrder(root, onDragEnd) {
  const orders = new Map();
  let dragged = null;
  let marked = null;

  function replaceRows(list, rows) {
    const key = 'sidebar-order:' + list.id;
    if (!orders.has(key)) {
      let ids;
      try { ids = JSON.parse(localStorage.getItem(key)); } catch { /* Use catalog order. */ }
      orders.set(key, Array.isArray(ids) ? ids : []);
    }
    const ids = orders.get(key);
    const rank = new Map(ids.map((id, index) => [id, index]));
    const position = (row) => rank.get(row.dataset.orderId) ?? ids.length;
    list.replaceChildren(...rows.sort((a, b) => position(a) - position(b)));
  }

  function move(row, before) {
    if (before === row || before === row.nextElementSibling) return;
    const list = row.parentElement;
    const focused = row.contains(document.activeElement) ? document.activeElement : null;
    list.insertBefore(row, before);
    focused?.focus({ preventScroll: true });
    const key = 'sidebar-order:' + list.id;
    const ids = Array.from(list.children, (item) => item.dataset.orderId);
    orders.set(key, ids);
    try { localStorage.setItem(key, JSON.stringify(ids)); } catch { /* Keep the order for this session. */ }
  }

  // Space headings define the boundaries between whole groups, including their projects.
  function insertionPoint(list, y) {
    for (const row of list.children) {
      const bounds = row.firstElementChild.getBoundingClientRect();
      if (y < bounds.top + bounds.height / 2) return row;
    }
    return null;
  }

  function clearMark() {
    if (marked) delete marked.dataset.dropEdge;
    marked = null;
  }

  function endDrag() {
    if (!dragged) return;
    clearMark();
    dragged.classList.remove('sidebar-dragging');
    dragged = null;
    onDragEnd();
  }

  root.addEventListener('dragstart', (event) => {
    const handle = event.target.closest('[draggable="true"]');
    if (!handle) return;
    const row = handle.closest('li');
    if (row.parentElement.childElementCount < 2 || handle.matches(':disabled')) {
      event.preventDefault();
      return;
    }
    dragged = row;
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('application/x-syncworking-sidebar', row.dataset.orderId);
    row.classList.add('sidebar-dragging');
  });

  root.addEventListener('dragover', (event) => {
    const list = dragged?.parentElement;
    if (!list?.contains(event.target)) {
      clearMark();
      return;
    }
    event.preventDefault();
    event.dataTransfer.dropEffect = 'move';
    const before = insertionPoint(list, event.clientY);
    const target = before || list.lastElementChild;
    if (marked !== target) clearMark();
    marked = target;
    marked.dataset.dropEdge = before ? 'before' : 'after';
  });

  root.addEventListener('dragleave', (event) => {
    if (!dragged?.parentElement.contains(event.relatedTarget)) clearMark();
  });
  root.addEventListener('dragend', endDrag);
  root.addEventListener('drop', (event) => {
    const list = dragged?.parentElement;
    if (list?.contains(event.target)) {
      event.preventDefault();
      move(dragged, insertionPoint(list, event.clientY));
    }
    endDrag();
  });

  root.addEventListener('keydown', (event) => {
    if (!event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
    const row = event.target.closest('li[data-order-id]');
    if (!row) return;
    event.preventDefault();
    const up = event.key === 'ArrowUp';
    const neighbor = up ? row.previousElementSibling : row.nextElementSibling;
    if (neighbor) {
      move(row, up ? neighbor : neighbor.nextElementSibling);
      event.target.scrollIntoView({ block: 'nearest' });
    }
  });

  return { replaceRows, get dragging() { return Boolean(dragged); } };
}
