import { call } from './desktop.js';
import { t, translateError } from './i18n.js';
import { button, el, row } from './ui.js';

export function createNearbyView({ sendInvitation, respondToInvite, refreshControls }) {
  let nearby = null;
  let nearbyFailed = false;
  let nearbyNameError = '';
  let directTargetsKey = '';
  let announcedInvitations = new Set();
  let popupInvitation = '';
  const invitePopup = el('invite-popup');
  el('dismiss-invite-popup').addEventListener('click', () => showInvitePopup());
  el('accept-invite-popup').addEventListener('click', () => respondToInvite(popupInvitation, true));
  el('decline-invite-popup').addEventListener('click', () => respondToInvite(popupInvitation, false));

  function showInvitePopup(offer) {
    popupInvitation = offer?.ID || '';
    invitePopup.hidden = !offer;
    el('invite-popup-message').textContent = offer ?
      t('popupMessage', { sender: offer.Sender, id: offer.SenderID.slice(0, 12), project: offer.Project }) : '';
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

  function paintNearby() {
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
    const eligible = nearby.DirectReady ? devices.filter(device => device.CanInvite) : [];
    const directKey = JSON.stringify([eligible, nearby.Conflicts]);
    if (directKey !== directTargetsKey) {
      directTargetsKey = directKey;
      el('direct-invite').hidden = !eligible.length;
      const conflicts = new Set((nearby.Conflicts ?? []).map(name => name.trim().toLowerCase()));
      el('direct-targets').replaceChildren(...eligible.map(({ Name, ID }) => {
        const detail = ID.slice(0, 12) + (conflicts.has(Name.trim().toLowerCase()) ? ` · ${t('duplicateName')}` : '');
        return row(Name, detail, button(t('sendInvite'), () => sendInvitation(ID)));
      }));
    }
    const invitations = nearby.Invitations ?? [];
    const newInvite = invitations.filter(offer => !announcedInvitations.has(offer.ID)).at(-1);
    announcedInvitations = new Set(invitations.map(offer => offer.ID));
    if (newInvite) showInvitePopup(newInvite);
    else if (popupInvitation) showInvitePopup(invitations.find(offer => offer.ID === popupInvitation));
    el('direct-inbox').hidden = invitations.length === 0;
    el('direct-invitations').replaceChildren(...invitations.map(offer => {
      const actions = document.createElement('div');
      actions.className = 'direct-actions';
      actions.append(button(t('accept'), () => respondToInvite(offer.ID, true)),
        button(t('decline'), () => respondToInvite(offer.ID, false)));
      return row(offer.Project, `${offer.Sender} · ${offer.SenderID.slice(0, 12)}`, actions);
    }));
    refreshControls();
  }

  async function pollNearby() {
    try { await loadNearby(); }
    catch {
      nearbyFailed = true;
      el('nearby-status').textContent = t('nearbyLoadError');
    }
    finally { setTimeout(pollNearby, 2000); }
  }

  function renderLanguage() {
    directTargetsKey = '';
    paintNearby();
    el('nearby-name-error').textContent = translateError(nearbyNameError);
    if (nearbyFailed) el('nearby-status').textContent = t('nearbyLoadError');
  }

  return { load: loadNearby, poll: pollNearby, renderLanguage };
}
