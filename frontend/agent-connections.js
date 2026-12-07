import { t } from './i18n.js';

function statusMessage({ client, state, mcp, hook }) {
  if (state !== 'configured') return t('client-' + state);
  if (mcp && hook) return t('clientVerified');
  if (hook) return t('clientWaitingMCP');
  if (client === 'codex') return t(mcp ? 'codexWaitingHook' : 'codexConfigured');
  return t(mcp ? 'claudeWaitingHook' : 'claudeConfigured');
}

export function renderAgentConnections(element, clients, unavailable) {
  const key = JSON.stringify([clients, Boolean(unavailable)]);
  if (element.dataset.state === key) return;
  element.dataset.state = key;
  if (!clients?.length) {
    element.textContent = t(unavailable ? 'agentSetupUnavailable' : 'checkingAgentClients');
    return;
  }
  element.replaceChildren(...clients.map((client) => {
    const line = document.createElement('span');
    const name = client.client === 'codex' ? 'Codex' : 'Claude Code';
    line.textContent = name + ' · ' + statusMessage(client);
    return line;
  }));
}
