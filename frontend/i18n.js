import { messages } from './messages.js';
import { appErrors, formattedErrors } from './app-errors.js';

const languages = ['ko', 'en', 'ja', 'zh-Hans'];
const preference = 'ui-language';
let language = languages[0];

try {
  const saved = localStorage.getItem(preference);
  if (languages.includes(saved)) language = saved;
} catch { /* Use Korean when preferences are unavailable. */ }

export function locale() {
  return language;
}

export function t(key, values = {}) {
  const text = messages[key][languages.indexOf(language)];
  return text.replace(/\{(\w+)\}/g, (_, name) => values[name]);
}

export function setLocale(next) {
  if (!languages.includes(next)) return;
  language = next;
  try { localStorage.setItem(preference, language); } catch { /* Keep the selection for this session. */ }
}

export function translatePage() {
  document.documentElement.lang = language;
  for (const node of document.querySelectorAll('[data-i18n]')) {
    node.textContent = t(node.dataset.i18n);
  }
  for (const attribute of ['aria-label', 'title', 'placeholder']) {
    const marker = 'data-i18n-' + attribute;
    for (const node of document.querySelectorAll(`[${marker}]`)) {
      node.setAttribute(attribute, t(node.getAttribute(marker)));
    }
  }
}

export function translateError(message) {
  if (!message || language === 'ko') return message;
  const index = languages.indexOf(language) - 1;
  if (Object.hasOwn(appErrors, message)) return appErrors[message][index];
  for (const [pattern, ...translations] of formattedErrors) {
    if (pattern.test(message)) return message.replace(pattern, translations[index]);
  }
  return message;
}
