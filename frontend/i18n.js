import { messages } from './messages.js';
import { appErrors, formattedErrors } from './app-errors.js';

const languages = ['ko', 'en', 'ja', 'zh-Hans'];
const preference = 'ui-language';
let language = systemLanguage();
const formats = new Map();

try {
  const saved = localStorage.getItem(preference);
  if (languages.includes(saved)) language = saved;
} catch { /* Keep the system language when preferences are unavailable. */ }

function systemLanguage() {
  for (const tag of navigator.languages) {
    const match = languages.find((known) => known.split('-')[0] === tag.split('-')[0].toLowerCase());
    if (match) return match;
  }
  return 'en';
}

export function locale() {
  return language;
}

// Reuse the small set of locale formatters while painting lists of files.
function format(key, create) {
  if (!formats.has(key)) formats.set(key, create());
  return formats.get(key);
}

// Only the versions of one file need seconds to be told apart.
export function dateFormat(timeStyle = 'short') {
  return format(timeStyle, () => new Intl.DateTimeFormat(language, { dateStyle: 'medium', timeStyle }));
}

export function clock(seconds) {
  return format('clock', () => new Intl.DateTimeFormat(language, { hour: '2-digit', minute: '2-digit' })).format(seconds * 1000);
}

const midnight = (time) => new Date(time).setHours(0, 0, 0, 0);

// How long ago something happened, which a person can weigh at a glance. After a
// week the date says more. The clock of another PC can be a little ahead. Days
// follow the calendar, because "yesterday" does.
export function timeAgo(value, now = Date.now()) {
  const seconds = Math.round((now - Date.parse(value)) / 1000);
  if (seconds < -120 || seconds >= 7 * 86400) return format('date', () => new Intl.DateTimeFormat(language, { dateStyle: 'medium' })).format(new Date(value));
  if (seconds < 60) return t('justNow');
  const ago = format('relative', () => new Intl.RelativeTimeFormat(language, { numeric: 'auto' }));
  if (seconds < 3600) return ago.format(-Math.floor(seconds / 60), 'minute');
  if (seconds < 86400) return ago.format(-Math.floor(seconds / 3600), 'hour');
  return ago.format(Math.round((midnight(value) - midnight(now)) / 86400000), 'day');
}

export function fileSize(bytes) {
  const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte'];
  const step = Math.min(Math.floor(Math.log2(Math.max(bytes, 1)) / 10), units.length - 1);
  const unit = units[step];
  return format(unit, () => new Intl.NumberFormat(language, { style: 'unit', unit, unitDisplay: 'narrow', maximumFractionDigits: 1 })).format(bytes / 1024 ** step);
}

export function t(key, values = {}) {
  const text = messages[key][languages.indexOf(language)];
  return text.replace(/\{(\w+)\}/g, (_, name) => values[name] ?? '');
}

// Japanese and Chinese set no space between sentences.
export const sentences = (...texts) => texts.filter(Boolean).join(['ko', 'en'].includes(language) ? ' ' : '');

// Codes come from other PCs too, and a newer version may know more of them.
export const translates = (key) => Object.hasOwn(messages, key);

export function setLocale(next) {
  if (!languages.includes(next)) return;
  formats.clear();
  language = next;
  try { localStorage.setItem(preference, language); } catch { /* Keep the selection for this session. */ }
}

export function translatePage() {
  document.documentElement.lang = language;
  translate(document);
}

export function translate(root) {
  for (const node of root.querySelectorAll('[data-i18n]')) {
    node.textContent = t(node.dataset.i18n);
  }
  for (const attribute of ['aria-label', 'title', 'placeholder']) {
    const marker = 'data-i18n-' + attribute;
    for (const node of root.querySelectorAll(`[${marker}]`)) {
      node.setAttribute(attribute, t(node.getAttribute(marker)));
    }
  }
}

// Several failures of one action arrive as one message with a line for each.
export function translateError(message) {
  if (!message || language === 'ko') return message;
  return message.split('\n').map(translateLine).join('\n');
}

function translateLine(message) {
  const index = languages.indexOf(language) - 1;
  if (Object.hasOwn(appErrors, message)) return appErrors[message][index];
  for (const [pattern, ...translations] of formattedErrors) {
    if (pattern.test(message)) return message.replace(pattern, translations[index]);
  }
  return message;
}
