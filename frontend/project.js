export const maxProjectFolders = 12;

export function projectName(entry) {
  return entry?.LocalName || entry?.Project?.DisplayName || entry?.Project?.Name || '';
}

export function projectConflicts(catalog, id) {
  return catalog?.FileConflicts?.[id] || [];
}
