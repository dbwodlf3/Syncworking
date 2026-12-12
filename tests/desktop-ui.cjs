// Optional browser smoke test. Route every resource locally and use a fake
// Wails bridge so this never launches a sync engine or opens a user's files.
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');

const runtime = `
  export const Events = { On() {}, Types: { Common: {} } };
  export const Window = { IsMaximised: async () => false };
  export const System = { Environment: async () => ({ OS: 'windows' }) };
  export const Clipboard = {};
  export const Call = { ByName: async (name, ...args) => structuredClone(await window.desktop(name.split('.').pop(), ...args)) };
`;

function fixtures(language) {
  localStorage.setItem('ui-language', language);
  const entry = (ID, Name, SpaceID, folders) => ({
    ID, Role: 'host', SpaceID,
    Project: { Name, Folders: folders.map((name, i) => ({ ID: ID + i, Name: name, Path: '/projects/' + name })) },
  });
  const catalog = {
    Spaces: [{ ID: 'one', Name: 'Design' }, { ID: 'two', Name: 'Studio' }],
    Projects: [
      entry('a', 'Product workspace', 'one', ['Design system', 'Documents']),
      entry('b', 'Illustrations', 'one', ['Artwork']),
      entry('c', 'Material library', 'two', ['Textures', 'Resources']),
      entry('d', 'Reference', 'two', ['Archives']),
    ],
    LocalCleanup: true, Open: ['a', 'b'], Issues: ['c'], Approvals: ['a'],
    FileConflicts: { b: [{ Original: 'draft.md', Copies: ['draft-copy.md'] }] },
  };
  window.catalog = catalog;
  window.changes = [];
  window.desktop = async (method, id) => {
    switch (method) {
      case 'SetTrayLanguage': case 'TakeRemoteInstallSelection': return;
      case 'RestoreStartupProjects': case 'UpdateInfo': return {};
      case 'Nearby': return { Self: {} };
      case 'Projects':
        if (window.catalogFailure) throw new Error('catalog unavailable');
        return catalog;
      case 'ProjectStorage': return '/projects';
      case 'PreviewProjectFolders': return { Directory: '/projects', Paths: {} };
      case 'RevokeGuest': case 'ChangeFolder':
        window.changes.push(method);
        return window.desktop('Status', id);
      case 'OpenProject':
        catalog.Issues = [];
        catalog.Open.push(id);
        return window.desktop('Status', id);
      case 'Status': {
        if (window.delayStatus === id) {
          window.delayStatus = '';
          await new Promise((resolve, reject) => { window.failDelayed = () => reject(new Error('late response')); });
        }
        if (window.statusFailure) throw new Error('status unavailable');
        const Entry = catalog.Projects.find(project => project.ID === id);
        const running = catalog.Open.includes(id);
        const peers = [{ id: 'example', displayName: 'Studio PC', connected: true }, { id: 'other', name: 'Notebook', connected: false }];
        return {
          Entry, Pending: catalog.Approvals.includes(id) ? { Name: 'New PC', DeviceID: 'example', RequiresCode: true } : null,
          Sync: {
            running, error: catalog.Issues.includes(id) ? 'Syncthing 프로세스가 종료됐습니다' : '',
            peers: running ? peers : [], remaining: running ? 2 : 0,
            folders: running ? [{ State: 'syncing', Remaining: 2 }, { State: 'idle' }] : [],
          },
        };
      }
      default: throw new Error('Unexpected desktop call ' + method);
    }
  };
}

async function smoke(browser, language) {
  const page = await browser.newPage({ viewport: { width: 1130, height: 800 } });
  const errors = [];
  page.setDefaultTimeout(5500);
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript(fixtures, language);
  await page.route('**/*', async route => {
    const url = new URL(route.request().url());
    if (url.origin !== 'https://example.test') return route.abort();
    if (url.pathname === '/wails/runtime.js') return route.fulfill({ contentType: 'text/javascript', body: runtime });
    const file = url.pathname === '/' ? 'index.html' : path.basename(url.pathname);
    return route.fulfill({ path: path.join(__dirname, '../frontend', file) });
  });
  const snap = async name => {
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), language + ' ' + name);
    if (process.env.UI_SCREENSHOTS) {
      await page.screenshot({ path: path.join(process.env.UI_SCREENSHOTS, language + '-' + name + '.png') });
    }
  };
  await page.goto('https://example.test/');
  await page.waitForSelector('#home-project-a:enabled');
  await snap('home');
  await page.fill('#home-query', 'design artwork');
  assert.equal(await page.locator('#home-projects > li').count(), 1);
  await page.fill('#home-query', '');
  await page.click('#home-attention');
  assert.equal(await page.locator('#home-projects > li').count(), 3);
  await page.click('#home-conflict-badge-b');
  await page.waitForSelector('#file-conflicts-dialog[open]');
  await page.keyboard.press('Escape');
  await page.click('#home-review-request-a');
  await page.waitForSelector('#pending');
  await page.waitForSelector('#host-approval-code:focus');
  await page.click('#managed-peers button');
  await page.waitForSelector('#sharing-confirm[open]');
  assert.ok(await page.locator('#sharing-confirm .secondary').evaluate(el => el === document.activeElement));
  await page.keyboard.press('Escape');
  await page.click('#managed-folders [data-folder-action="unshare"]');
  await page.click('#sharing-confirm .secondary');
  assert.deepEqual(await page.evaluate(() => window.changes), []);
  await page.click('#managed-folders [data-folder-action="unshare"]');
  await page.click('#sharing-confirm .danger');
  await page.waitForFunction(() => window.changes.length === 1);
  assert.deepEqual(await page.evaluate(() => window.changes), ['ChangeFolder']);
  await page.keyboard.press('Escape');
  await page.waitForSelector('#sync-remaining');
  await snap('project');
  await page.setViewportSize({ width: 635, height: 500 });
  await snap('compact');
  await page.click('#show-welcome');
  await snap('compact-home');
  await page.click('#home-project-c');
  await page.waitForSelector('#project-error');
  await page.waitForSelector('#sync-toggle:enabled');
  await page.click('#sync-toggle');
  await page.waitForSelector('#project-error', { state: 'hidden' });
  await page.waitForSelector('#sync-toggle[data-running]');
  await page.evaluate(() => { window.statusFailure = true; });
  await page.click('#sidebar-project-b');
  await page.waitForSelector('#project-error');
  assert.ok(await page.isHidden('#project-loading'));
  await page.evaluate(() => { window.statusFailure = false; });
  await page.click('#project-error button');
  await page.waitForSelector('#project');
  assert.equal(await page.textContent('#project-name'), 'Illustrations');
  // A late failure from a previous project's poll must never cover the
  // project selected while that request was in flight.
  await page.evaluate(() => { window.delayStatus = 'b'; });
  await page.waitForFunction(() => Boolean(window.failDelayed));
  await page.click('#sidebar-project-d');
  await page.waitForSelector('#project');
  await page.evaluate(() => window.failDelayed());
  assert.equal(await page.textContent('#project-name'), 'Reference');
  assert.ok(await page.isHidden('#project-error'));
  await page.click('#show-welcome');
  await page.evaluate(() => { window.catalogFailure = true; });
  await page.waitForSelector('#catalog-error');
  await page.evaluate(() => {
    window.catalogFailure = false;
    window.catalog.Projects = [];
  });
  await page.click('#catalog-error button');
  await page.waitForSelector('#home-intro');
  await snap('empty');
  await page.click('#show-create');
  await page.click('#create-project');
  await page.waitForSelector('#name-error');
  assert.deepEqual(errors, []);
  await page.close();
}

(async () => {
  const browser = await chromium.launch({ channel: process.env.UI_BROWSER || 'chrome' });
  try {
    await Promise.all(['ko', 'en', 'ja', 'zh-Hans'].map(language => smoke(browser, language)));
    console.log('Desktop UI passed in all four languages.');
  } finally {
    await browser.close();
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
