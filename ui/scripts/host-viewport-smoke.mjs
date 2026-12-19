// The Windows shell's window at 150% is 1993 device pixels wide and its page
// one more: the workbench keeps inside the window, with the SSH host list
// beside it and a remote host's bar above it as well as without them.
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
    const check = async (step) => {
      const at = await page.evaluate(() => {
        const box = selector => { const r = document.querySelector(selector)?.getBoundingClientRect(); return r && { left: r.left, right: r.right, top: r.top, bottom: r.bottom }; };
        return { list: box('.ssh-sidebar'), bar: box('.client-toolbar'), app: box('.app'), main: box('.workbench-main'), content: box('.welcome-content'), status: box('.status-bar') };
      });
      const where = `${name}, ${step}: ${JSON.stringify({ edge, ...at })}`;
      if (shots) await page.screenshot({ path: `${shots}/${name}-${step}.png`.replaceAll(' ', '-') });
      assert.equal(Boolean(at.bar), Boolean(clientContext), where);
      assert.ok(Math.abs(at.app.left - (at.list?.right ?? 0)) < 0.1, 'the workbench does not start where the list ends: ' + where);
      for (const part of ['app', 'main', 'status'])
        assert.ok(Math.abs(at[part].right - edge.right) < 0.1, `${part} does not end at the window's right edge: ` + where);
      assert.ok(Math.abs(at.status.bottom - edge.bottom) < 0.1, 'the status bar does not end at the window\'s bottom: ' + where);
      const off = (at.content.left + at.content.right) / 2 - (at.main.left + at.main.right) / 2;
      assert.ok(Math.abs(off) < 1, `the home page is ${off}px off the middle: ` + where);
    };
    const list = page.getByRole('complementary', { name: 'SSH 主机', exact: true });
    await check('list closed');
    await page.getByRole('button', { name: 'SSH 主机', exact: true }).first().click();
    await list.waitFor();
    await check('list open');
    await list.getByRole('button', { name: '返回', exact: true }).click();
    await list.waitFor({ state: 'detached' });
    await check('list closed again');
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
