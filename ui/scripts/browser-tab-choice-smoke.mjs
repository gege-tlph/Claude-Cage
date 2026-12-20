// The page chosen last stays in front when browser states sent before the
// choice arrive after it, by event and by poll. The order of states and
// answers is the script's, so nothing here depends on the machine's speed.
import assert from 'node:assert/strict';
import { createWorkbench } from './workbench-fixture.mjs';

const tabs = ['First', 'Second', 'Third'].map((title, i) => ({ id: 'web-' + (i + 1), kind: 'web', title, url: 'http://localhost:3000/' + title.toLowerCase() }));
const [first, second, third] = tabs;
// The browser's side: its pages, the page it shows, and what it was asked.
const browser = { tabs: [...tabs], active: third.id, asked: [], refuse: false, hold: null };
const checks = [];
let workbench;
try {
  workbench = await createWorkbench({
    beforeNavigate: page => page.addInitScript(() => {
      const Native = window.EventSource;
      window.browserStreams = new Set();
      window.EventSource = class {
        constructor(url) {
          if (!String(url).includes('/browser/events')) return new Native(url);
          window.browserStreams.add(this);
          setTimeout(() => (window.browserStreamsDown ? this.onerror?.() : this.onopen?.()), 0);
        }
        addEventListener() {}
        close() { window.browserStreams.delete(this); }
      };
    }),
    browserRequest: async (route, path, body) => {
      let result = { ok: true };
      if (path === '/browser/tabs') {
        result = { tabs: browser.tabs, active: browser.active, split: null };
        const held = browser.hold;
        if (held) { held.read(); await held.released; }
      } else if (path === '/browser/activate') {
        browser.asked.push(body.id);
        if (browser.refuse) return route.fulfill({ status: 409, contentType: 'text/plain; charset=utf-8', body: 'Tab no longer exists' });
        browser.active = body.id;
      } else if (path === '/browser/new') {
        result = { id: 'web-8', kind: 'web', title: 'Opened', url: 'http://localhost:3000/opened' };
        browser.tabs.push(result); browser.active = result.id;
      } else if (path === '/browser/close') {
        browser.tabs = browser.tabs.filter(tab => tab.id !== body.id);
        if (body.next) browser.active = body.next;
      }
      return route.fulfill({ json: result });
    },
  });
  const { page, errors } = workbench;
  page.setDefaultTimeout(10000);
  const tab = name => page.getByRole('tab', { name, exact: true });
  const shown = () => page.locator('[role=tab][aria-selected=true]').getAttribute('aria-label');
  const asked = id => workbenchWait(() => browser.asked.at(-1) === id, 'activate ' + id);
  const workbenchWait = async (ready, what) => {
    for (let i = 0; i < 100; i++) { if (await ready()) return; await page.waitForTimeout(50); }
    throw new Error('Timed out: ' + what);
  };
  // Sends one browser state and returns the page shown once it was handled.
  const state = async (active, more = {}) => {
    await page.evaluate(async data => {
      for (const stream of window.browserStreams) stream.onmessage?.({ data });
      await new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)));
    }, JSON.stringify({ tabs: browser.tabs, active, split: null, focus: false, ...more }));
    return shown();
  };
  const reset = async () => {
    Object.assign(browser, { tabs: [...tabs], active: third.id, refuse: false, hold: null });
    assert.equal(await state(third.id, { focus: true }), 'Third');
    await page.waitForTimeout(50);
    browser.asked.length = 0;
  };
  const closeShownThenChooseFirst = async () => {
    await page.getByRole('button', { name: '关闭 Third', exact: true }).click();
    await tab('Second').and(page.locator('[aria-selected=true]')).waitFor();
    await tab('First').click();
  };

  await page.getByRole('button', { name: '启动环境', exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await page.getByRole('button', { name: '打开浏览器', exact: true }).click();
  await tab('Third').waitFor();

  await reset();
  await closeShownThenChooseFirst();
  await asked(first.id);
  for (let i = 0; i < 3; i++) assert.equal(await state(second.id), 'First', 'a late state of the neighbour');
  assert.equal(await state(first.id), 'First');
  checks.push('late events of the neighbour leave the chosen page in front');

  assert.equal(await state(second.id), 'Second');
  checks.push('once confirmed, the page the browser shows is followed');

  await reset();
  await closeShownThenChooseFirst();
  await asked(first.id);
  const popup = { id: 'web-9', kind: 'web', title: 'Popup', url: 'http://localhost:3000/popup' };
  browser.tabs.push(popup); browser.active = popup.id;
  assert.equal(await state(popup.id, { focus: true }), 'Popup');
  checks.push('a page that opens meanwhile still comes to the front');

  await reset();
  browser.refuse = true;
  await page.route('**/browser/activate', async route => { await page.waitForTimeout(400); await route.fallback(); });
  await tab('First').click();
  assert.equal(await state(second.id), 'First');
  await tab('Second').and(page.locator('[aria-selected=true]')).waitFor();
  await page.unroute('**/browser/activate');
  checks.push('a refused choice goes back to the page the browser named');

  await reset();
  await page.getByRole('button', { name: '新建网页', exact: true }).click();
  await tab('新标签页').and(page.locator('[aria-selected=true]')).waitFor();
  assert.equal(await state(third.id), 'Opened', 'a late state of the page before');
  assert.equal(await state('web-8', { focus: true }), 'Opened');
  assert.equal(await state(third.id), 'Third');
  checks.push('late events leave a page opened here in front');

  // Without the event stream the page list is polled: one read before the
  // choice and answered after it.
  await reset();
  await page.evaluate(() => { window.browserStreamsDown = true; for (const stream of window.browserStreams) stream.onerror?.(); });
  await page.getByRole('button', { name: '关闭 Third', exact: true }).click();
  let release, read;
  const reading = new Promise(done => { read = done; });
  browser.hold = { read, released: new Promise(done => { release = done; }) };
  await reading;
  await tab('First').click();
  await asked(first.id);
  browser.hold = null;
  release();
  for (let i = 0; i < 12; i++) { await page.waitForTimeout(50); assert.equal(await shown(), 'First', 'a late page list'); }
  checks.push('a page list read before the choice leaves the chosen page in front');

  assert.deepEqual(errors.filter(error => !/409/.test(error)), []);
  console.log(JSON.stringify({ ok: true, checks }, null, 2));
} finally {
  await workbench?.browser.close();
}
