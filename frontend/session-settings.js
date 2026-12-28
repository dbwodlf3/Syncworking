import { call } from './desktop.js';
import { t } from './i18n.js';
import { projectName } from './project.js';
import { closeAfter, confirmChange, el, fill, fromTemplate, openDialog, setOptions, setText } from './ui.js';

// Only the local window can grant permissions. Each folder has independent
// sending and receiving choices. Never include a private directory in a notice.
export function createSessionSettings({ perform, attempt, notice, reload }) {
  const dialog = el('session-settings');
  const form = el('session-settings-form');
  const folder = el('session-folder');
  const fields = el('session-options');
  const auto = el('session-auto');
  const helpers = el('session-helpers');
  const limit = el('session-limit');
  const list = el('session-accounts');
  const save = el('session-save');
  let visit;

  function refresh() {
    helpers.disabled = limit.disabled = !auto.checked;
    el('session-add').disabled = list.childElementCount >= 12;
    el('session-no-accounts').hidden = list.childElementCount > 0;
  }

  function add(account = { provider: 'codex', slots: 1, daily_limit: 10, timeout_seconds: 600 }) {
    const row = fromTemplate('session-account-row');
    const field = name => row.querySelector('[name="' + name + '"]');
    for (const name of ['alias', 'home', 'slots', 'daily_limit', 'timeout_seconds']) fill(field(name), String(account[name] ?? ''));
    fill(field('tags'), account.tags?.join(', ') ?? '');
    field('provider').value = account.provider;
    field('enabled').checked = Boolean(account.enabled);
    const choose = row.querySelector('[data-action="choose"]');
    choose.addEventListener('click', () => attempt(async () => {
      const path = await call('ChooseFolder', field('home').value);
      if (path && row.isConnected) field('home').value = path;
    }));
    const sync = () => {
      row.querySelector('.session-path').hidden = field('home').disabled = field('provider').value === 'antigravity';
    };
    field('provider').addEventListener('change', sync);
    sync();
    row.querySelector('[data-action="remove"]').addEventListener('click', () => {
      row.remove();
      refresh();
      el('session-add').focus();
    });
    list.append(row);
    refresh();
    return field('alias');
  }

  function values() {
    const accounts = [...list.children].map(row => {
      const field = name => row.querySelector('[name="' + name + '"]');
      return {
        provider: field('provider').value, alias: field('alias').value.trim(),
        home: field('home').disabled ? '' : field('home').value.trim(), enabled: field('enabled').checked,
        tags: field('tags').value.toLowerCase().split(/[,\s]+/).filter(Boolean),
        slots: field('slots').valueAsNumber, daily_limit: field('daily_limit').valueAsNumber,
        timeout_seconds: field('timeout_seconds').valueAsNumber,
      };
    });
    return { auto: auto.checked, helpers: auto.checked && helpers.checked, limit: limit.valueAsNumber || 3, accounts };
  }

  async function read(project, folderID) {
    const current = visit = { project, folderID };
    list.replaceChildren();
    fields.disabled = save.disabled = true;
    await attempt(async () => {
      const settings = await call('SessionSettings', project, folderID);
      if (current !== visit || !dialog.open) return;
      auto.checked = settings.auto;
      helpers.checked = settings.helpers;
      fill(limit, String(settings.limit));
      for (const account of settings.accounts ?? []) add(account);
      fields.disabled = save.disabled = false;
      refresh();
      current.initial = JSON.stringify(values());
    }, project);
  }

  folder.addEventListener('change', async () => {
    const current = visit;
    const wanted = folder.value;
    if (current.initial && current.initial !== JSON.stringify(values())) {
      folder.value = current.folderID;
      if (!await confirmChange({ action: t('sessionDiscard'), name: folder.selectedOptions[0].label, effect: t('sessionDiscardHelp') })) return;
      folder.value = wanted;
    }
    read(current.project, wanted);
  });
  el('session-add').addEventListener('click', () => add().focus());
  auto.addEventListener('change', refresh);
  form.addEventListener('submit', async event => {
    event.preventDefault();
    const current = visit;
    if (fields.disabled) return;
    const settings = values();
    if ((settings.auto || settings.accounts.some(a => a.enabled)) && JSON.stringify(settings) !== current.initial) {
      if (!await confirmChange({ action: t('sessionAllow'), name: folder.selectedOptions[0].label, effect: t('sessionConsent') })) return;
    }
    if (current !== visit || !dialog.open) return;
    const close = closeAfter(dialog);
    perform(save, async () => {
      await call('SetSessionSettings', current.project, current.folderID, settings);
      if (close()) {
        notice('sessionSaved');
        await reload();
      }
    });
  });
  return (project, selected) => {
    const folders = (project.state.Entry.Project.Folders ?? []).filter(f => f.Path);
    if (!folders.length) return;
    setText(el('session-settings-project'), projectName(project.state.Entry));
    setOptions(folder, folders.map(f => [f.ID, f.Name]));
    folder.value = folders.some(f => f.ID === selected) ? selected : folders[0].ID;
    openDialog(dialog);
    read(project.id, folder.value);
  };
}
