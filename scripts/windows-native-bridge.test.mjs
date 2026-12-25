import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { randomUUID } from 'node:crypto';
import vm from 'node:vm';
import { loadManifest } from './check-native-actions.mjs';

const source = await readFile(new URL('../desktop/windows/MainWindow.cs', import.meta.url), 'utf8');
const script = source.match(/private const string BridgeScript = """\s*([\s\S]*?)\s*""";/)?.[1];
assert.ok(script);
// The bridge's long-deadline actions, read from the bridge itself and checked
// against the shared manifest so a renamed or removed action cannot linger.
const fileActions = [...(script.match(/const fileActions = new Set\(\[([\s\S]*?)\]\)/)?.[1] ?? '').matchAll(/'(\w+)'/g)].map(m => m[1]);
const manifest = loadManifest();

function bridge() {
  let reply, sent;
  const timers = new Map();
  const window = {};
  window.top = window;
  vm.runInNewContext(script, {
    window, location: { protocol: 'http:', hostname: 'localhost' }, crypto: { randomUUID },
    chrome: { webview: {
      addEventListener: (_, callback) => { reply = callback; },
      postMessage: value => { sent = value; },
    } },
    setTimeout: (callback, delay) => { const id = randomUUID(); timers.set(id, { callback, delay }); return id; },
    clearTimeout: id => timers.delete(id),
  });
  return {
    call: request => window.webkit.messageHandlers.cage.postMessage(request),
    reply: value => reply({ data: { id: sent.id, ...value } }),
    get sent() { return sent; },
    timers,
  };
}

test('the tray opens the release page of 关于, with or without the workbench', () => {
  // The address is fixed and stated once, and a page opens through OpenPage.
  assert.equal(source.split('https://github.com/gege-tlph/Claude-Cage/releases"').length - 1, 1);
  assert.match(source, /const string ReleasesPage = "https:\/\/github\.com\/gege-tlph\/Claude-Cage\/releases";/);
  assert.match(source, /"releases" => ReleasesPage,/);
  assert.match(source, /update == TrayUpdate\.ReleasePage\) \{ OpenReleasesPage\(\); return; \}/);
  assert.match(source, /try \{ OpenPage\(ReleasesPage\); \}/);
  // Only 关于 is off without the workbench.
  assert.match(source, /^ *aboutTrayItem\.Enabled = trayState\.Workbench;$/m);
  assert.doesNotMatch(source, /updateTrayItem\.Enabled/);
});

test('the page gets its browser options', () => {
  // They keep the page's timers going in the tray (WorkbenchView.cs).
  assert.match(source, /CoreWebView2Environment\.CreateAsync\(null, [^;]*, WorkbenchView\.Options\);/);
});

test('leaving the first start of an update waits for its confirmation', () => {
  // Closing the window: the rule is AppUpdater.ClosesToTray, tested there.
  const closing = source.match(/^ {8}FormClosing \+= [\s\S]*?^ {8}\};/m)?.[0] ?? '';
  assert.match(closing, /if \(updater\.ClosesToTray\(allowQuit, completingUpdate, starting, pageShown: web\.Visible && !webFailed, forced: e\.CloseReason is CloseReason\.WindowsShutDown or CloseReason\.TaskManagerClosing\)\) \{ e\.Cancel = true; web\.HideToTray\(this\); \}/);
  // Quitting from the tray or with Ctrl+Q: nothing closes the App before.
  const quit = source.match(/^ {4}private async Task RequestQuit\(\)[\s\S]*?^ {4}\}/m)?.[0] ?? '';
  const wait = quit.search(/if \(updater\.ConfirmationSettling\)\s*\{[^}]*?try \{ await updater\.ConfirmationSettled\(\(\) => retry\.Visible \|\| existing\.Visible, /);
  assert.ok(wait > 0, 'RequestQuit does not wait for the confirmation');
  assert.ok(wait < quit.indexOf('allowQuit = true'), 'RequestQuit can close the App before the confirmation');
  assert.equal(source.match(/await RequestQuit\(\)|_ = RequestQuit\(\)/g)?.length, 2);
});

test('a question that waits marks the window and never brings it forward', () => {
  const body = source.match(/case "approvalWaiting":([\s\S]*?)break;/)?.[1] ?? '';
  assert.match(body, /trayState\.Ask\(/);
  assert.match(body, /UpdateTrayIcon\(\);/);
  assert.doesNotMatch(body, /RestoreWindow|Activate|BringToFront|TopMost|\bShow\(|ShowBalloonTip/);
  // The mark follows the window: to the tray, onto each new taskbar button,
  // and up when the user leaves a question behind.
  assert.match(source, /VisibleChanged \+= \(_, _\) => UpdateTrayIcon\(\);/);
  assert.match(source, /m\.Msg != TaskbarButton\.Created\) return;\s*taskbarMarked = false; UpdateTaskbarMark\(\);/);
  assert.match(source, /Deactivate \+= [\s\S]{0,400}?trayState\.Questions\.Left\(TaskbarButton\.InFront\(this\)\); UpdateTrayIcon\(\);/);
});

test('native file replies remain pending beyond four minutes and through the backend deadline', async () => {
  assert.ok(fileActions.length >= 10, 'fileActions not found in BridgeScript');
  for (const action of fileActions) {
    assert.ok(manifest.actions.has(action) && !manifest.unsupported[action]?.windows, `${action} is not a Windows action in desktop/native-actions.json`);
    const fixture = bridge();
    const pending = fixture.call({ action });
    const timer = [...fixture.timers.values()][0];
    assert.ok(timer.delay > 30 * 60 * 1000, action);
    fixture.reply({ result: { saved: true } });
    assert.equal((await pending).saved, true, action);
    assert.equal(fixture.timers.size, 0);
  }
});

test('file failure reaches the caller and the following request can succeed', async () => {
  const fixture = bridge();
  const first = fixture.call({ action: 'saveBrowserDownload' });
  fixture.reply({ error: '磁盘空间不足' });
  await assert.rejects(first, /磁盘空间不足/);
  const second = fixture.call({ action: 'clipboardSyncRead' });
  fixture.reply({ result: { text: 'next copy' } });
  assert.equal((await second).text, 'next copy');
  assert.equal(fixture.timers.size, 0);
});

test('deferred file reads preserve the request flag and pending reply', async () => {
  const fixture = bridge();
  const pending = fixture.call({ action: 'clipboardSyncRead', connection_id: 'local', defer_files: true });
  assert.equal(fixture.sent.request.defer_files, true);
  assert.equal(fixture.sent.request.connection_id, 'local');
  fixture.reply({ result: { revision: 42, files_pending: true, count: 2 } });
  const result = await pending;
  assert.equal(result.revision, 42);
  assert.equal(result.files_pending, true);
  assert.equal(result.count, 2);
  assert.equal('files' in result, false);
  assert.equal(fixture.timers.size, 0);
});

test('cancel and an interrupted file read settle independently', async () => {
  const fixture = bridge();
  const read = fixture.call({ action: 'clipboardSyncRead' });
  const id = fixture.sent.id;
  const cancel = fixture.call({ action: 'clipboardSyncCancel' });
  fixture.reply({ result: true });
  assert.equal(await cancel, true);
  fixture.reply({ id, error: '剪贴板文件传递已取消' });
  await assert.rejects(read, /剪贴板文件传递已取消/);
  assert.equal(fixture.timers.size, 0);
});

test('ordinary native commands retain their bounded timeout', async () => {
  const fixture = bridge();
  const pending = fixture.call({ action: 'accountDevice' });
  const timer = [...fixture.timers.values()][0];
  assert.equal(timer.delay, 240_000);
  timer.callback();
  await assert.rejects(pending, /原生操作超时/);
  fixture.reply({ result: true });
});
