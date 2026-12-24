import { t } from './i18n.js';
import { announce, el, setLabel, setText, updateRows } from './ui.js';

const texts = {
  join: ['joinRequestFrom', 'reviewJoin'], ssh: ['signInRequestFrom', 'sshReview'], deletions: ['deletionsRequest', 'reconnectReview'],
};
const shownElsewhere = 2;
const textOf = ({ Kind, Name, project }) => t(texts[Kind][0], { name: Name, project });

// What people at other PCs ask of this one waits above every page. On Home it
// comes first in the list of everything that needs somebody.
export function createRequests({ openProject, reviewShell, showHome, renderInvitations }) {
  const lists = [el('requests'), el('invitations')];
  const more = el('more-requests');
  more.querySelector('button').addEventListener('click', showHome);

  function setup(row) {
    const { Kind, ProjectID, DeviceID } = row.item;
    const review = row.querySelector('button');
    if (Kind === 'ssh') review.dataset.changes = 'ssh';
    review.addEventListener('click', () => {
      if (Kind === 'ssh') reviewShell(ProjectID, DeviceID, row.item.Name, row.item.project, review);
      else openProject(ProjectID, Kind);
    });
    announce(textOf(row.item));
  }

  function paint(row, item) {
    const { Kind, Name, project } = item;
    const review = row.querySelector('button');
    setText(row.querySelector('p'), textOf(item));
    setText(review, t(texts[Kind][1]));
    setLabel(review, review.textContent, [project, Name].filter(Boolean).join(' · '));
  }

  const rows = () => lists.flatMap((list) => [...list.children]);
  const waiting = () => rows().filter(({ item }) => !item.Ended);

  // Returns how many requests and invitations wait for an answer.
  function render(catalog, items, { home, answering, isAbove }) {
    const names = new Map(items.map((item) => [item.id, item.name]));
    updateRows(lists[0], (catalog.Requests ?? []).map((request) => ({
      id: [request.Kind, request.ProjectID, request.DeviceID].join('/'),
      project: names.get(request.ProjectID) ?? '', ...request,
    })), 'request-row', setup, paint);
    renderInvitations();
    const place = home ? el('home-needs') : el('strip');
    if (lists[0].parentElement !== place) place.prepend(...lists);
    const all = rows();
    // The page that shows a request with its answer does not need it twice, and
    // in a low window all of them would leave no room for the page.
    for (const row of all) row.hidden = row.onPage = answering(row.item);
    const rest = home ? [] : all.filter((row) => !row.hidden).slice(shownElsewhere);
    for (const row of rest) row.hidden = true;
    // On Home they keep their place, and the strip only tells of those that were scrolled away.
    const open = waiting();
    const above = home && open.some(isAbove);
    more.hidden = !rest.length && !above;
    setText(more.querySelector('button'), above ? t('requestsAbove', { count: open.length }) : t('moreRequests', { count: rest.length }));
    return open.length;
  }

  // Whether the strip tells of a request that the page shows by now.
  function isRepeated({ home, answering, isAbove }) {
    if (home) return !more.hidden && !waiting().some(isAbove);
    return rows().some((row) => !row.onPage && answering(row.item));
  }

  return { render, isRepeated };
}
