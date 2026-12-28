import { Window } from '/wails/runtime.js';

// The window has none of the keys with which a browser enlarges a page.
const sizes = [1, 1.1, 1.25, 1.5, 1.75, 2];
const steps = { '+': 1, '=': 1, '-': -1, 0: -sizes.length };

export function createZoom({ report }) {
  let size = 0;

  function set(next) {
    size = Math.min(Math.max(next, 0), sizes.length - 1);
    Window.SetZoom(sizes[size]).catch(report);
    try { localStorage.setItem('zoom', size); } catch { /* Keep it for this session. */ }
  }

  try { size = Number(localStorage.getItem('zoom')) || 0; } catch { /* Start at the normal size. */ }
  if (!Number.isInteger(size)) size = 0;
  if (size) set(size);

  document.addEventListener('keydown', (event) => {
    const step = steps[event.key];
    if (!step || !(event.ctrlKey || event.metaKey) || event.altKey) return;
    event.preventDefault();
    set(size + step);
  });
}
