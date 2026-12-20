import assert from 'node:assert/strict';
import test from 'node:test';
import { browserCookies } from './browser-cookies.mjs';
import { BrowserVault, vaultPage } from './browser-vault.mjs';

const tab = { targetId: 'tab', url: 'https://sub.example.test/page', browserContextId: 'private-context', incognito: true };
const cookie = (domain, extra = {}) => ({ name: 'session', value: 'fixture-secret', domain, path: '/', expires: -1, session: true, ...extra });

function storage(initial) {
  let cookies = initial;
  const deletions = [];
  const cdp = async (method, params, session) => {
    if (method === 'Storage.getCookies') {
      assert.deepEqual(params, { browserContextId: 'private-context' });
      return { cookies };
    }
    assert.equal(method, 'Network.deleteCookies');
    assert.equal(session, 'sid');
    deletions.push(params);
    cookies = cookies.filter(item => !(item.name === params.name && item.domain === params.domain && item.path === params.path &&
      JSON.stringify(item.partitionKey) === JSON.stringify(params.partitionKey)));
  };
  return { cdp, deletions, run: input => browserCookies(cdp, async () => 'sid', tab, { scope: 'all', ...input }) };
}

test('all search results expose selectable keys across pages and batch deletion preserves unmatched cookies', async () => {
  const f = storage([
    ...Array.from({ length: 57 }, (_, i) => cookie('sub.example.test', { name: `batch-${i}` })),
    cookie('sub.example.test', { name: 'unmatched' }),
    cookie('other.test', { name: 'batch-other-site' }),
    cookie('sub.example.test', { name: 'batch-opaque', partitionKeyOpaque: true }),
  ]);
  const result = await f.run({ mode: 'list', scope: 'site', query: 'BATCH-', page: 1 });
  assert.equal(result.total, 58);
  assert.equal(result.cookies.length, 8);
  assert.equal(result.selectableKeys.length, 57);
  assert.equal(new Set(result.selectableKeys).size, 57);
  const after = await f.run({ mode: 'delete-selected', scope: 'site', query: 'BATCH-', page: 1, cookieKeys: result.selectableKeys });
  assert.equal(f.deletions.length, 57);
  assert.equal(after.total, 1);
  assert.equal(after.page, 0);
  assert.deepEqual(after.selectableKeys, []);
  assert.deepEqual((await f.run({ mode: 'list' })).cookies.map(item => item.name).sort(), ['batch-opaque', 'batch-other-site', 'unmatched']);
});

test('batch selection keeps exact paths and partition keys and deduplicates requested keys', async () => {
  const partitionKey = { topLevelSite: 'https://example.test', hasCrossSiteAncestor: true };
  const f = storage([cookie('sub.example.test'), cookie('sub.example.test', { path: '/nested' }), cookie('sub.example.test', { partitionKey })]);
  const { cookies } = await f.run({ mode: 'list' });
  const selected = cookies.filter(item => item.path === '/nested' || item.partitionKey).map(item => item.key);
  const after = await f.run({ mode: 'delete-selected', cookieKeys: [...selected, selected[0]] });
  assert.equal(after.total, 1);
  assert.equal(after.cookies[0].path, '/');
  assert.equal(after.cookies[0].partitionKey, undefined);
  assert.equal(f.deletions.length, 2);
  assert.ok(f.deletions.some(item => item.path === '/nested'));
  assert.ok(f.deletions.some(item => item.partitionKey === partitionKey));
});

test('invalid, stale, out-of-scope or opaque batches fail before deleting any selected cookies', async () => {
  const f = storage([cookie('sub.example.test'), cookie('other.test'), cookie('sub.example.test', { name: 'opaque', partitionKeyOpaque: true })]);
  const { cookies } = await f.run({ mode: 'list' });
  const valid = cookies.find(item => item.name === 'session' && item.domain === 'sub.example.test').key;
  const other = cookies.find(item => item.domain === 'other.test').key;
  const opaque = cookies.find(item => item.partitionKeyOpaque).key;
  for (const cookieKeys of [undefined, [], 'not-an-array', [null], ['bad'], [valid, '0'.repeat(64)], [valid, opaque]]) {
    await assert.rejects(f.run({ mode: 'delete-selected', cookieKeys }));
  }
  await assert.rejects(f.run({ mode: 'delete-selected', scope: 'site', cookieKeys: [valid, other] }), /已变化/);
  await assert.rejects(f.run({ mode: 'delete-selected', query: 'opaque', cookieKeys: [opaque, valid] }), /已变化/);
  await assert.rejects(f.run({ mode: 'delete-selected', url: 'https://previous.test/', cookieKeys: [valid] }), /网页已切换/);
  assert.deepEqual(f.deletions, []);
});

test('a page change within the same site keeps the open list valid', async () => {
  const f = storage([cookie('sub.example.test'), cookie('other.test')]);
  for (const url of ['https://sub.example.test/other?x=1', 'https://sub.example.test/page#section'])
    assert.equal((await f.run({ mode: 'list', scope: 'site', url })).total, 1);
  for (const url of ['https://other.test/page', 'http://sub.example.test/page', 'chrome://settings/'])
    await assert.rejects(f.run({ mode: 'list', scope: 'site', url }), /网页已切换/);
});

test('a transport failure during a batch reports partial deletion and requests a refresh', async () => {
  const f = storage([cookie('sub.example.test', { name: 'first' }), cookie('sub.example.test', { name: 'second' })]);
  const result = await f.run({ mode: 'list' });
  let attempts = 0;
  const cdp = async (...args) => {
    if (args[0] === 'Network.deleteCookies' && ++attempts === 2) throw new Error('connection closed');
    return f.cdp(...args);
  };
  await assert.rejects(browserCookies(cdp, async () => 'sid', tab, {
    mode: 'delete-selected', scope: 'all', cookieKeys: result.selectableKeys,
  }), /部分 Cookie 可能已删除.*刷新列表/);
  assert.equal(f.deletions.length, 1);
  assert.equal((await f.run({ mode: 'list' })).total, 1);
});

test('site scope includes parent domain cookies and excludes host-only parent and lookalikes', async () => {
  const calls = [];
  const cdp = async (method, params) => {
    calls.push({ method, params });
    return { cookies: [cookie('.example.test'), cookie('example.test'), cookie('sub.example.test'), cookie('.notexample.test'), cookie('other.example.test')] };
  };
  const result = await browserCookies(cdp, async () => 'sid', tab, { mode: 'list', scope: 'site' });
  assert.deepEqual(result.cookies.map(cookie => cookie.domain), ['.example.test', 'sub.example.test']);
  assert.equal(result.incognito, true);
  assert.ok(result.cookies.every(cookie => !('value' in cookie)));
  assert.deepEqual(calls, [{ method: 'Storage.getCookies', params: { browserContextId: 'private-context' } }]);
});

test('opaque partitions refuse site-wide and individual deletion before any mutation', async () => {
  const calls = [];
  const cdp = async method => { calls.push(method); return { cookies: [cookie('sub.example.test'), cookie('sub.example.test', { partitionKeyOpaque: true })] }; };
  const data = await browserCookies(cdp, async () => 'sid', tab, { mode: 'list', scope: 'site' });
  await assert.rejects(browserCookies(cdp, async () => 'sid', tab, { mode: 'delete', scope: 'site', cookieKey: data.cookies.find(cookie => cookie.partitionKeyOpaque).key }), /分区/);
  await assert.rejects(browserCookies(cdp, async () => 'sid', tab, { mode: 'clear', scope: 'site' }), /分区/);
  assert.ok(calls.every(method => method === 'Storage.getCookies'));
});

test('stale page or authorization tabs cannot reach cookie storage', async () => {
  const cdp = () => { throw new Error('must not contact cookie storage'); };
  await assert.rejects(browserCookies(cdp, null, tab, { mode: 'clear', scope: 'all', url: 'https://previous.test/' }), /网页已切换/);
  await assert.rejects(browserCookies(cdp, null, { ...tab, login: true }, { mode: 'list', scope: 'all' }), /不可管理/);
});

test('an omitted page address forwarded as empty still lists cookies', async () => {
  const cdp = async () => ({ cookies: [cookie('sub.example.test')] });
  const data = await browserCookies(cdp, null, tab, { url: '', mode: 'list', scope: 'all', query: '', page: 0 });
  assert.equal(data.cookies.length, 1);
});

test('vault never attaches credential observers to private or authorization tabs', async () => {
  for (const mode of ['incognito', 'login']) {
    const vault = new BrowserVault({ cdp: () => { throw new Error('must not install credential observer'); }, active: () => 'tab', tab: () => ({ [mode]: true }) });
    await vault.attach('tab', 'sid');
    assert.equal(vault.sessions.size, 0);
    await vault.request({ action: 'status', lease: 'f'.repeat(64), tab: 'tab' });
    await assert.rejects(vault.request({ action: 'fill', lease: 'f'.repeat(64), tab: 'tab' }), /网页已切换/);
  }
});

// A cookie store that follows Chromium's CDP conventions: a bare domain is
// host-only, a leading dot is a domain cookie, and a domain on the public
// suffix list is silently stored host-only on that suffix.
function writableStorage(initial, { suffixes = ['co.uk'], reject = () => false, drop = () => false } = {}) {
  let cookies = initial.map(item => ({ ...item }));
  const calls = [];
  const identity = item => JSON.stringify([item.name, item.domain, item.path, item.partitionKey || null]);
  const cdp = async (method, params, session) => {
    calls.push(method);
    if (method === 'Storage.getCookies') {
      assert.deepEqual(params, { browserContextId: 'private-context' });
      return { cookies: cookies.map(item => ({ ...item })) };
    }
    if (method === 'Storage.setCookies') {
      assert.equal(params.browserContextId, 'private-context');
      for (const param of params.cookies) {
        if (reject(param)) throw new Error('Invalid cookie fields');
        const stored = { ...param, session: !param.expires, expires: param.expires || -1, size: param.name.length + param.value.length };
        if (suffixes.includes(param.domain.slice(1))) stored.domain = param.domain.slice(1);
        if (drop(param)) continue;
        cookies = cookies.filter(item => identity(item) !== identity(stored)).concat(stored);
      }
      return {};
    }
    assert.equal(method, 'Network.deleteCookies');
    assert.equal(session, 'sid');
    cookies = cookies.filter(item => !(item.name === params.name && item.domain === params.domain && item.path === params.path &&
      JSON.stringify(item.partitionKey) === JSON.stringify(params.partitionKey)));
  };
  const run = (input, target = tab) => browserCookies(cdp, async () => 'sid', target, { scope: 'site', ...input });
  return { cdp, calls, run, cookies: () => cookies };
}
const fresh = (extra = {}) => ({ name: 'added', value: 'fixture-secret', domain: 'sub.example.test', path: '/', secure: true, httpOnly: false, ...extra });

test('set adds host-only and parent-domain cookies in the tab context and never returns values', async () => {
  const f = writableStorage([]);
  const result = await f.run({ mode: 'set', cookie: fresh({ httpOnly: true, sameSite: 'Lax', expires: Date.now() / 1000 + 3600 }) });
  assert.equal(result.total, 1);
  assert.ok(result.cookies.every(item => !('value' in item)));
  await f.run({ mode: 'set', cookie: fresh({ name: 'parent', domain: '.EXAMPLE.test ', secure: false }) });
  const stored = f.cookies();
  assert.deepEqual(stored.map(item => [item.name, item.domain, item.secure, item.sourceScheme]),
    [['added', 'sub.example.test', true, 'Secure'], ['parent', '.example.test', false, 'Secure']]);
  assert.equal(stored[0].httpOnly, true);
  assert.equal(stored[0].sameSite, 'Lax');
  assert.equal(stored[0].session, false);
  assert.equal(stored[1].session, true);
  const insecure = writableStorage([]);
  await insecure.run({ mode: 'set', cookie: fresh({ secure: false }) }, { ...tab, url: 'http://sub.example.test/' });
  assert.equal(insecure.cookies()[0].sourceScheme, 'NonSecure');
});

test('set refuses other sites, public suffix rewrites, prefixes and invalid fields without leaving changes', async () => {
  const f = writableStorage([cookie('other.test')]);
  const refused = [
    [{ domain: 'other.test' }, /当前网站/], [{ domain: '.notexample.test' }, /当前网站/], [{ domain: 'example.test' }, /当前网站/],
    [{ domain: '.test' }, /当前网站/], [{ domain: '.deeper.sub.example.test' }, /当前网站/],
    [{ name: '' }, /名称/], [{ name: 'a=b' }, /名称/], [{ name: ' padded' }, /名称/], [{ name: 'line\nbreak' }, /名称/],
    [{ value: 'a;b' }, /值/], [{ value: 'tab\there' }, /值/], [{ value: 'x'.repeat(4096) }, /4096/],
    [{ path: 'relative' }, /路径/], [{ path: '/' + 'p'.repeat(1024) }, /路径/],
    [{ sameSite: 'Loose' }, /SameSite/], [{ sameSite: 'None', secure: false }, /SameSite=None/],
    [{ expires: Date.now() / 1000 - 1 }, /过期时间/], [{ expires: 'tomorrow' }, /过期时间/],
    [{ name: '__Secure-a', secure: false }, /__Secure-/], [{ name: '__host-a', domain: '.example.test' }, /__Host-/],
    [{ name: '__Host-a', path: '/nested' }, /__Host-/], [{ name: '__Http-a' }, /HttpOnly/],
    [{ partitioned: true }, /分区/], [{ secure: 'yes' }, /无效/],
  ];
  for (const [extra, pattern] of refused) await assert.rejects(f.run({ mode: 'set', cookie: fresh(extra) }), pattern, JSON.stringify(extra));
  await assert.rejects(f.run({ mode: 'set' }), /无效/);
  await assert.rejects(f.run({ mode: 'set', scope: 'all', cookie: fresh() }, { ...tab, url: 'cage://settings#privacy' }), /网站页面/);
  await assert.rejects(f.run({ mode: 'set', cookie: fresh() }, { ...tab, login: true }), /不可管理/);
  await assert.rejects(f.run({ mode: 'set', url: 'https://previous.test/', cookie: fresh() }), /网页已切换/);
  assert.ok(f.calls.every(method => method === 'Storage.getCookies'));
  const ip = writableStorage([]);
  await assert.rejects(ip.run({ mode: 'set', cookie: fresh({ domain: '.0.0.1' }) }, { ...tab, url: 'http://127.0.0.1/' }), /当前网站/);
  const suffix = writableStorage([], { suffixes: ['example.test'] });
  await assert.rejects(suffix.run({ mode: 'set', cookie: fresh({ domain: '.example.test' }) }), /公共后缀/);
  assert.deepEqual(suffix.cookies(), []);
  const dropped = writableStorage([cookie('sub.example.test', { name: 'added' })], { drop: param => param.value === 'dropped' });
  const before = dropped.cookies();
  await assert.rejects(dropped.run({ mode: 'set', cookieKey: (await dropped.run({ mode: 'list' })).cookies[0].key,
    cookie: fresh({ secure: false, value: 'dropped' }) }), /未接受/);
  assert.deepEqual(dropped.cookies(), before);
  const failing = writableStorage([], { reject: () => true });
  await assert.rejects(failing.run({ mode: 'set', cookie: fresh() }), /浏览器拒绝/);
});

test('set edits a listed cookie in place or moves it, and refuses stale, duplicate or partitioned targets', async () => {
  const partitionKey = { topLevelSite: 'https://example.test', hasCrossSiteAncestor: true };
  const f = writableStorage([cookie('sub.example.test', { priority: 'High' }), cookie('sub.example.test', { name: 'taken' }),
    cookie('sub.example.test', { name: 'shared', partitionKey }), cookie('other.test', { name: 'elsewhere' })]);
  const listed = (await f.run({ mode: 'list', scope: 'all' })).cookies;
  const keyOf = name => listed.find(item => item.name === name).key;
  await f.run({ mode: 'set', cookieKey: keyOf('session'), cookie: fresh({ name: 'session', value: 'changed' }) });
  let stored = f.cookies().find(item => item.name === 'session');
  assert.equal(stored.value, 'changed');
  assert.equal(stored.priority, 'High');
  const renamed = await f.run({ mode: 'set', scope: 'all', cookieKey: keyOf('session'), cookie: fresh({ name: 'renamed', path: '/app' }) });
  assert.deepEqual(f.cookies().filter(item => item.domain === 'sub.example.test' && !item.partitionKey).map(item => item.name).sort(), ['renamed', 'taken']);
  assert.equal(renamed.total, 4);
  await assert.rejects(f.run({ mode: 'set', cookieKey: keyOf('session'), cookie: fresh() }), /已变化/);
  await assert.rejects(f.run({ mode: 'set', cookie: fresh({ name: 'taken' }) }), /已存在/);
  await assert.rejects(f.run({ mode: 'set', cookieKey: keyOf('shared'), cookie: fresh({ name: 'shared' }) }), /分区/);
  await assert.rejects(f.run({ mode: 'set', scope: 'all', cookieKey: keyOf('elsewhere'), cookie: fresh({ name: 'elsewhere' }) }), /已变化/);
  await assert.rejects(f.run({ mode: 'set', cookieKey: 'bad', cookie: fresh() }), /已变化/);
  stored = f.cookies().find(item => item.name === 'elsewhere');
  assert.equal(stored.domain, 'other.test');
});

test('vault status does not wait long for a page that never answers', async () => {
  const vault = new BrowserVault({
    cdp: (method) => method === 'Runtime.evaluate' ? new Promise(() => {}) : Promise.resolve({}),
    active: () => 'slow', tab: () => ({}),
  });
  for (const [tab, sid] of [['slow', 's1'], ['other', 's2']]) {
    vault.sessions.set(sid, { tab, sid, top: 'frame', document: 0, contexts: new Map([[1, 'frame']]) });
  }
  const started = Date.now();
  const status = await vault.request({ action: 'status', lease: 'a'.repeat(64), tab: 'slow' });
  const elapsed = Date.now() - started;
  assert.equal(status.available, true);
  assert.ok(elapsed < 1500, `status took ${elapsed} ms`);
});

test('vault status reports nothing when the vault locks while pages answer', async () => {
  let answer;
  const vault = new BrowserVault({
    cdp: (method) => method === 'Runtime.evaluate' ? new Promise(r => { answer = r; }) : Promise.resolve({}),
    active: () => 'tab', tab: () => ({}),
  });
  vault.sessions.set('s1', { tab: 'tab', sid: 's1', top: 'frame', document: 0, contexts: new Map([[1, 'frame']]) });
  const lease = 'b'.repeat(64);
  const status = vault.request({ action: 'status', lease, tab: 'tab' });
  await new Promise(r => setTimeout(r, 10));
  await vault.request({ action: 'lock', lease });
  answer({ result: { value: { origin: 'https://example.com', document: 1 } } });
  const value = await status;
  assert.equal(value.origin, '');
  assert.deepEqual(value.candidates, []);
});

// A vault with one https page in tab "tab": each status reading answers
// clear (no sign-in form shown) as the test sets it.
function signInPage() {
  let clock = 1000, clear = false, world = 1;
  const vault = new BrowserVault({
    cdp: async (method, params) => {
      if (method === 'Page.createIsolatedWorld') return { executionContextId: ++world };
      if (method === 'Runtime.evaluate' && params.expression.includes('v.lease ='))
        return { result: { value: { origin: 'https://example.com', document: 'page', clear } } };
      return {};
    },
    active: () => 'tab', tab: () => ({}), now: () => clock,
  });
  clearInterval(vault.timer);
  vault.sessions.set('s1', { tab: 'tab', sid: 's1', top: 'frame', document: 0, contexts: new Map([[1, 'frame']]) });
  const lease = 'c'.repeat(64);
  const status = async () => (await vault.request({ action: 'status', lease, tab: 'tab' })).candidates;
  const submit = (password = 'pw') => vault.event({ sessionId: 's1', method: 'Runtime.bindingCalled', params: {
    name: 'credentialFormSubmitted', executionContextId: [...vault.sessions.get('s1').contexts.keys()][0],
    payload: JSON.stringify({ origin: 'https://example.com', username: 'alice', password, document: 'page', lease }) } });
  const navigate = async () => {
    vault.event({ sessionId: 's1', method: 'Page.frameNavigated', params: { frame: { id: `frame${world + 1}` } } });
    await new Promise(r => setTimeout(r, 0));
  };
  return { vault, status, submit, navigate, tick: ms => { clock += ms; }, show: form => { clear = !form; } };
}

test('a password captured at sign-in waits while the sign-in form is still shown', async () => {
  const page = signInPage();
  await page.status();
  page.submit();
  page.show(true);
  for (let i = 0; i < 3; i++) {
    const [candidate] = await page.status();
    assert.equal(candidate.provisional, true);
    assert.equal(candidate.page, undefined);
    assert.equal(candidate.clearAt, undefined);
    page.tick(2000);
  }
  // A wrong password again: a new provisional candidate replaces the old.
  page.submit('pw2');
  const candidates = await page.status();
  assert.equal(candidates.length, 1);
  assert.equal(candidates[0].provisional, true);
});

test('a password is offered at the first reading of a page loaded after sign-in without a form', async () => {
  const page = signInPage();
  await page.status();
  page.submit();
  await page.navigate();
  page.show(true);
  assert.equal((await page.status())[0].provisional, true);
  page.show(false);
  assert.equal((await page.status())[0].provisional, false);
});

test('on the same page the form must stay gone for two readings a second apart', async () => {
  const page = signInPage();
  await page.status();
  page.submit();
  page.show(false);
  assert.equal((await page.status())[0].provisional, true);
  page.tick(700);
  // The form comes back (it was hidden only while sent): the count starts over.
  page.show(true);
  assert.equal((await page.status())[0].provisional, true);
  page.show(false);
  page.tick(700);
  assert.equal((await page.status())[0].provisional, true);
  page.tick(700);
  assert.equal((await page.status())[0].provisional, true);
  page.tick(400);
  assert.equal((await page.status())[0].provisional, false);
});

// vaultPage in a page of plain objects: the fields of one form, a click on
// its 登录 button; returns what the page sent to the agent.
function signInWith(inputs) {
  class Input {
    constructor(fields) {
      Object.assign(this, { disabled: false, readOnly: false, type: 'text', value: '', name: '', id: '', placeholder: '',
        autocomplete: '', inputMode: '', maxLength: -1, isConnected: true, label: null }, fields);
    }
    getClientRects() { return [{}]; }
    getAttribute(name) { return name === 'aria-label' ? this.label : null; }
  }
  const handlers = {}, sent = [];
  const form = { querySelectorAll: () => inputs.map(fields => new Input(fields)) };
  const page = {
    window: globalThis, top: globalThis, HTMLInputElement: Input, getComputedStyle: () => ({ visibility: 'visible' }),
    location: { protocol: 'https:', origin: 'https://example.com' },
    document: { readyState: 'complete', querySelectorAll: () => [], addEventListener: (type, handler) => { handlers[type] = handler; } },
    credentialFormSubmitted: payload => sent.push(JSON.parse(payload)),
  };
  const saved = Object.fromEntries(Object.keys(page).map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)]));
  try {
    Object.assign(globalThis, page);
    vaultPage();
    globalThis.credentialHelper.deadline = Date.now() + 5000;
    const button = { type: 'submit', form, textContent: '登录', value: '', getAttribute: () => null };
    handlers.click({ isTrusted: true, target: { closest: () => button } });
  } finally {
    delete globalThis.credentialHelper;
    for (const [key, descriptor] of Object.entries(saved)) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor);
      else delete globalThis[key];
    }
  }
  return sent;
}

test('an account password is captured at sign-in', () => {
  const [sent] = signInWith([{ type: 'email', value: 'alice@example.com' }, { type: 'password', name: 'password', value: 'hunter22' }]);
  assert.equal(sent.username, 'alice@example.com');
  assert.equal(sent.password, 'hunter22');
  // A name that only contains "pin" is not a PIN.
  assert.equal(signInWith([{ type: 'password', name: 'spinnerPassword', value: 'hunter22' }])[0].password, 'hunter22');
});

test('codes, PINs and card numbers in password fields are never offered for saving', () => {
  const account = { type: 'email', value: 'alice@example.com' };
  for (const field of [
    { autocomplete: 'one-time-code' }, { autocomplete: 'cc-csc' }, { name: 'payPin' }, { id: 'user_pin' },
    { name: 'otp' }, { label: 'CVV' }, { placeholder: '请输入支付密码' }, { placeholder: '短信验证码' }, { name: 'securityCode' },
  ]) {
    const [sent] = signInWith([account, { type: 'password', value: '482913', ...field }]);
    assert.equal(sent.password, '', JSON.stringify(field));
  }
  // Without an account name: a short number in a field made for digits.
  assert.deepEqual(signInWith([{ type: 'password', value: '123456', inputMode: 'numeric' }]), []);
  assert.deepEqual(signInWith([{ type: 'password', value: '1234', maxLength: 6 }]), []);
  assert.equal(signInWith([{ type: 'password', value: '123456' }])[0].password, '123456');
  // With one, the same number is that account's password.
  assert.equal(signInWith([account, { type: 'password', value: '123456', inputMode: 'numeric' }])[0].password, '123456');
});
