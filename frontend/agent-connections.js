import { call } from './desktop.js';
import { t } from './i18n.js';
import { setText, updateRows } from './ui.js';

const names = { codex: 'Codex', claude: 'Claude Code' };

function describe({ client, state, mcp, hook }) {
  if (state !== 'configured') return t('client-' + state);
  if (mcp && hook) return t('clientVerified');
  if (hook) return t('clientWaitingMCP');
  if (client === 'codex') return t(mcp ? 'codexWaitingHook' : 'codexConfigured');
  return t(mcp ? 'claudeWaitingHook' : 'claudeConfigured');
}

// The agents of this PC that work in one folder. The app connects them by
// itself, and a person can disconnect each of them.
export function renderAgentConnections(list, { entry, folder, connections, setupUnavailable }, perform) {
  function setup(row) {
    const control = row.querySelector('button');
    control.dataset.changes = 'agents/' + folder.ID;
    control.addEventListener('click', () => perform(control, () =>
      call(row.item.state === 'removed' ? 'RestoreAgentSetup' : 'RemoveAgentSetup', entry.ID, folder.ID, row.item.id)));
  }

  function paint(row, connection) {
    const { id, state } = connection;
    const name = names[id] ?? id;
    setText(row.querySelector('span'), id ? `${name} · ${describe(connection)}` : t(setupUnavailable ? 'agentSetupUnavailable' : 'checkingAgentClients'));
    const control = row.querySelector('button');
    setText(control, id && state !== 'not-found' && t(state === 'removed' ? 'connectAgent' : 'disconnectAgent'));
    control.setAttribute('aria-label', `${control.textContent} · ${name} · ${folder.Name}`);
  }

  const rows = connections?.map((connection) => ({ ...connection, id: connection.client })) ?? [];
  updateRows(list, rows.length ? rows : [{ id: '' }], 'agent-connection', setup, paint);
}
