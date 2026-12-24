import { call } from './desktop.js';
import { sentences, t } from './i18n.js';
import { projectName } from './project.js';
import { confirmChange, nameActions, setText, updateRows } from './ui.js';

// What other PCs may run on this one and run now, by device. The list of
// projects tells it, because that does not wait for a busy sync engine.
export const commandsOf = (catalog, project) => catalog?.Commands?.[project] ?? {};
export const canRun = (commands) => commands?.permission === 'allowed' || Boolean(commands?.running);
export const runsCommands = (catalog, project) => Object.values(commandsOf(catalog, project)).some(({ running }) => running);
export const lendsCommands = (catalog, project) => Object.values(commandsOf(catalog, project)).some(canRun);

export const withdrawalEffect = () => sentences(t('commandsEnd'), t('commandsLeave'));

const inOneLine = (command) => command.split(/[\r\n]+/).map((line) => line.trim()).filter(Boolean).join(' ⏎ ');

export function createPeerCommands({ attempt, perform, notice }) {
  // Somebody who ends a command or a permission does not wait for another
  // change of the project, which can take minutes.
  function setup(row) {
    const [allow, withdraw] = ['allow', 'withdraw'].map((action) => row.querySelector(`[data-action="${action}-commands"]`));
    // Windows shows the question. The page has no way to answer it, and stays
    // usable meanwhile.
    allow.addEventListener('click', () => {
      const { entry, peer } = row.item;
      attempt(() => call('AllowPeerCommands', entry.ID, peer.id));
    });
    withdraw.dataset.changes = row.item.id + '/commands';
    withdraw.addEventListener('click', async () => {
      const { entry, name, peer, unlisted } = row.item;
      const signIn = (peer.sshApproved && 'commandsSSHStays') || (unlisted && 'commandsSSHMayStay');
      const effects = [sentences(t('commandsWithdrawEffect', { name, project: projectName(entry) }), withdrawalEffect()), signIn && t(signIn, { name })];
      const change = { action: t('commandsWithdraw'), name, identifier: peer.id, effect: effects.filter(Boolean).join('\n\n'), danger: true };
      if (!await confirmChange(change)) return;
      perform(withdraw, async () => {
        const others = await call('WithdrawPeerCommands', entry.ID, peer.id);
        if (others?.length) notice('commandsStillAllowed', { values: { name, projects: others.join(', ') } });
      });
    });
  }

  function setupCommand(row) {
    const control = row.querySelector('[data-action="stop-command"]');
    control.dataset.changes = `${row.item.projectID}/command/${row.item.id}`;
    // The next command moves up to where this one was. Without the question, a
    // second press would stop that as well.
    control.addEventListener('click', async () => {
      const { projectID, deviceID, run, command, place } = row.item;
      const identifier = inOneLine(command).slice(0, 300);
      const change = { action: t('commandStop'), name: place, identifier, effect: sentences(t('commandHere'), t('commandsLeave')), danger: true, dismiss: t('commandKeep') };
      if (await confirmChange(change)) perform(control, () => call('StopPeerCommand', projectID, deviceID, run));
    });
  }

  function paintCommand(row, { command }) {
    const text = row.querySelector('code');
    setText(text, inOneLine(command));
    text.title = command;
    nameActions(row, command.trim().split('\n', 1)[0].slice(0, 80)); // A script can have thousands of characters.
  }

  // Agents can report work from a PC that is not connected to this one.
  function paint(row, { entry, name, peer, catalog, commands = {} }) {
    const { permission = '', running = [] } = commands;
    const allowed = permission === 'allowed';
    const texts = { allowed: 'commandsAllowed', denied: 'commandsDenied' };
    setText(row.querySelector('.commands-permission'), permission && t(texts[permission]));
    row.querySelector('[data-action="allow-commands"]').hidden =
      allowed || !catalog?.CanAllowCommands || !peer?.connected || !peer.directLan || !peer.nearbyId;
    row.querySelector('[data-action="withdraw-commands"]').hidden = !allowed;
    row.querySelector('.commands-running').hidden = !running.length;
    updateRows(row.querySelector('.commands-running ul'), running.map(({ id, command }) => ({
      id: String(id), run: id, command, place: `${name} · ${projectName(entry)}`, projectID: entry.ID, deviceID: peer.id,
    })), 'peer-command-row', setupCommand, paintCommand);
  }

  return { setup, paint };
}
