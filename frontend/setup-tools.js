import { call, errorText } from './desktop.js';
import { t, translateError } from './i18n.js';
import { confirmChange, el, setMessage } from './ui.js';

// Programs that Windows installs after asking for approval. That can take
// minutes, so each reports beside its own button in the settings.
const tools = {
  Moonlight: { control: 'install-moonlight', status: 'moonlight-status', action: 'installMoonlight', help: 'screenViewerHelp', busy: 'screenInstalling', done: 'screenViewerReady' },
  Sunshine: { control: 'setup-sunshine', status: 'sunshine-status', action: 'setupSunshine', help: 'screenHostHelp', busy: 'screenInstalling', done: 'screenHostOpened' },
  OpenSSH: { control: 'setup-ssh-server', status: 'ssh-server-status', action: 'setupSSH', help: 'sshHostHelp', busy: 'sshSettingUp', done: 'sshServerReady' },
};

export function createSetupTools({ perform, notice }) {
  const running = new Map();
  const results = new Map();
  const joined = new Set(); // A dialog waits for these and tells of a failure itself.

  function render() {
    for (const [tool, { key, port, error }] of results) {
      setMessage(tools[tool].status, error ? translateError(error) : t(key, { tool, port }), Boolean(error));
    }
  }

  async function run(tool) {
    joined.delete(tool);
    results.set(tool, { key: tools[tool].busy });
    render();
    try {
      const port = tool === 'OpenSSH' ? await call('SetupSSHServer') : await call('InstallScreenTool', tool);
      results.set(tool, { key: tools[tool].done, port });
      return port;
    } catch (error) {
      results.set(tool, { error: errorText(error) });
      throw error;
    } finally {
      running.delete(tool);
      render();
    }
  }

  function install(tool) {
    if (!running.has(tool)) running.set(tool, run(tool));
    return running.get(tool);
  }

  // A dialog that needs a program joins an installation that already runs.
  function join(tool) {
    const result = install(tool);
    joined.add(tool);
    return result;
  }

  // The result stands beside the button. Somebody who has gone on to something
  // else hears of a failure there.
  function tell(tool) {
    if (joined.has(tool) || el(tools[tool].status).checkVisibility()) return;
    notice('', { message: results.get(tool).error, prefix: tool, error: true });
  }

  function start(tool, before = Promise.resolve()) {
    return perform(el(tools[tool].control), () => before.then(() => install(tool)).catch(() => tell(tool)));
  }

  // The installer passes what was selected in it, but any program on this PC can
  // do the same. All questions come first, because each setup can take minutes.
  async function offer(selected) {
    const wanted = [];
    for (const tool of selected) {
      const { action, help } = tools[tool];
      if (await confirmChange({ action: t(action), name: t('thisPC'), effect: [t(help), t('setupSelected')].join('\n\n') })) wanted.push(tool);
    }
    // All are started at once and take turns, because a start clears the messages.
    let last;
    for (const tool of wanted) last = start(tool, last);
    await last;
  }

  for (const tool of Object.keys(tools)) el(tools[tool].control).addEventListener('click', () => start(tool));

  return { install: join, offer, render };
}
