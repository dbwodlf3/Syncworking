import { call, copyText } from './desktop.js';
import { locale, t, translateError } from './i18n.js';
import { el } from './ui.js';

const activityDialog = el('project-activity-dialog');
const activityStatus = el('project-activity-status');
const activityResults = el('project-activity-results');
const activityCopy = el('copy-project-activity');
let activityReport = [];
let activityRequest = 0;
let activityProject = '';

function contributorDetails({ Name, DeviceID, Files }) {
  const group = document.createElement('details');
  const summary = document.createElement('summary');
  summary.textContent = `${Name || DeviceID.split('-')[0]} · ${t('activityFileCount', { count: Files.length })}`;
  const id = document.createElement('small');
  id.textContent = DeviceID;
  const list = document.createElement('ul');
  for (const file of Files) {
    const item = document.createElement('li');
    item.textContent = `${file.Folder}/${file.Path}`;
    const changed = document.createElement('small');
    changed.textContent = new Date(file.Time).toLocaleString(locale());
    item.append(changed);
    list.append(item);
  }
  group.append(summary, id, list);
  return group;
}

async function loadProjectActivity() {
  const request = ++activityRequest;
  activityCopy.disabled = true;
  activityResults.replaceChildren();
  activityStatus.textContent = t('activityLoading');
  try {
    const report = await call('ProjectActivity', activityProject, Number(el('project-activity-range').value));
    if (request !== activityRequest || !activityDialog.open) return;
    activityReport = report ?? [];
    activityStatus.textContent = activityReport.length ? '' : t('activityEmpty');
    activityCopy.disabled = !activityReport.length;
    activityResults.replaceChildren(...activityReport.map(contributorDetails));
  } catch (error) {
    if (request === activityRequest && activityDialog.open) {
      activityStatus.textContent = translateError(error.message ?? String(error));
    }
  }
}

export function showProjectActivity(id) {
  activityProject = id;
  activityDialog.showModal();
  void loadProjectActivity();
}

el('project-activity-range').addEventListener('change', loadProjectActivity);
el('refresh-project-activity').addEventListener('click', loadProjectActivity);
function activityCSV(report) {
  const rows = [['Device name', 'Device ID', 'Folder', 'File', 'Last detected change']];
  for (const person of report) {
    for (const file of person.Files) {
      rows.push([person.Name, person.DeviceID, file.Folder, file.Path, file.Time]);
    }
  }
  const csvCell = (value) => {
    const safe = /^[\s]*[=+\-@]|^[\t\r\n]/.test(value) ? "'" + value : value;
    return '"' + safe.replaceAll('"', '""') + '"';
  };
  return rows.map((cells) => cells.map(csvCell).join(',')).join('\r\n');
}

activityCopy.addEventListener('click', async () => {
  try {
    await copyText(activityCSV(activityReport));
    activityStatus.textContent = t('activityCopied');
  } catch (error) {
    activityStatus.textContent = translateError(error.message ?? String(error));
  }
});
