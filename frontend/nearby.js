import { call } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { bindIconAction, button, el, row, setMessage } from './ui.js';

export function createNearbyView({ getProjectState, sendInvitation, respondToInvite, refreshControls }) {
  let nearby = null;
  let nearbyFailed = false;
  let nearbyNameError = '';
  let directTargetsKey = '';
  let announcedInvitations = new Set();
  let popupInvitation = '';
  let popupKey = '';
  let inboxKey = '';
  const invitePopup = el('invite-popup');
  el('dismiss-invite-popup').addEventListener('click', () => {
    showInvitePopup();
    paintInbox(nearby?.Invitations ?? []);
    const target = el('workspace-shell').hidden ? el('close-settings') : el('direct-inbox').querySelector('h2');
    target.focus({ preventScroll: true });
  });
  el('accept-invite-popup').addEventListener('click', () => respondToInvite(popupInvitation, true));
  el('decline-invite-popup').addEventListener('click', () => respondToInvite(popupInvitation, false));

  function showInvitePopup(offer) {
    popupInvitation = offer?.ID || '';
    invitePopup.hidden = !offer;
    const key = JSON.stringify([locale(), offer]);
    if (key === popupKey) return;
    popupKey = key;
    el('invite-popup-project').textContent = offer?.Project || '';
    el('invite-popup-sender').textContent = offer ? t('inviteFrom', { name: offer.Sender }) : '';
    const fingerprint = el('invite-popup-fingerprint');
    fingerprint.textContent = offer?.SenderID.slice(0, 12) || '';
    fingerprint.title = offer?.SenderID || '';
  }

  function paintInbox(invitations) {
    const offers = invitations.filter(offer => offer.ID !== popupInvitation);
    const key = JSON.stringify([locale(), offers]);
    if (key === inboxKey) return;
    inboxKey = key;
    el('direct-inbox').hidden = offers.length === 0;
    el('direct-invitations').replaceChildren(...offers.map(offer => {
      const actions = document.createElement('div');
      actions.className = 'invite-response';
      const decline = button(t('decline'), () => respondToInvite(offer.ID, false));
      decline.className = 'invite-quiet';
      const accept = button(t('accept'), () => respondToInvite(offer.ID, true));
      accept.classList.remove('secondary');
      actions.append(decline, accept);
      const item = row(offer.Project, t('inviteFrom', { name: offer.Sender }), actions);
      const source = item.querySelector('small');
      source.className = 'invite-source';
      const fingerprint = document.createElement('code');
      fingerprint.textContent = offer.SenderID.slice(0, 12);
      fingerprint.title = offer.SenderID;
      source.append(fingerprint);
      return item;
    }));
  }
  const nameSettings = el('nearby-name-settings');
  nameSettings.addEventListener('toggle', () => {
    if (nameSettings.open) {
      el('nearby-name').value = nearby?.Self.Name ?? '';
      nearbyNameError = '';
      el('nearby-name-error').textContent = '';
    }
  });
  el('nearby-name-form').addEventListener('submit', async (event) => {
    event.preventDefault();
    const button = event.currentTarget.querySelector('button');
    button.disabled = true;
    try {
      await call('SetNearbyName', el('nearby-name').value);
      await loadNearby();
      nameSettings.open = false;
    } catch (error) {
      nearbyNameError = error?.message ?? String(error);
      el('nearby-name-error').textContent = translateError(nearbyNameError);
    } finally {
      button.disabled = false;
    }
  });

  async function loadNearby() {
    const result = await call('Nearby');
    if (!nearbyFailed && JSON.stringify(result) === JSON.stringify(nearby)) return;
    nearby = result;
    nearbyFailed = false;
    paintNearby();
  }

  function directStatus(devices, targets) {
    if (nearbyFailed) return t('nearbyLoadError');
    if (!nearby) return t('lookingForDevices');
    if (nearby.Error) return translateError(nearby.Error);
    if (!nearby.Listening) return t('waitingForLan');
    if (!nearby.DirectReady) return t('directLocalUnavailable');
    if (!devices.length) return t('directNoDevices');
    return targets.length ? '' : t('directNoNewDevices');
  }

  function paintDirectTargets() {
    const devices = nearbyFailed ? [] : nearby?.Devices ?? [];
    const state = getProjectState();
    const excluded = new Set((state?.Sync.peers ?? []).map(peer => peer.nearbyId));
    excluded.add(state?.Sent?.DeviceID);
    excluded.add(state?.Pending?.NearbyID);
    const targets = devices.filter(device => !excluded.has(device.ID));
    setMessage('direct-status', directStatus(devices, targets));
    const ready = Boolean(nearby?.DirectReady && nearby.Listening);
    const key = JSON.stringify([targets, nearby?.Conflicts, ready]);
    if (key === directTargetsKey) return;
    directTargetsKey = key;
    const conflicts = new Set((nearby?.Conflicts ?? []).map(name => name.trim().toLowerCase()));
    el('direct-targets').replaceChildren(...targets.map(({ Name, ID, CanInvite, LegacyDirect }) => {
      const detail = ID.slice(0, 12) + (conflicts.has(Name.trim().toLowerCase()) ? ` · ${t('duplicateName')}` : '');
      let send;
      if (ready && CanInvite) {
        send = el('send-invite-action').content.firstElementChild.cloneNode(true);
        bindIconAction(send, t('sendInvite'), Name, () => sendInvitation(ID));
      }
      const status = LegacyDirect ? t('directPeerLegacy') : !CanInvite ? t('directPeerUnavailable') : '';
      return row(Name, detail, send, status);
    }));
  }

  function paintNearby() {
    paintDirectTargets();
    if (!nearby) return;
    const devices = nearby.Devices ?? [];
    const self = nearby.Self;
    nameSettings.hidden = !self.ID;
    el('nearby-self').textContent = self.ID ? [self.Name, self.ID.slice(0, 12)].join(' · ') : '';
    el('nearby-status').textContent = translateError(nearby.Error) || (!nearby.Listening ? t('waitingForLan') :
      devices.length ? '' : t('noDevices'));
    el('nearby-devices').replaceChildren(...devices.map(({ Name, ID }) => {
      const item = document.createElement('li');
      const fingerprint = document.createElement('small');
      fingerprint.textContent = ID.slice(0, 12);
      fingerprint.title = ID;
      item.append(Name, fingerprint);
      return item;
    }));
    el('nearby-warnings').replaceChildren(...(nearby.Conflicts ?? []).map(name => {
      const item = document.createElement('li');
      item.textContent = t('nameConflict', { name });
      return item;
    }));
    const invitations = nearby.Invitations ?? [];
    const currentInvite = invitations.find(offer => offer.ID === popupInvitation);
    const newInvite = invitations.filter(offer => !announcedInvitations.has(offer.ID)).at(-1);
    announcedInvitations = new Set(invitations.map(offer => offer.ID));
    showInvitePopup(currentInvite || newInvite);
    paintInbox(invitations);
    refreshControls();
  }

  async function pollNearby() {
    try { await loadNearby(); }
    catch {
      if (!nearbyFailed) {
        nearbyFailed = true;
        el('nearby-status').textContent = t('nearbyLoadError');
        paintDirectTargets();
      }
    }
    finally { setTimeout(pollNearby, 2000); }
  }

  function renderLanguage() {
    directTargetsKey = '';
    paintNearby();
    el('nearby-name-error').textContent = translateError(nearbyNameError);
    if (nearbyFailed) el('nearby-status').textContent = t('nearbyLoadError');
  }

  return { load: loadNearby, poll: pollNearby, renderLanguage, paintDirectTargets };
}
