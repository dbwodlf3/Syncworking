import { Browser, Events } from '/wails/runtime.js';
import { call, errorText } from './desktop.js';
import { locale, sentences, t, translateError } from './i18n.js';
import { confirmChange, el, hasTypedText, setText } from './ui.js';

const progressTexts = { checking: 'checkingUpdate', downloading: 'downloadingUpdate' };

// The app's own updates: a line on every page once one is ready, and the
// details in the settings.
export function createAppUpdates({ perform, report, onChange, hasDraft }) {
  const check = el('check-update');
  const restart = el('restart-update');
  const defer = el('defer-update');
  let info = {};
  let dismissed = '';
  let checked = false;
  let unsaved;
  let reporting;

  // A problem stays put off until the line says something else.
  const announcement = () => [info.Latest, info.RestartAt, info.Error].join('\n');

  function text() {
    const { Latest: version, State: state, Percent: percent, RestartAt: restartAt, Waiting: waiting, Error: error } = info;
    const lines = [translateError(error)];
    if (state === 'ready' && restartAt) {
      const time = new Date(restartAt * 1000).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' });
      lines.unshift(t('updateAutoReady', { version, time }));
    } else if (state === 'ready') {
      lines.unshift(t('updateReady', { version }), waiting && t('update-after-' + waiting));
    } else if (progressTexts[state]) {
      lines.unshift(t(progressTexts[state], { percent }));
    } else if (checked && !error) {
      lines.unshift(t('noNewerUpdate'));
    }
    return sentences(...lines);
  }

  function render() {
    const ready = info.State === 'ready';
    const putOff = info.Error ? dismissed === announcement() : info.Postponed;
    el('update-strip').hidden = !ready || putOff;
    // A restart that comes by itself is closer than any answer to a request.
    el('update-strip').toggleAttribute('data-soon', Boolean(info.RestartAt));
    setText(el('update-text'), text());
    setText(defer, t(info.RestartAt || info.Waiting ? 'deferAutoUpdate' : 'deferUpdate'));
    setText(el('update-current-version'), info.Version && t('currentUpdateVersion', { version: info.Version }));
    setText(el('update-status'), text());
    setText(check, t(ready ? 'restartUpdate' : 'checkUpdate'));
    for (const notes of document.querySelectorAll('[data-update-notes]')) notes.hidden = !info.Notes;
  }

  async function load() {
    info = await call('UpdateInfo');
    render();
    onChange();
  }

  // A restart waits for what someone is writing, unless they closed the window.
  function reportInput() {
    // A restart joins an outstanding report. A failed one must be retried.
    reporting ??= sendInput().finally(() => { reporting = null; });
    return reporting;
  }

  async function sendInput() {
    for (;;) {
      const now = !document.hidden && (hasDraft() || hasTypedText());
      if (now === unsaved) return true;
      try {
        await call('SetUnsavedInput', now);
      } catch (error) {
        report(error);
        return false;
      }
      unsaved = now;
    }
  }

  async function apply() {
    const version = info.Latest;
    if (!await reportInput()) return;
    try {
      await call('ApplyUpdate', version);
    } catch (error) {
      if (error?.cause?.code !== 'work-running') throw error;
      const change = { action: t('restartAnyway'), name: version, effect: translateError(errorText(error)), danger: true };
      if (await confirmChange(change)) await call('ApplyUpdateAnyway', version);
    }
  }

  restart.addEventListener('click', () => perform(restart, apply));
  check.addEventListener('click', () => perform(check, async () => {
    if (info.State === 'ready') return apply();
    await call('CheckUpdate');
    checked = true;
    return load();
  }));
  defer.addEventListener('click', () => perform(defer, async () => {
    await call('DeferUpdate', info.Latest);
    await load();
    dismissed = announcement();
    render();
  }));
  for (const notes of document.querySelectorAll('[data-update-notes]')) {
    notes.addEventListener('click', () => Browser.OpenURL(info.Notes).catch(report));
  }
  Events.On('update-changed', () => load().catch(report));
  document.addEventListener('input', reportInput);
  document.addEventListener('visibilitychange', reportInput);
  load().catch(report);

  return { render, reportInput, supported: () => Boolean(info.Supported) };
}
