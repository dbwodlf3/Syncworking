import { call, errorText } from './desktop.js';

// What happens in the projects now: the work of their agents, the files that
// changed last and what the connected devices still have to receive. The open
// project is read often. The other running ones follow in turn, so that Home
// and the sidebar can tell where somebody is needed. All that is left to show of
// a hidden window is their number in the tray, so a look now and then will do.
const hiddenPause = 30 * 1000;
export const recentLimit = 6;

export function createProjectNow({ getProject, getRunning, onChange }) {
  const projects = new Map();
  const reading = new Map();
  const scheduled = new Set();
  const due = new Map(); // When it is worth asking again.
  let visit = 0;

  // Only the open project says whether its files have changed since.
  function sequenceOf(id) {
    const { id: open, state } = getProject();
    return id === open && state ? state.Sequence : null;
  }

  async function read(id, name, ask, rest = () => 0) {
    const key = `${id}/${name}`;
    const started = performance.now();
    const asked = visit;
    const at = sequenceOf(id);
    // Home does not know which state of the files its answer is about. The page of
    // the project needs one that says so, and does not wait for it.
    const wanted = at !== null && projects.get(id)?.[name + 'At'] === null;
    if (reading.has(key) || (!wanted && started < (due.get(key) ?? 0))) return;
    const answer = { [name + 'Failed']: '', [name + 'At']: at };
    reading.set(key, answer);
    try {
      answer[name] = await ask(projects.get(id)?.[name]);
    } catch (error) {
      answer[name + 'Failed'] = errorText(error); // The last answer stays on the page.
    }
    if (asked !== visit || reading.get(key) !== answer) return;
    const ended = performance.now();
    due.set(key, ended + rest(ended - started, answer[name]));
    reading.delete(key);
    projects.set(id, { ...projects.get(id), ...answer });
    onChange();
  }

  const readWork = (id) => read(id, 'work', () => call('ProjectWork', id, 30));

  // The engine looks through its file lists for these counts. The longer that
  // takes, the longer it is left alone, so it spends only a small part of its
  // time on them. After two minutes the last count is worth little.
  const readUnsent = (id) => read(id, 'unsent', () => call('UnreceivedChanges', id), (duration) => Math.min(20 * duration, 120000));

  // Each request takes in a further part of a long history. Changes are missing
  // until the end of it was reached once. Later passes only add what is new.
  const readChanges = (id) => read(id, 'changes', async (last) => {
    const { Changes, Indexing } = await call('RecentChanges', id, recentLimit);
    return {
      Changes: Indexing && !Changes.length ? last?.Changes ?? [] : Changes,
      Indexing: Boolean(Indexing) && (last?.Indexing ?? true),
      more: Indexing,
    };
  }, (_, changes) => changes?.more ? 1000 : 10000);

  function ofOpen(...readers) {
    return async () => {
      const { id, state } = getProject();
      if (state?.Entry && !document.hidden) await Promise.all(readers.map((reader) => reader(id)));
    };
  }

  // Opening the tray can otherwise start a directory read for every project
  // at once. Give the selected project its own immediate read via ofOpen.
  async function loadWorkFor(ids) {
    const asked = visit;
    const waiting = ids.filter((id) => !scheduled.has(id));
    for (const id of waiting) scheduled.add(id);
    const next = waiting.values();
    async function load() {
      for (const id of next) {
        if (asked !== visit) return;
        if (!scheduled.has(id)) continue;
        try { await readWork(id); } finally {
          if (asked === visit) scheduled.delete(id);
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(3, waiting.length) }, load));
  }
  const loadAllWork = () => loadWorkFor(getRunning());

  // A project that has just started does not have to wait for its turn.
  const loadNewWork = () => loadWorkFor(getRunning().filter((id) => !projects.has(id)));

  async function loadAll(work = loadAllWork()) {
    const asked = visit;
    await work;
    for (const id of getRunning()) {
      if (document.hidden || asked !== visit) return;
      await Promise.all([readChanges(id), readUnsent(id)]);
    }
  }

  let turn = 0;
  let looked = 0;
  let counting = false;
  async function loadNext() {
    if (document.hidden) {
      if (Date.now() - looked < hiddenPause) return;
      looked = Date.now();
      await loadAllWork();
      return;
    }
    const next = getRunning().filter((id) => id !== getProject().id);
    if (!next.length) return;
    const id = next[turn++ % next.length];
    if (!counting) {
      // A long count delays only the next count, and not the work of other projects.
      counting = true;
      readUnsent(id).finally(() => { counting = false; });
    }
    await Promise.all([!scheduled.has(id) && readWork(id), readChanges(id)]);
  }

  return {
    load: ofOpen(readWork, readChanges, readUnsent),
    loadWork: ofOpen(readWork),
    loadChanges: ofOpen(readChanges),
    loadUnsent: ofOpen(readUnsent),
    loadNext, loadAll, loadAllWork, loadNewWork,
    // An outstanding reply from a disconnected project must not repopulate
    // the cache, even if the same project is registered again later.
    retain(ids) {
      const keep = new Set(ids);
      for (const map of [projects, scheduled]) {
        for (const id of map.keys()) if (!keep.has(id)) map.delete(id);
      }
      for (const map of [reading, due]) {
        for (const key of map.keys()) if (!keep.has(key.slice(0, key.indexOf('/')))) map.delete(key);
      }
    },
    // Nothing is read for a hidden window, so nothing may claim later that all
    // is exchanged before it was counted again. That something was missing holds
    // until then.
    forget() {
      visit++;
      reading.clear();
      scheduled.clear();
      due.clear();
      for (const answers of projects.values()) {
        if (!Object.values(answers.unsent ?? {}).some(Boolean)) delete answers.unsent;
      }
    },
    get: (id) => projects.get(id) ?? {},
  };
}
