import { copyText, errorText } from './desktop.js';
import { createActivityHistory, readHistory } from './activity-history.js';
import { dateFormat, locale, t, translateError } from './i18n.js';
import { projectName, searchTerms, searchText } from './project.js';
import { el, openDialog, setLabel, setMessage, setText, updateRows } from './ui.js';

const columns = ['activityDevice', 'activityDeviceID', 'activityFolder', 'activityFile', 'activityDetected', 'activityVerified'];

function toCSV(people) {
  const rows = [columns.map((key) => t(key))];
  for (const { Name, DeviceID, files } of people) {
    for (const file of files) {
      rows.push([Name, DeviceID, file.Folder, file.Path, file.Time, t(file.AuthorVerified ? 'activityYes' : 'activityUnverified')]);
    }
  }
  // A spreadsheet would run a name that starts like a formula.
  const cell = (value) => `"${(/^\s*[=+\-@]|^[\t\r\n]/.test(value) ? "'" + value : value).replaceAll('"', '""')}"`;
  return rows.map((cells) => cells.map(cell).join(',')).join('\r\n');
}

export function createProjectActivity({ attempt, notice }) {
  const dialog = el('project-activity-dialog');
  const results = el('project-activity-results');
  const devices = el('activity-devices');
  const search = el('project-activity-search');
  const range = el('project-activity-range');
  const copy = el('copy-project-activity');
  const showHistory = createActivityHistory();
  const opened = new Map(); // Which devices the person has opened or closed.
  let project = '';
  let own = ''; // The ID of this PC.
  let report = null;
  let indexing = false;
  let failure = '';
  let request = 0;

  const days = () => Number(range.querySelector(':checked').value);
  const pathOf = ({ Folder, Path }) => `${Folder}/${Path}`;

  function setupFile(row) {
    row.querySelector('button').addEventListener('click', () => showHistory(project, row.item, days()));
  }

  function paintFile(row, { file, dates }) {
    const path = pathOf(file);
    const split = path.lastIndexOf('/');
    const link = row.querySelector('button');
    setText(link, path.slice(split + 1));
    setLabel(link, t('activityHistory'), path);
    setText(row.querySelector('small'), [path.slice(0, split), !file.AuthorVerified && t('activityUnverified')].filter(Boolean).join(' · '));
    const time = row.querySelector('time');
    time.dateTime = file.Time;
    setText(time, dates.format(new Date(file.Time))); // The list can stay open for hours, so "just now" would not hold.
  }

  // The rows of a closed device are added when it is opened.
  function paintFiles(group) {
    const { name, DeviceID, files, dates } = group.item;
    updateRows(group.querySelector('tbody'), group.open ? files.map((file) => ({
      id: `${file.FolderID}/${file.Path}`, name, device: DeviceID, file, dates,
    })) : [], 'activity-file', setupFile, paintFile);
  }

  function setupDevice(group) {
    group.addEventListener('toggle', () => {
      if (!search.value) opened.set(group.item.id, group.open);
      paintFiles(group);
    });
  }

  function paintDevice(group, { name, DeviceID, files, open }) {
    setText(group.querySelector('strong'), DeviceID === own ? `${name} · ${t('thisPC')}` : name);
    setText(group.querySelector('.activity-count'), t('activityFileCount', { count: files.length.toLocaleString(locale()) }));
    setText(group.querySelector('.device-id'), DeviceID);
    group.open = open;
    paintFiles(group);
  }

  // People come here to see what the others did, so this PC is the last.
  function matchingPeople() {
    const terms = searchTerms(search.value, locale());
    return report.map((person) => ({
      ...person, id: person.DeviceID, name: person.Name || person.DeviceID.split('-')[0],
      files: person.Files.filter((file) => terms.every((term) => file.searchable.includes(term))),
    })).filter(({ files }) => files.length)
      .sort((a, b) => (a.id === own) - (b.id === own) || Date.parse(b.files[0].Time) - Date.parse(a.files[0].Time));
  }

  function render() {
    const people = report ? matchingPeople() : [];
    const dates = dateFormat();
    updateRows(devices, people.map((person, index) => ({
      ...person, dates, open: Boolean(search.value) || (opened.get(person.DeviceID) ?? index === 0),
    })), 'activity-device', setupDevice, paintDevice);
    copy.disabled = !people.length;
    let message = '';
    if (failure) message = translateError(failure);
    else if (!report) message = t('activityLoading');
    else if (indexing) message = t('activityIndexing');
    else if (!people.length) message = t(report.length ? 'activityNoMatches' : 'activityEmpty');
    setMessage('project-activity-status', message, Boolean(failure));
  }

  // The last report stays while the next one is read.
  async function load() {
    const latest = ++request;
    const isCurrent = () => latest === request;
    failure = '';
    render();
    devices.setAttribute('aria-busy', 'true');
    try {
      await readHistory('ProjectActivity', [project, days()], isCurrent, ({ Contributors, Indexing }) => {
        indexing = Indexing;
        if (Contributors.length || !indexing) report = Contributors;
        for (const file of report?.flatMap(({ Files }) => Files) ?? []) file.searchable ??= searchText(pathOf(file), locale());
        render();
      });
    } catch (error) {
      if (!isCurrent()) return;
      failure = errorText(error);
      render();
    } finally {
      if (isCurrent()) devices.removeAttribute('aria-busy');
    }
  }

  range.addEventListener('change', () => {
    results.scrollTop = 0;
    load();
  });
  search.addEventListener('input', () => {
    results.scrollTop = 0;
    render();
  });
  el('refresh-project-activity').addEventListener('click', load);
  copy.addEventListener('click', () => attempt(async () => {
    await copyText(toCSV(matchingPeople()));
    notice('activityCopied');
  }));
  dialog.addEventListener('close', () => {
    request++;
    report = null;
    devices.replaceChildren();
  });

  return {
    showHistory,
    open({ Entry: entry, Sync }) {
      own = Sync.deviceId;
      project = entry.ID;
      setText(el('project-activity-project'), projectName(entry));
      opened.clear();
      search.value = '';
      copy.disabled = true;
      openDialog(dialog);
      load();
    },
  };
}
