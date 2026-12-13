import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { createWorkbench } from './workbench-fixture.mjs';
const output = (process.env.CAGE_ACCOUNT_CAPTURE || fileURLToPath(new URL('../../.oil-ui/local-account/shots/', import.meta.url))).replace(/[\\/]?$/, '/');
await fs.mkdir(output, { recursive: true });
let launchAcks = 0;
const {browser,page,state,errors} = await createWorkbench({nativeRequest: async ({action,operation}) => {
  if (action === 'workbenchReady') { launchAcks++; return true; }
  if (action === 'verifySystemAccount') return operation === 'status' ? {available:true} : {verified:true, proof:'fixture-system-proof'};
  return null;
}});
// Light and dark, not in the middle of a shake or a slide.
const shots = async (name) => {
  for (const theme of ['light','dark']) {
    await page.emulateMedia({colorScheme:theme});
    await page.waitForTimeout(250);
    await page.waitForFunction(()=>document.getAnimations().every(a=>a.playState!=='running'||a.effect?.getComputedTiming().iterations===Infinity));
    await page.screenshot({path:output+`${name}-${theme}.png`});
  }
  await page.emulateMedia({colorScheme:'light'});
};
await page.exposeFunction('fixtureLaunchAcks', () => launchAcks);
const accountMenu = () => page.getByRole('button', { name: /^账户菜单，/ });
async function checkMenuLayout() {
  const trigger = accountMenu();
  const list = page.getByRole('menu', { name: '本地账户菜单' });
  const projects = page.locator('.sidebar-scroll');
  // The footer's own 设置 button went into this menu (695d9f45).
  assert.equal(await page.locator('.sidebar-footer-actions').getByRole('button', { name: '设置', exact: true }).count(), 0);
  const before = await Promise.all([trigger.boundingBox(), projects.boundingBox()]);
  await trigger.click();
  const menu = await list.boundingBox();
  assert.ok(menu.y >= 0 && menu.y + menu.height <= before[0].y);
  assert.deepEqual(await trigger.boundingBox(), before[0]);
  // The menu floats over the bottom of the project list (b38a9435): the list keeps its box
  // and the menu is the topmost layer where it opens.
  assert.deepEqual(await projects.boundingBox(), before[1]);
  assert.equal(await list.evaluate(el => {
    const r = el.getBoundingClientRect();
    return el.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
  }), true);
  // The first item takes the focus; the arrows go round the menu.
  assert.equal(await page.getByRole('menuitem', {name:'账户',exact:true}).evaluate(el => el === document.activeElement), true);
  await page.keyboard.press('ArrowDown');
  assert.equal(await page.getByRole('menuitem', {name:'密码保险箱',exact:true}).evaluate(el => el === document.activeElement), true);
  await page.keyboard.press('ArrowUp');
  await page.keyboard.press('ArrowUp');
  assert.equal(await list.locator('button:enabled').last().evaluate(el => el === document.activeElement), true);
  await page.keyboard.press('Escape');
  await list.waitFor({state:'hidden'});
  assert.equal(await trigger.evaluate(el => el === document.activeElement), true);
  assert.deepEqual(await projects.boundingBox(), before[1]);
}
try {
  Object.assign(state.account, {exists:false,unlocked:false,username:''});
  const previousAcks = launchAcks;
  await page.reload();
  await page.getByRole("button", { name: "从 Cage 配置" }).click();
  await page.getByRole('heading',{name:'创建本地账户',exact:true}).waitFor();
  await page.waitForFunction(async (previous) => await window.fixtureLaunchAcks() > previous, previousAcks);
  await page.screenshot({path:output+'create.png'});
  // 创建 waits for the name and both passwords; Enter before that does
  // nothing, with no bubble of the browser's own (UI scan 12-14).
  const create=page.getByRole('button',{name:'创建本地账户',exact:true});
  assert.ok(await create.isDisabled(),'创建 with nothing typed');
  await page.getByLabel('用户名',{exact:true}).fill('林间工作室');
  await page.getByLabel('设置密码',{exact:true}).fill('fixture-password');
  assert.ok(await create.isDisabled(),'创建 without the confirmation');
  await page.getByLabel('设置密码',{exact:true}).press('Enter');
  assert.equal(state.requests.filter(r=>r.path==='/account/create').length,0,'Enter sent the form');
  assert.equal(await page.locator('form:invalid').count(),0,'a form left to the browser\'s own check');
  await page.getByLabel('确认密码',{exact:true}).fill('fixture-password');
  await create.click();
  await accountMenu().waitFor();
  await checkMenuLayout();
  await accountMenu().press('Enter');
  await page.screenshot({path:output+'menu.png'});
  await page.keyboard.press('Enter');
  // The account page has no 账户 heading since 8ae71ede: the selected group and the name field say where we are.
  const groups = page.getByRole('navigation',{name:'设置分组'});
  await groups.locator('[aria-current="page"]').filter({hasText:'账户'}).waitFor();
  await page.getByLabel('用户名',{exact:true}).waitFor();
  await groups.getByRole('button',{name:'通用',exact:true}).click();
  await page.getByRole('heading',{name:'键盘习惯',exact:true}).waitFor();
  await groups.getByRole('button',{name:'账户',exact:true}).click();
  // An emptied name: 保存资料 off, Enter does nothing (UI scan 12-14).
  await page.getByLabel('用户名',{exact:true}).fill('');
  assert.ok(await page.getByRole('button',{name:'保存资料',exact:true}).isDisabled(),'保存资料 with no name');
  await page.getByLabel('用户名',{exact:true}).press('Enter');
  assert.equal(state.requests.filter(r=>r.path==='/account/profile').length,0,'Enter saved an empty name');
  await page.getByLabel('用户名',{exact:true}).fill('山雀的工作室');
  await page.getByLabel('选择头像图片').setInputFiles(fileURLToPath(new URL('../src/logo.png',import.meta.url)));
  state.failAccountSave=true;
  await page.getByRole('button',{name:'保存资料',exact:true}).click();
  await page.getByRole('alert').filter({hasText:'资料未能保存'}).waitFor();
  assert.equal(await page.getByLabel('用户名',{exact:true}).inputValue(),'山雀的工作室');
  assert.equal(state.account.username,'林间工作室');
  state.failAccountSave=false;
  await page.getByRole('button',{name:'保存资料',exact:true}).click();
  await page.getByRole('status').filter({hasText:'账户资料已保存'}).waitFor();
  assert.equal(state.account.username,'山雀的工作室');
  assert.match(state.account.avatar,/^data:image\/png;base64,/);
  assert.equal(await page.getByRole('button',{name:'恢复默认头像',exact:true}).count(),0);
  assert.equal(await page.locator('.account-profile-actions').count(),0);
  await page.screenshot({path:output+'settings.png'});
  assert.equal(await page.getByLabel('当前密码',{exact:true}).count(),0);
  const editAvatar=page.getByRole('button',{name:'更换头像',exact:true});
  await editAvatar.hover();
  await page.getByRole('tooltip',{name:'更换头像',exact:true}).waitFor();
  await page.getByLabel('用户名',{exact:true}).focus();
  await page.keyboard.press('Shift+Tab');
  assert.equal(await editAvatar.evaluate(el=>el===document.activeElement),true);
  await page.waitForFunction(()=>getComputedStyle(document.querySelector('.account-avatar-overlay')).opacity==='1');
  await page.getByRole('button',{name:'修改密码',exact:true}).click();
  const passwordDialog=page.getByRole('dialog',{name:'修改密码',exact:true});
  assert.equal(await passwordDialog.evaluate(el=>el.contains(document.activeElement)),true);
  // The dialog focuses its first field itself (1c30f7d9), not the close button.
  assert.equal(await page.getByLabel('当前密码',{exact:true}).evaluate(el=>el===document.activeElement),true);
  await page.keyboard.press('Escape');
  await passwordDialog.waitFor({state:'hidden'});
  assert.equal(await page.getByRole('button',{name:'修改密码',exact:true}).evaluate(el=>el===document.activeElement),true);
  await page.getByRole('button',{name:'修改密码',exact:true}).click();
  // First the current password alone; 下一步 waits for it (user 12-13).
  const current=passwordDialog.getByLabel('当前密码',{exact:true});
  const newPassword=passwordDialog.getByLabel('新密码',{exact:true});
  const confirmPassword=passwordDialog.getByLabel('确认新密码',{exact:true});
  const next=passwordDialog.getByRole('button',{name:'下一步',exact:true});
  const passedLine=passwordDialog.getByRole('status').filter({hasText:'已验证'});
  const verifyCalls=()=>state.requests.filter(r=>r.path==='/account/verify-password').length;
  assert.equal(await newPassword.count(),0);
  assert.equal(await confirmPassword.count(),0);
  assert.equal(await passwordDialog.getByRole('button',{name:'保存密码',exact:true}).count(),0);
  assert.ok(await next.isDisabled(),'下一步 before anything is typed');
  await shots('password-step1');
  // A wrong one (Enter submits): the field empties and says so; no line below.
  await current.fill('wrong-password');
  await current.press('Enter');
  await passwordDialog.getByRole('alert').filter({hasText:'密码不正确'}).waitFor();
  assert.equal(await current.inputValue(),'');
  assert.equal(await current.getAttribute('placeholder'),'密码不正确');
  assert.equal(await passwordDialog.locator('.account-error').count(),0,'a wrong password took a line of its own');
  assert.equal(await newPassword.count(),0);
  assert.equal(verifyCalls(),1);
  await shots('password-wrong');
  await page.waitForTimeout(1100);
  await current.fill('fixture-password');
  await next.click();
  // Passed: one line 已验证, the new password under it, focused; 保存密码.
  await passedLine.waitFor();
  await newPassword.waitFor();
  assert.equal(await current.isVisible(),false);
  assert.equal(await newPassword.evaluate(el=>el===document.activeElement),true,'focus on 新密码');
  assert.equal(await next.count(),0);
  assert.equal(verifyCalls(),2);
  assert.equal(state.accountPassword,'fixture-password','verifying changed the password');
  await shots('password-step2');
  await newPassword.fill('changed-fixture-password');
  await confirmPassword.fill('mismatched-password');
  await passwordDialog.getByRole('button',{name:'保存密码',exact:true}).click();
  await passwordDialog.getByRole('alert').filter({hasText:'两次密码不一致'}).waitFor();
  assert.equal(await confirmPassword.inputValue(),'');
  await confirmPassword.fill('changed-fixture-password');
  await page.keyboard.press('Escape');
  const discard=page.getByRole('dialog',{name:'放弃尚未保存的密码修改？',exact:true});
  await discard.getByRole('button',{name:'取消',exact:true}).click();
  assert.equal(await newPassword.inputValue(),'changed-fixture-password');
  await page.screenshot({path:output+'password.png'});
  // The password changed meanwhile: the save is refused, back to the first
  // step, which says it in its field; the new password is kept.
  state.accountPassword='changed-elsewhere-password';
  await passwordDialog.getByRole('button',{name:'保存密码',exact:true}).click();
  await passwordDialog.getByRole('alert').filter({hasText:'密码不正确'}).waitFor();
  await current.waitFor();
  assert.equal(await current.getAttribute('placeholder'),'密码不正确');
  assert.equal(await newPassword.count(),0);
  await page.waitForTimeout(1100);
  state.accountPassword='fixture-password';
  // The system's sign-in passes at once, checked at the save.
  await passwordDialog.getByRole('button',{name:'忘记密码？',exact:true}).click();
  await passwordDialog.getByRole('button',{name:/^验证 (Windows|Mac) 账户$/}).click();
  await passedLine.waitFor();
  assert.equal(verifyCalls(),2,'a system proof was sent to verify-password');
  assert.equal(await newPassword.inputValue(),'changed-fixture-password');
  assert.equal(await confirmPassword.inputValue(),'changed-fixture-password');
  await passwordDialog.getByRole('button',{name:'保存密码',exact:true}).click();
  // The save says so on its own button, ✓ 完成, then the dialog closes; no
  // line is left under the avatar (user 12-14).
  await passwordDialog.getByRole('button',{name:'完成',exact:true}).waitFor();
  await page.screenshot({path:output+'password-saved.png'});
  await passwordDialog.waitFor({state:'hidden'});
  assert.equal(await page.locator('.account-saved').count(),0,'a line under the avatar after the password changed');
  assert.equal(state.accountPassword,'changed-fixture-password');
  await page.getByRole('button',{name: '返回',exact:true}).click();
  state.status.vm_running=true;state.status.ready=true;
  await page.reload();
  await page.getByRole('button',{name:/^在 .* 新建终端$/}).click();
  await page.getByRole('menuitem',{name:'普通终端',exact:true}).click();
  const ids=state.terminals.map(x=>x.id);
  await accountMenu().click();
  await page.getByRole('menuitem',{name:/锁定 Cage/}).click();
  await page.getByRole('region',{name:'解锁 Cage lite',exact:true}).waitFor();
  assert.equal(state.status.vm_running,true);
  assert.deepEqual(state.terminals.map(x=>x.id),ids);
  await page.getByText('环境运行中',{exact:true}).waitFor();
  // The lock covers the workbench, which stays on the page beneath it.
  assert.equal(await page.locator('.account-workbench[inert] .app').count(),1);
  assert.equal(await page.getByRole('menuitem',{name:/锁定 Cage/}).count(),0);
  await page.screenshot({path:output+'locked.png'});
  await page.getByLabel('账户密码',{exact:true}).fill('fixture-password');
  await page.getByRole('button',{name:'解锁 Cage lite',exact:true}).click();
  await page.getByRole('alert').filter({hasText:'密码不正确'}).waitFor();
  await page.getByLabel('账户密码',{exact:true}).fill('changed-fixture-password');
  await page.getByRole('button',{name:'解锁 Cage lite',exact:true}).click();
  await accountMenu().waitFor();
  assert.deepEqual(state.terminals.map(x=>x.id),ids);
  await page.reload();
  await accountMenu().waitFor();
  assert.match(await accountMenu().getAttribute('aria-label'),/山雀的工作室/);
  await accountMenu().click();
  await page.getByRole('menuitem',{name:'账户',exact:true}).click();
  assert.equal(await page.getByLabel('用户名',{exact:true}).inputValue(),'山雀的工作室');
  await page.setViewportSize({width:820,height:558});
  await page.screenshot({path:output+'settings-small.png'});
  await page.getByRole('button',{name: '返回',exact:true}).click();
  await checkMenuLayout();
  assert.deepEqual(errors,[]);
  console.log('PASS: account creation, avatar/profile persistence, save failure, password change, lock with live terminals and unlock');
} finally {await browser.close();}
