// The Windows shell's window at 150% is 1993 device pixels wide and its page
// one more: the workbench keeps inside the window, with the SSH host list
// open and a remote host's bar above it as well as without them. The list is a
// page of the sidebar: it takes the sidebar's place and width, also a dragged
// one, and moves nothing beside it.
import assert from 'node:assert/strict';
import { createWorkbench } from './workbench-fixture.mjs';

const shots = process.env.CAGE_SHOTS;
const shell = { width: 1993, height: 1306 }, scale = 1.5;
const remoteHost = { mode: 'remote', host_id: 'fixture', host_name: 'Fixture', connection_id: 'remote', client_platform: 'windows',
  server_platform: 'linux', connection: { state: 'connected' } };

// fitted: the shell has named its window, so the page is fitted to it.
async function run(name, { fitted, clientContext }) {
  const { browser, page, errors } = await createWorkbench({
    viewport: { width: 1329, height: 871 }, deviceScaleFactor: scale, ...(clientContext && { clientContext }),
    beforeNavigate: fitted ? page => page.addInitScript(size => { window.cageHostViewport = size; }, shell) : undefined,
  });
  try {
    page.setDefaultTimeout(10000);
    await page.getByRole('button', { name: '启动环境', exact: true }).click();
    await page.locator('.welcome[data-environment="ready"]').waitFor();
    const edge = await page.evaluate(() => {
      const size = side => parseFloat(document.documentElement.style.getPropertyValue(`--host-visible-${side}`));
      return { right: size('width') || innerWidth, bottom: size('height') || innerHeight };
    });
    if (fitted) assert.ok(Math.abs(edge.right - shell.width / scale) < 0.01 && Math.abs(edge.bottom - shell.height / scale) < 0.01,
      'the page must be fitted to the window: ' + JSON.stringify(edge));
    const check = async (step, listOpen = false) => {
      const at = await page.evaluate(() => {
        const box = selector => { const r = document.querySelector(selector)?.getBoundingClientRect(); return r && { left: r.left, right: r.right, top: r.top, bottom: r.bottom }; };
        return { list: box('.ssh-sidebar[data-open="true"]'), sidebar: box('.workspace-sidebar-stack'), bar: box('.client-toolbar'), app: box('.app'), main: box('.workbench-main'), content: box('.welcome-content'), status: box('.status-bar') };
      });
      const where = `${name}, ${step}: ${JSON.stringify({ edge, ...at })}`;
      if (shots) await page.screenshot({ path: `${shots}/${name}-${step}.png`.replaceAll(' ', '-') });
      assert.equal(Boolean(at.bar), Boolean(clientContext), where);
      assert.equal(at.app.left, 0, 'the workbench does not start at the window\'s left edge: ' + where);
      assert.ok(Math.abs(at.main.left - at.sidebar.right) < 0.1, 'the page does not start where the sidebar ends: ' + where);
      assert.equal(Boolean(at.list), listOpen, where);
      if (at.list) for (const side of ['left', 'right', 'top', 'bottom'])
        assert.ok(Math.abs(at.list[side] - at.sidebar[side]) < 0.1, `the list's ${side} is not the sidebar's: ` + where);
      for (const part of ['app', 'main', 'status'])
        assert.ok(Math.abs(at[part].right - edge.right) < 0.1, `${part} does not end at the window's right edge: ` + where);
      assert.ok(Math.abs(at.status.bottom - edge.bottom) < 0.1, 'the status bar does not end at the window\'s bottom: ' + where);
      const off = (at.content.left + at.content.right) / 2 - (at.main.left + at.main.right) / 2;
      assert.ok(Math.abs(off) < 1, `the home page is ${off}px off the middle: ` + where);
    };
    const list = page.getByRole('complementary', { name: 'SSH 主机', exact: true });
    // The list slides over the sidebar and is out of sight once it has left.
    const moved = open => page.waitForFunction(open => {
      const list = document.querySelector('.ssh-sidebar');
      return list.dataset.open === String(open) && getComputedStyle(list).visibility === (open ? 'visible' : 'hidden')
        && !list.getAnimations().length;
    }, open);
    await check('list closed');
    await page.getByRole('button', { name: 'SSH 主机', exact: true }).first().click();
    await list.waitFor();
    await moved(true);
    await check('list open', true);
    const handle = await page.getByRole('separator', { name: '调整侧栏宽度', exact: true }).boundingBox();
    await page.mouse.move(handle.x + handle.width / 2, 400);
    await page.mouse.down();
    await page.mouse.move(handle.x + 80, 400, { steps: 4 });
    await page.mouse.up();
    await check('sidebar wider', true);
    await list.getByRole('button', { name: '返回', exact: true }).click();
    await moved(false);
    await check('list closed again');
    await page.getByRole('button', { name: 'SSH 主机', exact: true }).first().click();
    await moved(true);
    await page.keyboard.press('Escape');
    await moved(false);
    assert.equal(await page.evaluate(() => document.activeElement.className), 'sidebar-link ssh-navigation', 'the focus is not back on the entry');
    // A collapsed sidebar takes the list along; the remote host's bar, which
    // then offers the list, opens the sidebar with it.
    await page.getByRole('button', { name: 'SSH 主机', exact: true }).first().click();
    await moved(true);
    const collapse = () => page.evaluate(() => document.querySelector('.workspace-sidebar [aria-label="收起侧栏"]').click());
    await collapse();
    await page.locator('.ssh-sidebar').waitFor({ state: 'detached' });
    await page.getByRole('button', { name: '展开侧栏', exact: true }).first().click();
    await moved(true);
    await list.getByRole('button', { name: '返回', exact: true }).click();
    await moved(false);
    if (clientContext) {
      await collapse();
      await page.locator('.client-toolbar').getByRole('button', { name: 'SSH 主机', exact: true }).click();
      await moved(true);
      await check('list from the bar', true);
    }
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}

const failed = [];
for (const [name, options] of [
  ['this computer, fitted', { fitted: true }],
  ['this computer', { fitted: false }],
  ['remote host, fitted', { fitted: true, clientContext: remoteHost }],
  ['remote host', { fitted: false, clientContext: remoteHost }],
]) {
  try { await run(name, options); console.log('ok  ' + name); }
  catch (error) { failed.push(name); console.log(`FAIL ${name}: ${error.message}`); }
}
if (failed.length) process.exitCode = 1;
else console.log('PASS: the workbench ends at the window\'s edges and its home page is centred, with and without the SSH host list and a remote host\'s bar');
