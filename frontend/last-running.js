const key = 'running-projects';

// Sync does not start by itself after the app has ended. Remembering which
// projects ran lets Home offer to start them again, so that nobody works on a
// copy that they believe to be in sync.
export function createLastRunning() {
  let ready = false;
  let waiting = null;
  let recorded = '';

  function read() {
    try {
      const stored = localStorage.getItem(key);
      if (stored === null) return null; // Upgrading from a version without a record.
      const ids = JSON.parse(stored);
      return Array.isArray(ids) ? ids : [];
    } catch { return []; }
  }

  function record(ids) {
    const next = JSON.stringify(ids);
    if (next === recorded) return;
    recorded = next;
    try { localStorage.setItem(key, next); } catch { /* The next start offers all that is stopped. */ }
  }

  return {
    // Nothing is offered while the app starts projects by itself, such as after
    // an update.
    begin() { ready = true; },
    dismiss() { waiting = []; },
    // Returns the projects that ran before and are stopped since. One that
    // somebody stops in this window is not among them.
    update(items) {
      const projects = items.filter(({ join, file }) => !join && !file);
      const stopped = projects.filter(({ state }) => state === 'stopped');
      // Versions up to 1.0.13 kept no record, so after an update any project may have run.
      const known = waiting ?? read() ?? projects.map(({ id }) => id);
      const left = stopped.filter(({ id }) => known.includes(id));
      waiting = left.map(({ id }) => id);
      record([...projects.filter(({ state }) => state !== 'stopped').map(({ id }) => id), ...waiting]);
      return ready ? left : [];
    },
  };
}
