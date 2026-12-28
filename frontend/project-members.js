import { call } from './desktop.js';
import { agentName } from './cluster.js';
import { dateFormat, locale, t, timeAgo, translateError } from './i18n.js';
import { canRun, commandsOf, withdrawalEffect } from './peer-commands.js';
import { canManage, isStopped, projectName } from './project.js';
import { confirmChange, el, nameActions, setLabel, setState, setText, toggleDetails, updateRows } from './ui.js';
import { currentWork, lastFinished, workPlace, workState } from './work.js';

// Names who else reports work on the same files, before that ends in a conflict.
export function overlapText({ overlaps }) {
  const devices = new Set(overlaps?.map(({ device }) => device));
  const files = new Set(overlaps?.flatMap(({ paths }) => paths));
  return devices.size ? t('taskOverlap', { devices: [...devices].join(', '), files: [...files].join(', ') }) : '';
}

export function createProjectMembers({ perform, openDesktop, openShell, reviewShell, openTask, openFinished, ownName, canInvite, commands }) {
  el('finished-tasks').addEventListener('click', openFinished);

  function setup(row) {
    const on = (action, handler) => {
      const control = row.querySelector(`[data-action="${action}"]`);
      control.addEventListener('click', () => handler(row.item, control));
    };
    on('manage', (_, control) => toggleDetails(control, row.querySelector('.record-details')));
    on('review-ssh', ({ entry, peer, name }, control) => reviewShell(entry.ID, peer.id, name, projectName(entry), control));
    on('desktop', openDesktop);
    on('shell', openShell);
    on('invite', async ({ entry, peer }, control) => {
      await perform(control, () => call('SendDirectInvitation', entry.ID, peer.nearbyId));
      el('sent-invitation').scrollIntoView({ block: 'nearest' }); // It waits above the devices.
    });
    commands.setup(row);
    on('revoke-ssh', async ({ entry, name, peer }, control) => {
      const change = { action: t('sshRevoke'), name, identifier: peer.id, effect: t('sshRevokeEffect', { name }), danger: true };
      if (await confirmChange(change)) perform(control, () => call('RevokePeerSSH', entry.ID, peer.id));
    });
    on('revoke', async ({ entry, name, peer, commands: own }, control) => {
      const effects = [t('revokeEffect', { name }), peer.sshApproved && t('sshRevokeEffect', { name }), canRun(own) && withdrawalEffect()];
      const change = { action: t('revokeAccess'), name, identifier: peer.id, effect: effects.filter(Boolean).join('\n\n'), danger: true };
      if (await confirmChange(change)) perform(control, () => call('RevokeGuest', entry.ID, peer.id));
    });
  }

  function setupTask(row) {
    row.querySelector('button').addEventListener('click', () => openTask(row.item.work.id));
  }

  function paintTask(row, { work }) {
    const { label, tone, attention } = workState(work);
    const control = row.querySelector('button');
    const title = work.provisional ? t('taskUntitled') : work.title;
    const agent = work.worker_agent ? agentName(work.worker_agent, work.worker_profile) : agentName(work.agent, work.profile);
    setState(row.querySelector('.state'), tone, t(label));
    setText(row.querySelector('strong'), title);
    setText(row.querySelector('.task-agent span'), agent);
    const time = row.querySelector('time');
    time.dateTime = work.updated_at;
    time.title = dateFormat().format(new Date(work.updated_at));
    setText(time, timeAgo(work.updated_at));
    const overlap = row.querySelector('.task-overlap');
    setText(overlap, overlapText(work));
    setLabel(control, [title, attention && t('work-issue'), t(label), agent, time.textContent, overlap.textContent].filter(Boolean).join(' · '));
  }

  function linkOf({ self, peer, unsent, known, complete, unmatched }) {
    if (self || !known) return ['', ''];
    if (!peer) return complete && unmatched ? unmatched : ['', ''];
    if (peer.replaced) return ['offline', t('joinedAgain')];
    if (peer.needsInvite && !peer.connected) return ['request', t('needsInvite')];
    const missing = peer.connected && unsent?.[peer.id];
    const seen = !peer.connected && peer.lastSeen;
    return [peer.connected ? 'connected' : 'offline', [
      t(peer.connected ? 'connected' : 'notConnected'),
      missing && t('toSend', { count: missing.toLocaleString(locale()) }),
      seen && t('lastConnected', { time: timeAgo(new Date(seen * 1000).toISOString()) }),
    ].filter(Boolean).join(' · ')];
  }

  function paint(row, item) {
    const { name, peer, self, unlisted, manager, manages, inviting, catalog, tasks, known } = item;
    const show = (action, visible) => { row.querySelector(`[data-action="${action}"]`).hidden = !visible; };
    const reachable = peer?.connected && peer.directLan;
    row.dataset.link = (self && 'up') || (peer && known && (peer.connected ? 'up' : 'down')) || 'unknown';
    setText(row.querySelector('.record-title strong'), name);
    setState(row.querySelector('.record-title .state'), ...linkOf(item));
    setText(row.querySelector('.peer-role'), [self && name !== t('thisPC') && t('thisPC'), manager && 'Manager'].filter(Boolean).join(' · '));
    setText(row.querySelector('.peer-computer'), peer?.name === name ? '' : peer?.name);
    setText(row.querySelector('.device-id'), peer?.id);
    show('review-ssh', peer?.sshRequest);
    show('desktop', reachable && catalog?.CanOpenPeerDesktop);
    show('shell', reachable && catalog?.CanOpenPeerShell);
    show('invite', manages && !inviting && peer && !self && !peer.connected && !peer.replaced && canInvite(peer.nearbyId));
    setText(row.querySelector('[data-action="manage"]'), peer?.id && t(self ? 'activityDeviceID' : 'manage'));
    show('revoke-ssh', peer?.sshApproved);
    show('revoke', manages && peer && !self && !unlisted);
    updateRows(row.querySelector('.peer-tasks'), tasks.map((work) => ({ id: work.id, work })), 'peer-task-row', setupTask, paintTask);
    nameActions(row, name);
    commands.paint(row, item);
  }

  // The Manager comes first, because the others are connected through it. A
  // guest knows the other guests only by what their agents report.
  function devices({ Entry: entry, Sync }, work, allowed) {
    const items = [{ key: 'self', peer: { id: Sync.deviceId }, name: ownName() || t('thisPC'), self: true, manager: canManage(entry), tasks: [] }];
    for (const peer of Sync.peers ?? []) {
      items.push({ key: peer.id, peer, name: peer.displayName || peer.name || peer.id.slice(0, 7), manager: peer.manager, tasks: [] });
    }
    // The sync engine names no devices while it is stopped or too busy. One that
    // may run commands here stays within reach all the same.
    for (const [id, own] of Object.entries(allowed)) {
      if (!canRun(own) || items.some(({ peer }) => peer.id === id)) continue;
      items.push({ key: id, peer: { id }, name: own.name || id.slice(0, 7), unlisted: true, tasks: [] });
    }
    items.sort((a, b) => Boolean(b.manager) - Boolean(a.manager));
    for (const task of currentWork(work)) {
      const { device, own } = workPlace(task);
      const all = items.filter((item) => own ? item.self : !item.self && item.name === device);
      const current = all.filter((item) => !item.peer?.replaced);
      const named = current.length ? current : all;
      let item = named[0];
      // Two devices with one name cannot be told apart. A device that has left, has a
      // new name or came in through another Manager still has its reports here.
      if (named.length !== 1) {
        const key = 'name/' + device;
        item = items.find((other) => other.key === key);
        const unmatched = device && ['unknown', t(named.length ? 'sharedName' : 'unusedName')];
        if (!item) items.push(item = { key, name: device || t('unnamedDevice'), unmatched, tasks: [] });
      }
      item.tasks.push(task);
    }
    return items;
  }

  // Says what the connections between the devices mean, and where the missing
  // actions are.
  function hint(state, others) {
    const { Entry, Sync, ManagerAway } = state;
    const [manages, stopped] = [canManage(Entry), isStopped(state)];
    if (stopped && others) return t(manages ? 'reportsFromLastSync' : 'tasksSyncPaused');
    if (stopped) return t(manages ? 'startToInvite' : 'startToSeeMembers');
    if (!manages && !ManagerAway) return t('managerInvites');
    if (!manages) return t(Sync.peers?.some((peer) => peer.manager && peer.needsInvite) ? 'managerNeedsInvite' : 'managerAwayHelp');
    return Sync.peers?.length > 1 ? t('managerConnects') : '';
  }

  return function render({ state, catalog, now, error }) {
    const entry = state?.Entry;
    const allowed = commandsOf(catalog, entry?.ID);
    const items = entry ? devices(state, now.work, allowed) : [];
    if (entry) setText(el('members-hint'), hint(state, items.some(({ self, tasks }) => !self && tasks.length)));
    setText(el('members-failed'), now.workFailed && t('tasksLoadFailed', { error: translateError(now.workFailed) }));
    const finished = lastFinished(now.work);
    setText(el('finished-tasks'), finished && t('finishedLately', { count: finished.toLocaleString(locale()) }));
    el('take-over-project').hidden = !state?.ManagerAway;
    updateRows(el('peers'), items.map((item) => ({
      ...item, id: `${entry.ID}/${item.key}`, entry, catalog, manages: canManage(entry), unsent: now.unsent, known: !error && state.State !== 'unknown' && !item.unlisted,
      commands: allowed[item.peer?.id],
      complete: state.Sync.running && canManage(entry), // Guests know only the Manager.
      inviting: Boolean(state.Pending || (state.Sent && !state.Sent.Outcome)), // One at a time.
    })), 'peer-row', setup, paint);
  };
}
