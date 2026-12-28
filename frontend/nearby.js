import { call, errorText } from './desktop.js';
import { clock, t, translateError } from './i18n.js';
import { announce, el, fill, nameActions, setLabel, setText, updateRows } from './ui.js';

const endings = { expired: 'offerExpired', withdrawn: 'offerWithdrawn' };
const offerText = ({ Sender, Project }) => t('inviteFrom', { name: Sender, project: Project });

// PCs that run Syncworking on the same network and the invitations they sent.
export function createNearby({ perform, accept, onChange }) {
  const nameField = el('nearby-name');
  let current = null;
  let failure = '';
  let shownName = '';
  let request = 0;

  function setupOffer(row) {
    const [review, no] = row.querySelectorAll('button');
    const { id, Ended } = row.item;
    review.dataset.changes = no.dataset.changes = 'invitation/' + id;
    review.addEventListener('click', () => accept(review, row.item));
    no.addEventListener('click', () => perform(no, () => call('RespondDirectInvitation', id, false, '')));
    if (!Ended) announce(offerText(row.item));
  }

  function paintOffer(row, item) {
    const { Project, Sender, Expires, Ended } = item;
    const [review, no] = row.querySelectorAll('button');
    const subject = `${Project} · ${Sender}`;
    row.querySelector('.state').dataset.state = Ended ? 'closed' : 'request';
    setText(row.querySelector('p'), offerText(item));
    setText(row.querySelector('small'), Ended ? t(endings[Ended]) : t('answerBy', { time: clock(Expires) }));
    setText(review, Ended ? '' : t('reviewInvite'));
    setLabel(review, t('reviewInvite'), subject);
    setText(no, t(Ended ? 'close' : 'decline'));
    setLabel(no, no.textContent, subject);
  }

  function setupDevice(row) {
    const confirm = row.querySelector('button');
    confirm.addEventListener('click', () => perform(confirm, () => call('ConfirmNearbyDevice', row.item.id)));
  }

  function paintDevice(row, { id, Name, NameConflict }) {
    setText(row.querySelector('strong'), Name);
    setText(row.querySelector('.device-id'), id.slice(0, 12));
    row.querySelector('.record-problem').hidden = row.querySelector('button').hidden = !NameConflict;
    nameActions(row, `${Name} · ${id.slice(0, 12)}`); // Those with this button share their name.
  }

  // Why no device can be found.
  function problem() {
    if (failure) return t('nearbyLoadError', { error: translateError(failure) });
    if (!current) return t('lookingForDevices');
    if (current.Listening) return '';
    // Once this PC has an ID there, an error is only about the names.
    return (!current.Self.ID && translateError(current.Error)) || t('waitingForLan');
  }

  // Names that cannot be stored keep nobody from inviting.
  const warning = () => problem() || translateError(current.Error);

  const devices = () => (current?.Devices ?? []).map((device) => ({ id: device.ID, ...device }));

  // What can still be answered comes before what has ended.
  function renderInvitations() {
    const offers = (current?.Invitations ?? []).map((offer) => ({ id: offer.ID, ...offer }))
      .sort((a, b) => Boolean(a.Ended) - Boolean(b.Ended));
    updateRows(el('invitations'), offers, 'invitation-row', setupOffer, paintOffer);
  }

  function render() {
    updateRows(el('nearby-devices'), devices(), 'nearby-device', setupDevice, paintDevice);
    setText(el('nearby-status'), warning() || (devices().length ? '' : t('noDevices')));
    const self = current?.Self;
    setText(el('nearby-self'), self?.ID && t('ownDeviceID', { id: self.ID.slice(0, 12) }));
    // Leave a name alone that is being typed.
    if (self && self.Name !== shownName) fill(nameField, shownName = self.Name);
  }

  async function load() {
    const latest = ++request;
    try {
      const result = await call('Nearby');
      if (latest !== request) return;
      current = result;
      failure = '';
    } catch (error) {
      if (latest !== request) return;
      failure = errorText(error);
    }
    if (!document.hidden) render();
    onChange();
  }

  el('nearby-name-form').addEventListener('submit', (event) => {
    event.preventDefault();
    perform(event.submitter, async () => {
      await call('SetNearbyName', nameField.value);
      shownName = '';
    });
  });

  return {
    load, render, renderInvitations,
    pendingInvitations: () => (current?.Invitations ?? []).filter((offer) => !offer.Ended).length,
    ownName: () => current?.Self.Name,
    names: () => devices().map(({ Name }) => Name),
    problem,
    receiveHint: () => problem() ? '' : t(current.DirectReady ? 'invitesAppearHere' : 'invitesBlocked'),
    canInvite: (id) => Boolean(current?.DirectReady && devices().some((device) => device.ID === id && device.CanInvite)),
    // Lists who can be invited to a project with these members, or says why nobody can.
    inviteTargets(members) {
      const joined = new Set(members?.map((peer) => peer.nearbyId));
      const targets = devices().filter((device) => !joined.has(device.ID)).map((device) => ({
        ...device, problem: device.CanInvite ? '' : t(device.LegacyDirect ? 'directPeerLegacy' : 'directPeerUnavailable'),
      }));
      if (problem()) return { problem: problem(), targets: [] };
      if (!current.DirectReady) return { problem: t('directLocalUnavailable'), targets: [] };
      return { problem: targets.length ? warning() : t(devices().length ? 'directNoNewDevices' : 'directNoDevices'), targets };
    },
  };
}
