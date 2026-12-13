// UI actions reach a real isolated production browser controller. The VM status,
// remote display and account are the existing workbench fixture.
import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';
import { writeFile } from 'node:fs/promises';
import { pathToFileURL } from 'node:url';
import { smokeCaptureDirectory } from './smoke-captures.mjs';
import { createWorkbench } from './workbench-fixture.mjs';
import { createPrivacyController } from '../../scripts/browser-privacy-fixture.mjs';

const output = pathToFileURL((await smokeCaptureDirectory('browser-privacy')) + '/');
const engine = process.env.CAGE_TEST_BROWSER || 'chromium';
const controller = await createPrivacyController();
let workbench;
let failCookies = false;
let resizes = 0;
const checks = [];
try {
  const normal = (await controller.api('/tabs')).active;
  await controller.cdp(normal, 'Network.setCookies', { cookies: [
    { name: 'fixture-session', value: 'fixture-only-value', domain: 'localhost', path: '/', httpOnly: true },
    { name: 'unrelated', value: 'fixture-other', domain: 'other.test', path: '/' },
  ] });
  workbench = await createWorkbench({ browserRequest: async (route, path, body) => {
    if (path === '/browser/resize') { resizes++; return route.fulfill({ json: { ok: true } }); }
    if (path === '/browser/cookies' && failCookies) return route.fulfill({ status: 502, contentType: 'text/plain; charset=utf-8', body: '测试：Cookie 服务暂时不可用' });
    try { return await route.fulfill({ json: await controller.api(path.replace('/browser', ''), body ?? undefined) }); }
    catch (error) { return route.fulfill({ status: 400, contentType: 'text/plain; charset=utf-8', body: error.message }); }
  } });
  const { page, errors } = workbench;
  page.setDefaultTimeout(10000);
  workbench.state.settings.browser_home_url = controller.origin + '/ui-home';
  await page.getByRole('button', { name: '启动环境', exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await page.getByRole('button', { name: '打开浏览器', exact: true }).click();
  await page.getByRole('tab', { name: 'Privacy fixture', exact: true }).waitFor();
  const menu = page.getByRole('button', { name: '浏览器菜单', exact: true });
  await menu.focus(); await page.keyboard.press('ArrowDown');
  await page.getByRole('menuitem', { name: '新建无痕标签', exact: true }).press('Enter');
  await page.getByRole('tab', { name: /无痕 ·/ }).waitFor();
  await page.locator('.browser-private-badge').waitFor();
  assert.equal((await controller.api('/tabs')).tabs.filter(tab => tab.incognito).length, 1);
  await page.getByRole('button', { name: '新建网页', exact: true }).click();
  await controller.waitFor(async () => (await controller.api('/tabs')).tabs.filter(tab => tab.incognito).length === 2, 'plus inherits private session');
  await page.screenshot({ path: fileURLToPath(new URL(`private-tabs-${engine}.png`, output)) });
  checks.push('keyboard menu creates a real private session; tab title, address badge and notice identify privacy; plus inherits private mode');

  // Private label edits must remain in memory even after the tab closes.
  const privateTab = page.getByRole('tab', { name: /无痕 ·/ }).last();
  await privateTab.click({ button: 'right' });
  await page.getByRole('menuitem', { name: '重命名标签', exact: true }).click();
  await page.getByRole('dialog', { name: '重命名标签' }).locator('input').fill('PRIVATE_TITLE_MUST_NOT_PERSIST');
  await page.getByRole('button', { name: '保存名称', exact: true }).click();
  assert.equal(await page.evaluate(() => JSON.stringify(localStorage).includes('PRIVATE_TITLE_MUST_NOT_PERSIST')), false);
  await page.getByRole('button', { name: '关闭 无痕 · PRIVATE_TITLE_MUST_NOT_PERSIST', exact: true }).click();
  await page.getByRole('tab', { name: 'Privacy fixture', exact: true }).click();
  await controller.waitFor(async () => (await controller.api('/tabs')).active === normal, 'normal tab activated');
  await page.locator('.browser-private-badge').waitFor({ state: 'hidden' });
  await page.getByRole('tab', { name: 'Privacy fixture', exact: true }).click({ button: 'right' });
  await page.getByRole('menuitem', { name: '置顶标签', exact: true }).click();
  assert.equal(await page.evaluate(() => JSON.stringify(localStorage).includes('PRIVATE_TITLE_MUST_NOT_PERSIST')), false);
  checks.push('private rename never persists, including after closing the tab and saving normal tab metadata');

  await page.getByRole('tab', { name: 'Privacy fixture', exact: true }).click();
  await controller.waitFor(async () => (await controller.api('/tabs')).active === normal, 'normal tab before cookie management');
  await page.locator('.browser-private-badge').waitFor({ state: 'hidden' });
  // Cookie 管理 floats under ⋯: 6px under it, right edges lined up; the
  // page under it keeps its place and height and is not resized.
  const pageBody = page.locator('.browser-lane:not([hidden]) .pane-body');
  const bodyBefore = await pageBody.boundingBox();
  const resizesBefore = resizes;
  await menu.click();
  await page.getByRole('menuitem', { name: '管理 Cookie', exact: true }).click();
  const panel = page.getByRole('dialog', { name: 'Cookie 管理', exact: true });
  const row = name => panel.locator('.cookie-row').filter({ has: page.getByText(name, { exact: true }) });
  const search = panel.getByRole('textbox', { name: '搜索 Cookie' });
  await panel.getByText('fixture-session', { exact: true }).waitFor();
  await page.waitForTimeout(300);
  const under = async (box, what) => {
    const button = await menu.boundingBox();
    assert.ok(Math.abs(box.x + box.width - button.x - button.width) <= 1, `${what}: the right edge is off ⋯'s: ${JSON.stringify({ box, button })}`);
    assert.ok(Math.abs(box.y - button.y - button.height - 6) <= 1, `${what}: not 6px under ⋯: ${JSON.stringify({ box, button })}`);
  };
  await under(await panel.boundingBox(), 'panel');
  assert.deepEqual(await pageBody.boundingBox(), bodyBefore, 'the page moved or changed height');
  assert.equal(resizes, resizesBefore, 'opening the panel resized the page');
  assert.equal(await search.evaluate(element => element === document.activeElement), true, 'the search has the focus');
  assert.equal(await panel.getByRole('radio', { name: 'localhost', exact: true }).getAttribute('aria-checked'), 'true');
  assert.equal(await panel.getByText('unrelated', { exact: true }).count(), 0);
  await page.screenshot({ path: fileURLToPath(new URL(`cookie-panel-${engine}.png`, output)) });
  checks.push('the panel floats 6px under ⋯ with its right edge on ⋯, the page keeps its box and is not resized, the search has the focus');

  // 新增: the editor stands in for the panel under ⋯; 保存 waits for a name
  // and, off the session, an expiry time, with no bubble of the browser's
  // own (noValidate).
  await panel.getByRole('button', { name: '新增 Cookie', exact: true }).click();
  const cookieEditor = page.getByRole('dialog', { name: '新增 Cookie', exact: true });
  await cookieEditor.waitFor();
  await page.waitForTimeout(200);
  await under(await cookieEditor.boundingBox(), 'editor');
  assert.equal(await panel.evaluate(element => getComputedStyle(element).opacity), '0', 'the panel shows under its editor');
  const saveCookie = cookieEditor.getByRole('button', { name: '保存', exact: true });
  assert.equal(await saveCookie.isDisabled(), true, '保存 with no name');
  await cookieEditor.getByLabel('名称', { exact: true }).fill('draft-cookie');
  assert.equal(await saveCookie.isEnabled(), true);
  await cookieEditor.getByRole('switch', { name: '会话结束时过期', exact: true }).uncheck();
  await cookieEditor.getByLabel('过期时间', { exact: true }).fill('');
  assert.equal(await saveCookie.isDisabled(), true, '保存 with no expiry');
  await cookieEditor.getByLabel('过期时间', { exact: true }).press('Enter');
  assert.equal(await cookieEditor.locator('input:invalid').count(), 0);
  await cookieEditor.getByRole('switch', { name: '会话结束时过期', exact: true }).check();
  const valueField = cookieEditor.getByLabel('值', { exact: true });
  await valueField.fill('added-value');
  assert.equal(await valueField.evaluate(element => getComputedStyle(element).webkitTextSecurity), 'disc', 'the value is masked');
  await cookieEditor.getByRole('button', { name: '显示值', exact: true }).click();
  assert.equal(await valueField.evaluate(element => getComputedStyle(element).webkitTextSecurity), 'none', 'the eye shows the value');
  await cookieEditor.getByRole('button', { name: '取消', exact: true }).click();
  await cookieEditor.waitFor({ state: 'detached' });
  assert.equal(await panel.evaluate(element => getComputedStyle(element).opacity), '1', 'the panel is back');
  await page.waitForFunction(() => document.activeElement?.getAttribute('aria-label') === '新增 Cookie');
  await panel.getByRole('button', { name: '新增 Cookie', exact: true }).click();
  await cookieEditor.getByLabel('名称', { exact: true }).fill('added-cookie');
  await cookieEditor.getByLabel('值', { exact: true }).fill('added-value');
  await cookieEditor.getByRole('button', { name: '保存', exact: true }).click();
  await cookieEditor.waitFor({ state: 'detached' });
  await row('added-cookie').waitFor();
  const cookieValue = async name => {
    const list = await controller.api('/cookies', { id: normal, mode: 'list', scope: 'all', query: name });
    const cookie = list.cookies.find(item => item.name === name);
    return cookie && (await controller.api('/cookies', { id: normal, mode: 'details', scope: 'all', cookieKey: cookie.key })).value;
  };
  assert.equal(await cookieValue('added-cookie'), 'added-value', 'the new cookie reached the browser');
  // 编辑 from the row's ⋯: the same editor, filled in.
  await row('added-cookie').getByRole('button', { name: '更多', exact: true }).click();
  await page.getByRole('menuitem', { name: '编辑', exact: true }).click();
  const editEditor = page.getByRole('dialog', { name: '编辑 Cookie', exact: true });
  await editEditor.waitFor();
  assert.equal(await editEditor.getByLabel('名称', { exact: true }).inputValue(), 'added-cookie');
  assert.equal(await editEditor.getByLabel('值', { exact: true }).inputValue(), 'added-value');
  await editEditor.getByLabel('值', { exact: true }).fill('edited-value');
  await editEditor.getByRole('button', { name: '保存', exact: true }).click();
  await editEditor.waitFor({ state: 'detached' });
  await controller.waitFor(async () => await cookieValue('added-cookie') === 'edited-value', 'the edited value reached the browser');
  // 查看值 shows the value under its row; 删除 in the row's ⋯ asks nothing.
  await row('added-cookie').getByRole('button', { name: '查看值', exact: true }).click();
  await row('added-cookie').getByText('edited-value', { exact: true }).waitFor();
  await row('added-cookie').getByRole('button', { name: '隐藏值', exact: true }).click();
  await row('added-cookie').getByText('edited-value', { exact: true }).waitFor({ state: 'detached' });
  await row('added-cookie').getByRole('button', { name: '更多', exact: true }).click();
  await page.getByRole('menuitem', { name: '删除', exact: true }).click();
  await row('added-cookie').waitFor({ state: 'detached' });
  assert.equal(await cookieValue('added-cookie'), undefined, 'the cookie is gone');
  await row('fixture-session').getByRole('button', { name: '查看值', exact: true }).click();
  await panel.getByText('fixture-only-value', { exact: true }).waitFor();
  await row('fixture-session').getByRole('button', { name: '隐藏值', exact: true }).click();
  checks.push('新增 under ⋯ in place of the panel (保存 waits, masked value with its eye, back to the panel and its button), saved and edited cookies reach the browser, values shown and hidden, single delete without a question');

  // 清空 <host> counts the site's cookies whatever the search; 取消 keeps them
  // and gives the focus back to ⋯.
  const panelMore = panel.locator('header').getByRole('button', { name: '更多', exact: true });
  await search.fill('nothing-matches');
  await panel.getByText('无匹配的 Cookie', { exact: true }).waitFor();
  await panelMore.click();
  await page.getByRole('menuitem', { name: '清空 localhost', exact: true }).click();
  const clearSite = page.getByRole('dialog', { name: '清空 localhost 的 Cookie？', exact: true });
  await clearSite.getByText('localhost 的 1 条 Cookie 将删除，在这个网站上的登录将退出。', { exact: true }).waitFor();
  await clearSite.getByRole('button', { name: '取消', exact: true }).click();
  await clearSite.waitFor({ state: 'detached' });
  assert.equal(await panel.count(), 1, 'the question closed the panel');
  await page.waitForFunction(() => document.activeElement?.closest('.cookie-manager > header') && document.activeElement.getAttribute('aria-label') === '更多');
  // Escape closes the panel's menu and nothing under it.
  await panelMore.click();
  await page.getByRole('menuitem', { name: '清空所有网站', exact: true }).waitFor();
  await page.keyboard.press('Escape');
  await page.getByRole('menuitem', { name: '清空所有网站', exact: true }).waitFor({ state: 'detached' });
  assert.equal(await panel.count(), 1, 'Escape closed the panel with its menu');
  await search.fill('');
  await panel.getByRole('radio', { name: '所有网站', exact: true }).click();
  await panel.getByText('unrelated', { exact: true }).waitFor();
  await search.fill('fixture-session');
  await panel.getByRole('status').getByText('1 条', { exact: true }).waitFor();
  await row('fixture-session').getByRole('button', { name: '更多', exact: true }).click();
  await page.getByRole('menuitem', { name: '删除', exact: true }).click();
  await panel.getByText('无匹配的 Cookie', { exact: true }).waitFor();
  // Nothing listed: no 全选, no count and no pages.
  assert.equal(await panel.locator('.cookie-list-head').count(), 0, '全选 with nothing listed');
  assert.equal(await panel.locator('.cookie-pager').count(), 0, 'pages with nothing listed');
  assert.equal((await controller.api('/cookies', { id: normal, mode: 'list', scope: 'all' })).total, 1);
  checks.push('清空 localhost counts the whole site, cancel keeps it and returns to ⋯, range by the segmented control, search and exact deletion preserve other cookies, no 全选 or pages for an empty list');

  await controller.cdp(normal, 'Network.setCookies', { cookies: Array.from({ length: 57 }, (_, i) => ({
    name: `batch-${String(i).padStart(2, '0')}`, value: 'fixture-only', domain: 'localhost', path: '/',
  })) });
  const privateID = (await controller.api('/tabs')).tabs.find(tab => tab.incognito).id;
  await controller.cdp(privateID, 'Network.setCookie', { name: 'batch-private', value: 'private-only', url: controller.origin });
  const status = panel.getByRole('status');
  const all = panel.getByRole('checkbox', { name: '全选', exact: true });
  const pager = panel.locator('.cookie-pager');
  const nextPage = panel.getByRole('button', { name: '下一页', exact: true });
  const previousPage = panel.getByRole('button', { name: '上一页', exact: true });
  const deleteSelected = panel.getByRole('button', { name: '删除', exact: true });
  await search.fill('batch-');
  await pager.getByText('1–50 / 57', { exact: true }).waitFor();
  const first = panel.getByRole('checkbox', { name: '选择 Cookie batch-00', exact: true });
  await first.focus(); await first.press('Space');
  assert.equal(await first.isChecked(), true);
  assert.equal(await all.evaluate(element => element.indeterminate), true);
  await nextPage.click();
  await pager.getByText('51–57 / 57', { exact: true }).waitFor();
  await panel.getByRole('checkbox', { name: '选择 Cookie batch-56', exact: true }).check();
  assert.equal(await status.textContent(), '已选 2 条');
  await previousPage.click();
  await pager.getByText('1–50 / 57', { exact: true }).waitFor();
  assert.equal(await first.isChecked(), true, 'manual selections survive pagination');
  await deleteSelected.click();
  const deleteQuestion = page.getByRole('dialog', { name: '删除 2 条 Cookie？', exact: true });
  await deleteQuestion.getByText('所选的 2 条 Cookie 将删除，无法恢复。', { exact: true }).waitFor();
  await deleteQuestion.getByRole('button', { name: '取消', exact: true }).click();
  await deleteQuestion.waitFor({ state: 'detached' });
  assert.equal((await controller.api('/cookies', { id: normal, mode: 'list', scope: 'all', query: 'batch-' })).total, 57);
  await deleteSelected.click();
  failCookies = true;
  await deleteQuestion.getByRole('button', { name: '删除', exact: true }).click();
  await panel.getByRole('alert').getByText('测试：Cookie 服务暂时不可用', { exact: true }).waitFor();
  assert.equal(await status.textContent(), '已选 2 条', 'failure keeps selection for retry');
  failCookies = false;
  await deleteSelected.click();
  await deleteQuestion.getByRole('button', { name: '删除', exact: true }).click();
  await pager.getByText('1–50 / 55', { exact: true }).waitFor();
  assert.equal(await status.textContent(), '55 条');
  await all.focus(); await all.press('Space');
  assert.equal(await status.textContent(), '已选 55 条');
  await nextPage.click();
  const last = panel.getByRole('checkbox', { name: '选择 Cookie batch-55', exact: true });
  await last.waitFor();
  assert.equal(await last.isChecked(), true, 'select all includes the second page');
  await last.uncheck();
  assert.equal(await status.textContent(), '已选 54 条');
  await all.check();
  await page.screenshot({ path: fileURLToPath(new URL(`cookie-batch-selection-${engine}.png`, output)) });
  await deleteSelected.click();
  await page.getByRole('dialog', { name: '删除 55 条 Cookie？', exact: true }).getByRole('button', { name: '删除', exact: true }).click();
  await panel.getByText('无匹配的 Cookie', { exact: true }).waitFor();
  assert.equal((await controller.api('/cookies', { id: normal, mode: 'list', scope: 'all' })).total, 1, 'batch delete preserves unmatched cookies');
  assert.equal((await controller.api('/cookies', { id: privateID, mode: 'list', scope: 'all', query: 'batch-' })).total, 1, 'batch delete preserves private session');
  await search.fill('unrelated');
  await row('unrelated').waitFor();
  await all.check();
  await search.fill('');
  await row('unrelated').waitFor();
  assert.equal(await status.textContent(), '1 条', 'search changes clear selection');
  await all.check();
  await panel.getByRole('radio', { name: 'localhost', exact: true }).click();
  await panel.getByText('无 Cookie', { exact: true }).waitFor();
  await panel.getByRole('radio', { name: '所有网站', exact: true }).click();
  await row('unrelated').waitFor();
  assert.equal(await status.textContent(), '1 条', 'scope changes clear selection');
  await all.check();
  await panel.getByRole('button', { name: '刷新 Cookie', exact: true }).click();
  await page.waitForFunction(() => document.querySelector('.cookie-list-head [role="status"]')?.textContent === '1 条');
  checks.push('keyboard checkboxes, manual cross-page selection with the pager, the 删除 question with cancel and failure/retry, all search pages with individual deselection, normal/private isolation and selection reset after search/scope/refresh');

  await panelMore.click();
  await page.getByRole('menuitem', { name: '清空所有网站', exact: true }).click();
  const clearAll = page.getByRole('dialog', { name: '清空所有网站的 Cookie？', exact: true });
  await clearAll.getByText('普通会话里所有网站的 Cookie 将删除，各网站上的登录将退出。', { exact: true }).waitFor();
  await clearAll.getByRole('button', { name: '取消', exact: true }).click();
  await clearAll.waitFor({ state: 'detached' });
  assert.equal((await controller.api('/cookies', { id: normal, mode: 'list', scope: 'all' })).total, 1);
  failCookies = true;
  await panel.getByRole('button', { name: '刷新 Cookie', exact: true }).click();
  await panel.getByRole('alert').getByText('测试：Cookie 服务暂时不可用', { exact: true }).waitFor();
  failCookies = false;
  await panel.getByRole('button', { name: '刷新 Cookie', exact: true }).click();
  await row('unrelated').waitFor();
  await page.setViewportSize({ width: 820, height: 558 });
  await page.waitForTimeout(300);
  await page.screenshot({ path: fileURLToPath(new URL(`cookies-minimum-window-${engine}.png`, output)) });
  await under(await panel.boundingBox(), 'panel at 820×558');
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1), false);
  await panelMore.click();
  await page.getByRole('menuitem', { name: '清空所有网站', exact: true }).click();
  await clearAll.getByRole('button', { name: '清空', exact: true }).click();
  await panel.getByText('无 Cookie', { exact: true }).waitFor();
  assert.equal((await controller.api('/cookies', { id: normal, mode: 'list', scope: 'all' })).total, 0);
  assert.equal(await panel.locator('.cookie-list-head').count(), 0);
  assert.equal(await panel.locator('.cookie-pager').count(), 0);
  await search.press('Escape');
  assert.equal(await panel.count(), 0);
  await page.waitForFunction(() => document.activeElement?.getAttribute('aria-label') === '浏览器菜单');
  checks.push('清空所有网站 asks one sentence, cancel and confirm, error and refresh recovery, 820×558 under ⋯, Escape closes and restores focus to ⋯');

  // 浏览器设置 › 隐私与网站数据: the same content in place, no title and no
  // close; Escape leaves it there.
  await page.setViewportSize({ width: 1280, height: 850 });
  await controller.cdp(normal, 'Network.setCookie', { name: 'settings-cookie', value: 'settings-value', url: controller.origin });
  await menu.click();
  await page.getByRole('menuitem', { name: '设置', exact: true }).click();
  const settings = page.getByRole('region', { name: '浏览器设置', exact: true });
  await settings.getByRole('navigation', { name: '浏览器设置分类' }).getByRole('button', { name: '隐私与网站数据', exact: true }).click();
  const embedded = settings.getByRole('region', { name: 'Cookie 管理', exact: true });
  await embedded.getByText('settings-cookie', { exact: true }).waitFor();
  assert.equal(await page.getByRole('dialog', { name: 'Cookie 管理' }).count(), 0, 'it floats in settings');
  assert.equal(await embedded.getByRole('button', { name: '关闭', exact: true }).count(), 0, 'a close button in settings');
  const settingsBox = await settings.locator('.browser-settings-section').boundingBox();
  assert.ok(Math.abs((await embedded.boundingBox()).width - settingsBox.width) <= 1, 'the list is as wide as its section');
  await embedded.locator('.cookie-row').filter({ hasText: 'settings-cookie' }).getByRole('button', { name: '查看值', exact: true }).click();
  await embedded.getByText('settings-value', { exact: true }).waitFor();
  await embedded.getByRole('textbox', { name: '搜索 Cookie' }).press('Escape');
  await page.waitForTimeout(200);
  assert.equal(await embedded.count(), 1, 'Escape left the settings section');
  await page.screenshot({ path: fileURLToPath(new URL(`cookies-settings-${engine}.png`, output)) });
  checks.push('browser settings shows the same list in place: no float, no close, as wide as its section, values shown, Escape keeps it');
  assert.deepEqual(errors, []);
  await writeFile(new URL(`ui-result-${engine}.json`, output), JSON.stringify({ passed: true, engine, checks }, null, 2) + '\n');
  console.log(JSON.stringify({ passed: true, checks }, null, 2));
} catch (error) {
  if (workbench) {
    await workbench.page.screenshot({ path: fileURLToPath(new URL('failure.png', output)) });
    console.error({ tabs: await workbench.page.getByRole('tab').allTextContents(), errors: workbench.errors });
  }
  throw error;
} finally { await workbench?.browser.close(); await controller.close(); }
