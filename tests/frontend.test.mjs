import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import { messages } from '../frontend/messages.js';
import { filterProjects, projectItems, syncSummary } from '../frontend/project.js';

const catalog = {
  Spaces: [{ ID: 'one', Name: 'Design' }, { ID: 'two', Name: 'Studio' }],
  Projects: [
    { ID: 'a', SpaceID: 'one', Project: { Name: 'Example', Folders: [{ Name: 'Assets' }] } },
    { ID: 'b', SpaceID: 'one', LocalName: '샘플', Project: { Name: 'Original' } },
    { ID: 'c', SpaceID: 'two', Project: { DisplayName: 'Display', Name: 'Another' } },
  ],
  Open: ['a'], Waiting: ['b', 'd'], WaitingSpaces: { d: 'two' },
  Approvals: ['a'], Issues: ['c'], FileConflicts: { b: [{}, {}] },
};

test('home and sidebar agree on registered, rejoining and pending projects', () => {
  const items = projectItems(catalog, 'Pending');
  assert.deepEqual(items.map(i => [i.name, i.space, i.status]), [
    ['Example', 'Design', 'running'], ['샘플', 'Design', 'waitingApproval'],
    ['Display', 'Studio', 'stopped'], ['Pending', 'Studio', 'waitingApproval'],
  ]);
  assert.equal(items[1].conflicts, 2);
  assert.deepEqual(projectItems({ Open: null, Projects: null, Waiting: null }, 'Pending'), []);
});

test('search combines normalized words across folders, names and spaces', () => {
  const items = projectItems(catalog, 'Pending');
  const ids = (query, attention = false) => filterProjects(items, query, attention, 'ko').map(item => item.id);
  assert.deepEqual(ids(' ＡＳＳＥＴＳ  example  Design'), ['a']);
  assert.deepEqual(ids('샘플'.normalize('NFD')), ['b']);
  assert.deepEqual(ids('original'), []);
  assert.deepEqual(ids('studio'), ['c', 'd']);
  assert.deepEqual(ids('studio', true), ['c']);
  assert.deepEqual(ids('  '), ['a', 'b', 'c', 'd']);
  assert.deepEqual(ids('', true), ['a', 'b', 'c']);
});

test('sync state gives errors priority and does not claim a disconnected PC is up to date', () => {
  const summary = (...states) => syncSummary({ running: true, folders: states.map(State => ({ State })) });
  assert.equal(summary('idle'), 'syncRunning');
  assert.equal(summary('scanning'), 'scanning');
  assert.equal(summary('scanning', 'syncing'), 'syncing');
  assert.equal(summary('syncing', 'error'), 'folderError');
  assert.equal(syncSummary({ running: false, folders: [{ State: 'error' }] }), 'syncStopped');
});

test('all interface messages have four translations and matching placeholders', () => {
  const placeholders = value => (value.match(/\{\w+\}/g) || []).sort();
  for (const [key, translations] of Object.entries(messages)) {
    assert.equal(translations.length, 4, key);
    for (const text of translations) {
      assert.ok(text.trim(), key);
      assert.deepEqual(placeholders(text), placeholders(translations[0]), key);
    }
  }
});

test('HTML references valid messages and unique control IDs', async () => {
  const html = await readFile(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const ids = new Set();
  for (const [, id] of html.matchAll(/\sid="([^"]+)"/g)) {
    assert.ok(!ids.has(id), id);
    ids.add(id);
  }
  for (const [, key] of html.matchAll(/\sdata-i18n(?:-[\w-]+)?="([^"]+)"/g)) {
    assert.ok(Object.hasOwn(messages, key), key);
  }
  for (const [, ref] of html.matchAll(/\s(?:aria-controls|aria-labelledby|aria-describedby|for|form)="([^"]+)"/g)) {
    for (const id of ref.split(' ')) assert.ok(ids.has(id), id);
  }
});
