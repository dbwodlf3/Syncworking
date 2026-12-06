import { call, copyText } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { projectName } from './project-list.js';
import { showActivityHistory } from './activity-history.js';
import { el, setMessage } from './ui.js';

const activityDialog = el('project-activity-dialog');
const activityResults = el('project-activity-results');
const devices = el('activity-devices');
const search = el('project-activity-search');
const range = el('project-activity-range');
const activityCopy = el('copy-project-activity');
const expanded = new Map();
const fileRows = new WeakMap();
let activityReport = null;
let visibleReport = [];
let activityRequest = 0;
let activityProject = '';

function fileRow(file, name, device, dates) {
  let row = fileRows.get(file);
  if (row) return row;
  row = el('activity-file').content.firstElementChild.cloneNode(true);
  const path = file.Folder + '/' + file.Path;
  const split = path.lastIndexOf('/');
  const link = row.querySelector('button');
  link.textContent = path.slice(split + 1);
  link.title = t('activityHistory') + ' · ' + path;
  link.addEventListener('click', () => showActivityHistory(activityProject, name, device, file, Number(range.querySelector(':checked').value)));
  row.querySelector('small').textContent = [path.slice(0, split), file.AuthorVerified ? '' : t('activityUnverified')].filter(Boolean).join(' · ');
  const time = row.querySelector('time');
  time.dateTime = file.Time;
  time.textContent = dates.format(new Date(file.Time));
  fileRows.set(file, row);
  return row;
}

function contributorDetails({ Name, DeviceID, Files }, dates, open, searching) {
  const group = el('activity-device').content.firstElementChild.cloneNode(true);
  group.open = open;
  group.querySelector('strong').textContent = Name || DeviceID.split('-')[0];
  group.querySelector('.activity-count').textContent = t('activityFileCount', { count: Files.length.toLocaleString(locale()) });
  group.querySelector('.activity-device-id summary').textContent = t('activityDeviceID');
  group.querySelector('code').textContent = DeviceID;
  const headings = group.querySelectorAll('th');
  headings[0].textContent = t('activityFile');
  headings[1].textContent = t('activityDetected');
  const body = group.querySelector('tbody');
  const fill = () => {
    const rows = document.createDocumentFragment();
    for (const file of Files) rows.append(fileRow(file, Name, DeviceID, dates));
    body.append(rows);
  };
  if (open) fill();
  group.addEventListener('toggle', () => {
    if (!group.isConnected) return;
    if (group.open && !body.childElementCount) fill();
    if (!searching) expanded.set(DeviceID, group.open);
  });
  return group;
}

function showStatus(message, error = false) {
  el('project-activity-status').dataset.error = error;
  setMessage('project-activity-status', message);
}

function renderActivity() {
  if (!activityReport) return;
  const query = search.value.trim().toLocaleLowerCase(locale());
  visibleReport = [];
  const rows = document.createDocumentFragment();
  const dates = new Intl.DateTimeFormat(locale(), { dateStyle: 'medium', timeStyle: 'medium' });
  for (const person of activityReport) {
    const files = query ? person.Files.filter(file => file.searchPath.includes(query)) : person.Files;
    if (!files.length) continue;
    const open = query !== '' || (expanded.get(person.DeviceID) ?? visibleReport.length === 0);
    const match = { ...person, Files: files };
    rows.append(contributorDetails(match, dates, open, Boolean(query)));
    visibleReport.push(match);
  }
  devices.replaceChildren(rows);
  activityCopy.disabled = !visibleReport.length;
  showStatus(visibleReport.length ? '' : t(activityReport.length ? 'activityNoMatches' : 'activityEmpty'));
}

async function loadProjectActivity() {
  const request = ++activityRequest;
  const previousScroll = activityResults.scrollTop;
  activityReport = null;
  visibleReport = [];
  activityCopy.disabled = true;
  devices.replaceChildren();
  devices.setAttribute('aria-busy', 'true');
  showStatus(t('activityLoading'));
  try {
    const report = await call('ProjectActivity', activityProject, Number(range.querySelector(':checked').value));
    if (request !== activityRequest || !activityDialog.open) return;
    activityReport = report ?? [];
    const language = locale();
    for (const person of activityReport) {
      for (const file of person.Files) {
        file.searchPath = (file.Folder + '/' + file.Path).toLocaleLowerCase(language);
      }
    }
    renderActivity();
    activityResults.scrollTop = previousScroll;
  } catch (error) {
    if (request === activityRequest && activityDialog.open) {
      showStatus(translateError(error.message ?? String(error)), true);
    }
  } finally {
    if (request === activityRequest) devices.removeAttribute('aria-busy');
  }
}

export function showProjectActivity(entry) {
  if (!entry) return;
  activityProject = entry.ID;
  el('project-activity-project').textContent = projectName(entry);
  expanded.clear();
  search.value = '';
  activityDialog.showModal();
  activityResults.scrollTop = 0;
  void loadProjectActivity();
}

range.addEventListener('change', () => {
  activityResults.scrollTop = 0;
  void loadProjectActivity();
});
search.addEventListener('input', () => {
  renderActivity();
  activityResults.scrollTop = 0;
});
el('refresh-project-activity').addEventListener('click', loadProjectActivity);
activityDialog.addEventListener('close', () => {
  if (activityDialog.open) return;
  activityRequest++;
  activityReport = null;
  visibleReport = [];
  devices.replaceChildren();
});

function activityCSV(report) {
  const rows = [['Device name', 'Device ID', 'Folder', 'File', 'Last detected change', 'Device signature verified']];
  for (const person of report) {
    for (const file of person.Files) {
      rows.push([person.Name, person.DeviceID, file.Folder, file.Path, file.Time, file.AuthorVerified ? 'true' : 'false']);
    }
  }
  const csvCell = (value) => {
    const safe = /^[\s]*[=+\-@]|^[\t\r\n]/.test(value) ? "'" + value : value;
    return '"' + safe.replaceAll('"', '""') + '"';
  };
  return rows.map((cells) => cells.map(csvCell).join(',')).join('\r\n');
}

activityCopy.addEventListener('click', async () => {
  const report = visibleReport;
  if (!report.length) return;
  try {
    await copyText(activityCSV(report));
    if (report === visibleReport) showStatus(t('activityCopied'));
  } catch (error) {
    if (report === visibleReport) showStatus(translateError(error.message ?? String(error)), true);
  }
});
