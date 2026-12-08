import { paintMaximise } from './desktop.js';
import { locale, t } from './i18n.js';
import { el } from './ui.js';
import { createAppUpdates } from './updates.js';

export function createWorkspace({ getView, canOpenPeerDesktop, canOpenPeerShell, navigate, onSettingsChange, refreshControls, showError }) {
  const workspaceShell = el('workspace-shell');
  const settingsDockButton = el('show-settings');
  const settingsPage = el('settings-page');
  const settingsMain = settingsPage.querySelector('.settings-main');
  const settingsQuery = el('settings-query');
  const settingsNav = [...settingsPage.querySelectorAll('.settings-nav button')];
  const settingsSections = settingsNav.map((button) => ({
    button,
    section: el(button.getAttribute('aria-controls')),
  }));
  let settingsCategory = settingsSections[0].section.id;
  let workspaceScroll = 0;
  let workspaceFocus;
  const updateSettings = el('app-update-settings');
  const updates = createAppUpdates({ onSupportChange: paintSettings, refreshControls, showError });

  function paintDock() {
    const view = getView();
    const settingsOpen = !settingsPage.hidden;
    if (settingsOpen) settingsDockButton.setAttribute('aria-current', 'page');
    else settingsDockButton.removeAttribute('aria-current');
    for (const control of document.querySelectorAll('.dock-button[data-panel]')) {
      if (!settingsOpen && control.dataset.panel === view) control.setAttribute('aria-current', 'page');
      else control.removeAttribute('aria-current');
    }
  }

  function normalizeSettingText(text) {
    return text.normalize('NFKC').toLocaleLowerCase(locale());
  }

  function paintSettings() {
    const query = normalizeSettingText(settingsQuery.value).trim();
    const terms = query ? query.split(/\s+/) : [];
    let hasMatches = false;
    for (const { button, section } of settingsSections) {
      const selected = !query && section.id === settingsCategory;
      if (selected) button.setAttribute('aria-current', 'page');
      else button.removeAttribute('aria-current');
      let sectionMatches = false;
      for (const row of section.querySelectorAll('.settings-row')) {
        const labels = [...row.querySelectorAll('[data-i18n], option')].map((node) => node.textContent);
        const text = normalizeSettingText([button.textContent.trim(), ...labels].join(' '));
        const supported = (!row.dataset.screenTool || canOpenPeerDesktop()) && (!row.hasAttribute('data-ssh-server') || canOpenPeerShell()) && (row !== updateSettings || updates.supported);
        const matches = supported && terms.every((term) => text.includes(term));
        row.hidden = !matches;
        sectionMatches ||= matches;
      }
      section.hidden = query ? !sectionMatches : !selected;
      hasMatches ||= sectionMatches;
    }
    el('clear-settings-query').hidden = !settingsQuery.value;
    const empty = el('settings-empty');
    empty.hidden = hasMatches;
    empty.textContent = hasMatches ? '' : t('noSettingsResults');
  }

  function openSettings(category = settingsCategory) {
    if (!settingsPage.hidden) return;
    settingsCategory = category;
    settingsQuery.value = '';
    workspaceScroll = window.scrollY;
    workspaceFocus = workspaceShell.contains(document.activeElement) ? document.activeElement : settingsDockButton;
    workspaceShell.hidden = true;
    settingsPage.hidden = false;
    paintDock();
    paintSettings();
    onSettingsChange();
    settingsMain.scrollTop = 0;
    el('close-settings').focus();
  }

  function closeSettings(restoreWorkspace = true) {
    if (settingsPage.hidden) return;
    settingsPage.hidden = true;
    workspaceShell.hidden = false;
    paintDock();
    onSettingsChange();
    if (!restoreWorkspace) return;
    workspaceFocus.focus({ preventScroll: true });
    window.scrollTo(0, workspaceScroll);
  }

  el('show-help').addEventListener('click', () => el('help-dialog').showModal());
  settingsDockButton.addEventListener('click', () => openSettings());
  el('close-settings').addEventListener('click', () => closeSettings());
  settingsQuery.addEventListener('input', () => {
    paintSettings();
    settingsMain.scrollTop = 0;
  });
  el('clear-settings-query').addEventListener('click', () => {
    settingsQuery.value = '';
    paintSettings();
    settingsQuery.focus();
  });
  for (const { button, section } of settingsSections) {
    button.addEventListener('click', () => {
      settingsCategory = section.id;
      settingsQuery.value = '';
      paintSettings();
      settingsMain.scrollTop = 0;
    });
  }

  for (const control of document.querySelectorAll('[data-panel]')) {
    control.addEventListener('click', () => {
      const panel = control.dataset.panel;
      closeSettings(false);
      navigate(panel);
      if (panel === 'create') el('name').focus();
      if (panel === 'join') el('code').focus();
    });
  }

  const workspaceSidebar = el('workspace-sidebar');
  const sidebarToggle = el('toggle-sidebar');
  let sidebarCollapsed = false;
  try { sidebarCollapsed = localStorage.getItem('sidebar-collapsed') === 'true'; } catch { /* Use the default. */ }

  function paintSidebar() {
    workspaceShell.classList.toggle('sidebar-collapsed', sidebarCollapsed);
    workspaceSidebar.inert = sidebarCollapsed;
    sidebarToggle.setAttribute('aria-expanded', String(!sidebarCollapsed));
    const label = t(sidebarCollapsed ? 'expandSidebar' : 'collapseSidebar');
    sidebarToggle.setAttribute('aria-label', label);
    sidebarToggle.title = label + ' (Ctrl+B)';
  }

  function toggleSidebar() {
    if (!settingsPage.hidden) {
      closeSettings(false);
      sidebarToggle.focus({ preventScroll: true });
    }
    workspaceShell.classList.add('sidebar-animated');
    sidebarCollapsed = !sidebarCollapsed;
    if (sidebarCollapsed && workspaceSidebar.contains(document.activeElement)) sidebarToggle.focus();
    paintSidebar();
    try { localStorage.setItem('sidebar-collapsed', String(sidebarCollapsed)); } catch { /* Keep this session's choice. */ }
  }

  sidebarToggle.addEventListener('click', toggleSidebar);
  document.addEventListener('keydown', (event) => {
    if (event.defaultPrevented || event.isComposing) return;
    if (!settingsPage.hidden) {
      if (document.querySelector('dialog[open]')) return;
      if (event.key === 'Escape' && !event.repeat) {
        event.preventDefault();
        if (settingsQuery.value && document.activeElement === settingsQuery) {
          el('clear-settings-query').click();
        } else {
          closeSettings();
        }
        return;
      }
    }
    if (!event.ctrlKey || event.altKey ||
        event.metaKey || event.shiftKey || event.key.toLowerCase() !== 'b') return;
    event.preventDefault();
    if (!event.repeat) toggleSidebar();
  });

  return {
    openSettings,
    closeSettings,
    paintDock,
    paintSettings,
    get settingsOpen() { return !settingsPage.hidden; },
    updateControls: updates.updateControls,
    render() {
      updates.render();
      paintSettings();
      paintMaximise();
      paintSidebar();
    },
  };
}
