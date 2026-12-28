import { renderAgentConnections } from './agent-connections.js';
import { call } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { confirmChange, el, nameActions, setPath, setState, setText, toggleDetails, updateRows } from './ui.js';

// Why the others are not offered a program of this PC.
function profileProblem({ file, profile, code, params }) {
  const place = ['compute/' + file, profile].filter(Boolean).join(' · ');
  return `${place} · ${t(params?.line ? code + '-line' : code, params)}`;
}

export function createProjectFolders({ attempt, perform, notice, openGit }) {
  // Files and agents on this PC can change at any time without the window.
  async function inspect(row) {
    const { entry, folder } = row.item;
    call('CheckAgentClients').catch(() => { /* The next scheduled check follows. */ });
    // A folder that cannot be read says so when the person adds instructions.
    row.dataset.instructions = await call('AgentInstructionState', entry.ID, folder.ID).catch(() => 'missing');
    paintInstructions(row);
  }

  function paintInstructions(row) {
    const instructions = row.item.folder.Path && row.dataset.instructions;
    const control = row.querySelector('[data-action="instructions"]');
    setText(control, (instructions === 'missing' && t('addAgentInstructions')) || (instructions === 'outdated' && t('updateAgentInstructions')));
    nameActions(row, row.item.folder.Name);
  }

  function setup(row) {
    const on = (action, handler) => {
      const control = row.querySelector(`[data-action="${action}"]`);
      control.addEventListener('click', () => handler(row.item, control));
    };
    on('open', ({ folder }) => attempt(() => call('OpenFolder', folder.Path, false)));
    on('manage', (_, control) => {
      const details = row.querySelector('.record-details');
      toggleDetails(control, details);
      if (!details.hidden && row.item.folder.Path) inspect(row);
    });
    on('git', openGit);
    on('relocate', async ({ entry, folder, status }, control) => {
      let path, moved;
      await perform(control, async () => {
        // The folder that is there now can be the one to go on with.
        const chosen = await call('ChooseFolder', status?.State === 'missing' ? '' : folder.Path ?? '');
        if (!chosen) return;
        moved = await call('IsMovedFolder', entry.ID, folder.ID, chosen);
        path = chosen;
      });
      if (!path || !row.isConnected) return;
      // The files of any other directory reach all devices.
      const change = { action: t('relocateHere'), name: folder.Name, identifier: path, effect: t('relocateEffect') };
      if (moved || await confirmChange(change)) perform(control, () => call('RelocateFolder', entry.ID, folder.ID, path));
    });
    on('instructions', ({ entry, folder }, control) => perform(control, async () => {
      const renewed = row.dataset.instructions === 'outdated';
      const changed = await call('AddAgentInstructions', entry.ID, folder.ID);
      await inspect(row);
      if (changed) notice(renewed ? 'agentInstructionsUpdated' : 'agentInstructionsAdded', { values: { name: folder.Name } });
    }));
    on('unshare', async ({ entry, folder, added }, control) => {
      const change = { action: t('unshareFolder'), name: folder.Name, identifier: folder.Path, effect: t('unshareEffect'), danger: true };
      // Nobody else has a folder yet that waits for the next start.
      if (added || await confirmChange(change)) perform(control, () => call('ChangeFolder', entry.ID, '', folder.ID));
    });
  }

  // Says only what the state of the whole project does not say already.
  function stateOf({ added, status }) {
    if (added) return ['stopped', t('shareOnStart')];
    if (!status) return ['', ''];
    const remaining = status.Remaining && t('remaining', { count: status.Remaining.toLocaleString(locale()) });
    const state = status.Error ? 'error' : status.State;
    // Nothing arrives while the devices that have the rest are away.
    if (state === 'idle') return remaining ? ['waiting', remaining] : ['', ''];
    return [state, [t('state-' + state), remaining].filter(Boolean).join(' · ')];
  }

  function paint(row, item) {
    const { folder, git, status, profileProblems } = item;
    setText(row.querySelector('strong'), folder.Name);
    setState(row.querySelector('.state'), ...stateOf(item));
    setPath(row.querySelector('.record-main .path'), folder.Path ?? '');
    setText(row.querySelector('.record-details .path'), folder.Path);
    setText(row.querySelector('.folder-git'), git && `Git ${git.Remote}/${git.RemoteBranch}`);
    const programs = profileProblems?.map(profileProblem) ?? [];
    const problems = [translateError(status?.Error || status?.Warning), programs.length && t('programsNotOffered'), ...programs];
    setText(row.querySelector('.record-problem'), problems.filter(Boolean).join('\n'));
    const missing = !folder.Path || status?.State === 'missing';
    row.querySelector('[data-action="relocate"]').hidden = !missing && status?.State !== 'unrecognized';
    row.querySelector('[data-action="open"]').hidden = missing;
    row.querySelector('[data-action="git"]').hidden = !folder.Path;
    renderAgentConnections(row.querySelector('.agent-connections'), item, perform);
    setText(row.querySelector('.device-id'), folder.ID);
    paintInstructions(row);
  }

  return function render({ state, catalog, error }) {
    const entry = state?.Entry;
    const folders = entry?.Project.Folders ?? [];
    const statuses = new Map(error ? [] : state?.Sync.folders?.map((status) => [status.ID, status])); // The last ones may be over.
    el('empty-folders').hidden = folders.length > 0;
    el('folders-hint').hidden = !folders.length;
    const waits = !state?.Sync.running; // While the sync runs, the others learn of a change at once.
    const removed = waits && entry?.PendingFolderRemoves?.length;
    setText(el('folders-removed'), removed && t('unshareOnStart', { count: removed }));
    updateRows(el('folders'), folders.map((folder) => ({
      id: `${entry.ID}/${folder.ID}`, entry, folder,
      status: statuses.get(folder.ID),
      added: waits && entry.PendingFolderAdds?.includes(folder.ID),
      git: entry.GitFolders?.[folder.ID],
      connections: catalog?.AgentConnections?.[entry.ID]?.[folder.ID],
      setupUnavailable: catalog?.AgentSetupUnavailable,
      profileProblems: catalog?.ProfileProblems?.[folder.ID],
    })), 'folder-row', setup, paint);
  };
}
