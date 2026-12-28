import { recoverFocus, setBlocked } from './ui.js';

// Every change has a target: a project, the commands of a device in it, or the
// form or dialog it is made in. While one runs, the controls for the same target
// wait. The rest of the window stays usable, since starting a project or a
// transfer can take a while.
export function createOperations({ selected, clearNotice, refresh, report }) {
  const running = new Map();
  const targetOf = ({ dataset }) => dataset.changes === 'project' ? selected() : dataset.changes;

  function paint() {
    for (const control of document.querySelectorAll('[data-changes]')) {
      const target = targetOf(control);
      setBlocked(control, running.has(target));
      if (running.get(target) === control) control.setAttribute('aria-busy', 'true');
      else control.removeAttribute('aria-busy');
    }
  }

  // Runs the change behind a control, then shows what has become of it.
  async function perform(control, action) {
    const target = targetOf(control);
    if (running.has(target)) return;
    const section = control.closest('section, dialog');
    running.set(target, control);
    clearNotice();
    paint();
    try {
      await action();
    } catch (error) {
      report(error, target);
    }
    try {
      await refresh(target);
    } catch (error) {
      report(error, target);
    } finally {
      running.delete(target);
      paint();
      recoverFocus(section);
    }
  }

  return { perform, paint, isRunning: (target) => running.has(target) };
}
