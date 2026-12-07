import { locale, t } from './i18n.js';
import { bindIconAction, el, row } from './ui.js';

function peerName(peer) {
  return peer.displayName || peer.name || peer.id.slice(0, 7);
}

function peerRow(peer, action) {
  const item = row(peerName(peer), '', action, t(peer.connected ? 'connected' : 'awaitingConnection'));
  item.dataset.connected = String(peer.connected);
  item.querySelector('strong').title = peer.id;
  if (peer.name && peer.displayName && peer.name !== peer.displayName) {
    const computer = document.createElement('span');
    computer.className = 'peer-computer-name';
    computer.textContent = peer.name;
    item.querySelector('.record-status').after(computer);
  }
  return item;
}

export function createProjectMembers(revokeAccess) {
  const settings = el('project-settings-dialog');
  let managedPeersKey = '';

  function renderSettings(state) {
    if (!settings.open || state?.Entry?.Role !== 'host') return;
    const projectID = state.Entry.ID;
    const { running } = state.Sync;
    const peers = state.Sync.peers ?? [];
    el('empty-managed-peers').hidden = peers.length > 0 || Boolean(running && (state.Pending || state.Sent));
    el('empty-managed-peers').textContent = t(running ? 'noMembers' : 'startToSeeMembers');
    const count = el('managed-peer-count');
    count.hidden = !running || !peers.length;
    count.textContent = `(${new Intl.NumberFormat(locale()).format(peers.length)})`;

    const key = JSON.stringify([locale(), projectID, peers]);
    if (key === managedPeersKey) return;
    managedPeersKey = key;
    el('managed-peers').replaceChildren(...peers.map((peer) => {
      const revoke = el('revoke-peer-action').content.firstElementChild.cloneNode(true);
      bindIconAction(revoke, t('revokeAccess'), peerName(peer), async () => {
        await revokeAccess(projectID, peer.id);
        if (settings.open && document.activeElement === document.body) {
          (revoke.isConnected ? revoke : el('close-project-settings')).focus();
        }
      });
      return peerRow(peer, revoke);
    }));
  }

  function render(state) {
    const peers = state?.Sync.peers ?? [];
    el('project-settings-members').hidden = state?.Entry?.Role !== 'host';
    el('empty-members').hidden = peers.length > 0;
    el('empty-members').textContent = t(state?.Sync.running ? 'noMembers' : 'startToSeeMembers');
    el('peers').replaceChildren(...peers.map((peer) => peerRow(peer)));
    renderSettings(state);
  }

  return { render, renderSettings };
}
