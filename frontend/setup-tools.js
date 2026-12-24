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

export function createSetupTools({ perform }) {
  const running = new Map();
  const results = new Map();

  function render() {
    for (const [tool, { key, port, error }] of results) {
      setMessage(tools[tool].status, error ? translateError(error) : t(key, { tool, port }), Boolean(error));
    }
  }

  async function run(tool) {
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

  // A dialog that needs a program joins an installation that already runs.
  function install(tool) {
    if (!running.has(tool)) running.set(tool, run(tool));
    return running.get(tool);
  }

  function start(tool) {
    return perform(el(tools[tool].control), () => install(tool).catch(() => { /* Shown beside the button. */ }));
  }

  // The installer passes what was selected in it, but any program on this PC can
  // do the same. All questions come first, because each setup can take minutes.
  async function offer(selected) {
    const wanted = [];
    for (const tool of selected) {
      const { action, help } = tools[tool];
      if (await confirmChange({ action: t(action), name: t('thisPC'), effect: [t(help), t('setupSelected')].join('\n\n') })) wanted.push(tool);
    }
    for (const tool of wanted) await start(tool);
  }

  for (const tool of Object.keys(tools)) el(tools[tool].control).addEventListener('click', () => start(tool));

  return { install, offer, render };
}
