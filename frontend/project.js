export const maxProjectFolders = 12;

// The last part of a path on this PC. Only on Windows it has no leading slash.
export function baseName(path) {
  return path.split(path.startsWith('/') ? '/' : '\\').filter(Boolean).at(-1) ?? path;
}

export function projectName(entry) {
  return entry?.LocalName || entry?.Project?.DisplayName || entry?.Project?.Name || '';
}

// A PC that took over a project it had joined keeps its role.
export function canManage(entry) {
  return entry?.Role === 'host' || Boolean(entry?.Manages);
}

// Whether a device of the project was approved to sign in to this PC over SSH.
// A stopped project does not list its devices.
export function allowsSignIn({ SSHApproved, Sync }) {
  return Boolean(SSHApproved || Sync?.peers?.some((peer) => peer.sshApproved));
}

export function projectConflicts(catalog, id) {
  return catalog?.FileConflicts?.[id] || [];
}

// A project is up to date only once the connected devices have its changes too.
// This PC knows that of a device that has sent its file lists. The last count
// holds until there is another.
export function syncState(state, { unsent } = {}) {
  return state === 'current' && Object.values(unsent ?? {}).some(Boolean) ? 'syncing' : state;
}

// Whether somebody has to start sync first. A project that is starting needs no
// advice to do so.
export function isStopped({ State, Sync }) {
  return !Sync.running && State !== 'starting';
}

// How many changes a connected device still has to receive, as far as anybody
// knows. What was missing holds until the next count. That nothing was missing
// holds only while the files on this PC stay as they were.
export function missingAt(peer, { Sequence }, { unsent, unsentAt, unsentFailed }) {
  const count = peer.connected ? unsent?.[peer.id] : undefined;
  return count > 0 || (!unsentFailed && unsentAt === Sequence) ? count : undefined;
}

// What is known of the tasks and files of any other project is from before. One
// folder with a problem does not end the sync of the others.
export function isSyncing({ state, devices }) {
  return Boolean(devices) && state !== 'starting';
}

// Home and the sidebar show the same items: the registered projects and this
// PC's requests to join one. A PC that joins again has both. If the file of a
// project is damaged, its space is unknown and only Home can show it.
export function projectItems(catalog, joinName, unreadableName, nowOf = () => ({})) {
  const spaces = new Map(catalog.Spaces?.map((space) => [space.ID, space.Name]));
  const joins = new Map(catalog.Joins?.map((join) => [join.ID, join]));
  const requests = new Map();
  for (const { ProjectID } of catalog.Requests ?? []) requests.set(ProjectID, (requests.get(ProjectID) ?? 0) + 1);
  const items = (catalog.Projects ?? []).map((entry) => {
    joins.delete(entry.ID);
    return {
      id: entry.ID, spaceID: entry.SpaceID, name: projectName(entry), manages: canManage(entry),
      folders: entry.Project.Folders?.map((folder) => folder.Name) || [],
    };
  });
  for (const join of joins.values()) {
    items.push({ id: join.ID, spaceID: join.SpaceID, name: join.Name || joinName, folders: [], join: true, reason: join.Reason });
  }
  for (const { ID, File, Reason } of catalog.Unreadable ?? []) {
    items.push({ id: ID, name: unreadableName, folders: [], reason: Reason, file: File });
  }
  return items.map((item) => ({
    ...item,
    space: spaces.get(item.spaceID) || '',
    state: item.file ? 'error' : syncState(catalog.States?.[item.id] || 'stopped', nowOf(item.id)),
    reason: item.reason || catalog.Reasons?.[item.id] || '', // Of an error or, while the project syncs, of a delay.
    devices: catalog.Devices?.[item.id],
    requests: requests.get(item.id) ?? 0,
    conflicts: projectConflicts(catalog, item.id).length,
  }));
}

// What needs somebody at this PC, besides the requests of other people. One
// entry for each kind, so that many files or tasks do not hide a project.
export function projectNeeds(items, workOf) {
  const of = (kind, countOf) => items.map((item) => ({ id: `${kind}/${item.id}`, kind, item, count: countOf(item) })).filter(({ count }) => count);
  return [
    ...of('error', ({ state }) => Number(state === 'error')),
    ...of('invite', ({ state, manages, devices }) => Number(state !== 'error' && !manages && Boolean(devices?.NeedsInvite))),
    ...of('conflicts', ({ conflicts }) => conflicts),
    ...of('work', (item) => isSyncing(item) ? workOf(item.id) : 0),
  ];
}

// Names typed on another system can use other code points for the same letters.
export function searchText(text, language) {
  return text.normalize('NFKC').toLocaleLowerCase(language);
}

export function searchTerms(query, language) {
  return searchText(query, language).split(/\s+/).filter(Boolean);
}

export function filterProjects(items, query, language) {
  const terms = searchTerms(query, language);
  if (!terms.length) return items;
  return items.filter((item) => {
    const text = searchText([item.space, item.name, ...item.folders].join(' '), language);
    return terms.every((term) => text.includes(term));
  });
}
