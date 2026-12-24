import { locale, t } from './i18n.js';
import { searchTerms, searchText } from './project.js';
import { el, openDialog, setCurrent, setLabel, setText, topDialog } from './ui.js';

// The frame around the pages: the sidebar and the settings.
export function createWorkspace({ getView, navigate, onSettingsChange, isSupported }) {
  const shell = document.querySelector('.app-shell');
  const page = el('settings-page');
  const projects = el('workspace-sidebar');
  const query = el('settings-query');
  const sections = [...document.querySelectorAll('.settings-nav button')].map((control) => ({
    control, section: el(control.getAttribute('aria-controls')),
  }));
  let category = sections[0].section.id;
  let previousFocus;
  let scrolled = 0;

  function renderSettings() {
    const terms = searchTerms(query.value, locale());
    let found = false;
    for (const { control, section } of sections) {
      const open = !terms.length && section.id === category;
      setCurrent(control, open);
      let matching = false;
      for (const row of section.querySelectorAll('.settings-row')) {
        const labels = [...row.querySelectorAll('[data-i18n], option')].map((node) => node.textContent);
        const text = searchText([control.textContent, ...labels].join(' '), locale());
        row.hidden = !isSupported(row) || !terms.every((term) => text.includes(term));
        matching ||= !row.hidden;
      }
      section.hidden = terms.length ? !matching : !open;
      found ||= !section.hidden;
    }
    setText(el('settings-empty'), found ? '' : t('noSettingsResults'));
  }

  function show(settings) {
    const main = el('main');
    if (settings) scrolled = main.scrollTop;
    main.hidden = projects.hidden = settings;
    page.hidden = el('settings-sidebar').hidden = !settings;
    onSettingsChange();
    if (!settings) main.scrollTop = scrolled;
  }

  function openSettings(next = category) {
    category = next;
    query.value = '';
    if (page.hidden) {
      previousFocus = document.activeElement;
      show(true);
    }
    render();
    page.scrollTop = 0;
    el('close-settings').focus();
  }

  function closeSettings(restoreFocus = true) {
    if (page.hidden) return;
    show(false);
    render();
    if (!restoreFocus) return;
    if (previousFocus?.isConnected && previousFocus !== document.body) previousFocus.focus({ preventScroll: true });
    else el('show-settings').focus();
  }

  el('show-settings').addEventListener('click', () => openSettings());
  el('close-settings').addEventListener('click', () => closeSettings());
  el('show-help').addEventListener('click', () => openDialog(el('help-dialog')));
  query.addEventListener('input', () => {
    renderSettings();
    page.scrollTop = 0;
  });
  for (const { control, section } of sections) {
    control.addEventListener('click', () => {
      category = section.id;
      query.value = '';
      renderSettings();
      page.scrollTop = 0;
    });
  }
  for (const control of document.querySelectorAll('[data-panel]')) {
    control.addEventListener('click', () => navigate(control.dataset.panel));
  }

  const toggle = el('toggle-sidebar');
  // A small window folds the sidebar until somebody unfolds it there.
  const small = matchMedia('(max-width: 700px)');
  let unfolded = false;
  let collapsed = false;
  try { collapsed = localStorage.getItem('sidebar-collapsed') === 'true'; } catch { /* Use the default. */ }

  const isFolded = () => small.matches ? !unfolded : collapsed;

  function toggleSidebar() {
    if (small.matches) unfolded = !unfolded;
    else collapsed = !collapsed;
    shell.classList.add('sidebar-animated');
    renderSidebar();
    try { localStorage.setItem('sidebar-collapsed', String(collapsed)); } catch { /* Keep it for this session. */ }
  }

  function renderSidebar() {
    const folded = isFolded();
    if (folded && projects.contains(document.activeElement)) toggle.focus();
    shell.classList.toggle('sidebar-collapsed', folded);
    projects.inert = folded;
    toggle.setAttribute('aria-expanded', String(!folded));
    setLabel(toggle, `${t(folded ? 'expandSidebar' : 'collapseSidebar')} (Ctrl+B)`);
  }

  // From the sidebar to the page and back, past everything that lies between.
  function switchArea() {
    const sidebar = shell.querySelector('.sidebar');
    const area = !sidebar.contains(document.activeElement) ? sidebar : page.hidden ? el('main') : page;
    const controls = [...area.querySelectorAll('button, input, select, summary')]
      .filter((control) => control.checkVisibility() && !control.disabled && !control.closest('[inert]'));
    (controls.find((control) => control.ariaCurrent) ?? controls[0])?.focus();
  }

  toggle.addEventListener('click', toggleSidebar);
  small.addEventListener('change', () => {
    unfolded = false;
    renderSidebar();
  });
  document.addEventListener('keydown', (event) => {
    if (event.defaultPrevented || event.isComposing || event.repeat || topDialog()) return;
    if (!page.hidden && event.key === 'Escape') {
      event.preventDefault();
      // The first Escape clears a search, as in the search field itself.
      if (query.value) {
        query.value = '';
        renderSettings();
      } else closeSettings();
    } else if (event.ctrlKey && !event.altKey && !event.metaKey && !event.shiftKey && event.key.toLowerCase() === 'b') {
      event.preventDefault();
      toggleSidebar();
    } else if (event.key === 'F6') {
      event.preventDefault();
      switchArea();
    }
  });

  function render() {
    for (const control of document.querySelectorAll('.nav-item[data-panel]')) {
      setCurrent(control, page.hidden && control.dataset.panel === getView());
    }
    setCurrent(el('show-settings'), !page.hidden);
    renderSidebar();
    renderSettings();
  }

  return {
    openSettings, closeSettings, render,
    // Another page has taken the place of the one behind the settings.
    resetPage() {
      previousFocus = null;
      scrolled = 0;
    },
    get settingsOpen() { return !page.hidden; },
  };
}
