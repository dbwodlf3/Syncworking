export const maxProjectFolders = 12;

export function projectName(entry) {
  return entry?.LocalName || entry?.Project?.DisplayName || entry?.Project?.Name || '';
}

export function projectConflicts(catalog, id) {
  return catalog?.FileConflicts?.[id] || [];
}

// Both navigation surfaces use the same snapshot. A rejoining PC can have
// a saved entry and an admission in flight for the same ID.
export function projectItems(catalog, pendingName) {
  const open = new Set(catalog.Open);
  const waiting = new Set(catalog.Waiting);
  const issues = new Set(catalog.Issues);
  const approvals = new Set(catalog.Approvals);
  const spaces = new Map(catalog.Spaces?.map(space => [space.ID, space.Name]));
  const entries = new Map(catalog.Projects?.map(entry => [entry.ID, entry]));
  for (const id of waiting) {
    if (!entries.has(id)) entries.set(id, null);
  }
  return Array.from(entries, ([id, entry]) => {
    const spaceID = entry?.SpaceID || catalog.WaitingSpaces?.[id];
    const conflicts = projectConflicts(catalog, id).length;
    const issue = issues.has(id);
    const approval = approvals.has(id);
    return {
      id, spaceID, space: spaces.get(spaceID) || '',
      name: entry ? projectName(entry) : pendingName,
      folders: entry?.Project.Folders?.map(folder => folder.Name) || [],
      status: waiting.has(id) ? 'waitingApproval' : open.has(id) ? 'running' : 'stopped',
      conflicts, issue, approval, needsAttention: issue || approval || conflicts > 0,
    };
  });
}

export function filterProjects(items, query, attentionOnly, language) {
  if (!query.trim()) return attentionOnly ? items.filter(item => item.needsAttention) : items;
  const normalize = value => value.normalize('NFKC').toLocaleLowerCase(language);
  const terms = normalize(query).trim().split(/\s+/);
  return items.filter(item => {
    if (attentionOnly && !item.needsAttention) return false;
    const text = normalize([item.space, item.name, ...item.folders].join(' '));
    return terms.every(term => text.includes(term));
  });
}

export function syncSummary(sync) {
  if (!sync.running) return 'syncStopped';
  const folders = sync.folders || [];
  if (folders.some(folder => folder.State === 'error')) return 'folderError';
  if (folders.some(folder => folder.State === 'syncing')) return 'syncing';
  if (folders.some(folder => folder.State === 'scanning')) return 'scanning';
  return 'syncRunning';
}
