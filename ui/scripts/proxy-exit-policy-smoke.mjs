// Real settings interactions against isolated API fixtures; no user profile is used.
import assert from 'node:assert/strict';
import { createWorkbench, chooseInline } from './workbench-fixture.mjs';
const policies = {
 first: { mode:'static',scope:'country',ip:'1.1.1.1' },
 second: { mode:'static',scope:'country',ip:'8.8.4.4' },
};
const proxy = {
 sources:[{id:'home',name:'住宅代理',nodes:[{id:'first',name:'住宅节点001',type:'socks5'},{id:'second',name:'住宅节点003',type:'socks5'}]}],
 selected:'first',route:['first'],active:true,running:true,core_available:true,port:17896,state_label:'待启动环境',route_error:'',
};
let fail = false, sequence = 0;
const f = await createWorkbench({beforeNavigate: async (page,state)=>{
 state.settings.exit_policy = {...policies.first};
 await page.route('**/api/proxy', r=>r.fulfill({json:proxy}));
 await page.route('**/api/proxy/route', r=>{
  const ids=r.request().postDataJSON().node_ids;
  if (!fail) {
   proxy.selected=ids.at(-1); proxy.route=ids;
   state.settings.exit_policy={...policies[proxy.selected]};
  }
  state.status.job={id:`route-${++sequence}`,kind:'proxy',running:false,error:fail?'代理启动失败；原节点已保留':'',message:'节点已应用'};
  return r.fulfill({json:{id:state.status.job.id}});
 });
}});
try {
 const {page,state}=f;
 await page.getByRole('button',{name:/^设置/}).click();
 await page.getByRole('button',{name:'网络与代理',exact:true}).click();
 const ip=page.getByLabel('绑定的 IPv4 地址',{exact:true});
 assert.equal(await ip.inputValue(),policies.first.ip);
 // 加密 DNS sits in the 高级 fold, and a node is picked in the list and applied from the
 // settings submit bar together with the other edits, since the new network layout (d6ef14b8).
 await page.locator('summary').filter({hasText:'高级'}).click();
 await page.locator('summary').filter({hasText:/^加密 DNS/}).click();
 const dns=page.getByLabel('加密 DNS',{exact:true});
 const names={first:'住宅节点001',second:'住宅节点003'};
 const select=async(id)=>{
  await page.getByRole('button',{name:`选择节点 ${names[id]}`,exact:true}).click();
  await page.getByRole('region',{name:'待应用的修改'}).locator('button.primary').click();
  await page.waitForFunction(()=>!document.querySelector('.proxy-progress')&&!document.querySelector('.settings-submit.open'));
 };
 const bound=ip=>page.waitForFunction(ip=>document.querySelector('.network-exit-policy input[spellcheck="false"]')?.value===ip,ip);
 // A node switch saved with a DNS edit: the field shows the new node's binding, the
 // saved settings keep it (not the stale draft's), and the DNS edit is saved too.
 await dns.fill('https://dns.google/dns-query');
 await select('second');
 await bound(policies.second.ip);
 assert.equal(await ip.inputValue(),policies.second.ip,'settings retained the previous node IP');
 assert.equal(state.settings.exit_policy.ip,policies.second.ip,'saving the DNS edit wrote back the previous node IP');
 assert.equal(state.settings.dns_url,'https://dns.google/dns-query','node selection discarded unrelated settings');
 assert.equal(await dns.inputValue(),'https://dns.google/dns-query');
 await select('first');
 await bound(policies.first.ip);
 // A failed switch keeps the binding and leaves an unsaved DNS edit in place.
 await dns.fill('https://dns.quad9.net/dns-query');
 fail=true;
 await page.getByRole('button',{name:`选择节点 ${names.second}`,exact:true}).click();
 await page.getByRole('region',{name:'待应用的修改'}).locator('button.primary').click();
 await page.getByRole('alert').filter({hasText:'代理启动失败'}).waitFor();
 assert.equal(await ip.inputValue(),policies.first.ip,'failed node switch replaced the binding');
 assert.equal(await dns.inputValue(),'https://dns.quad9.net/dns-query','failed node switch discarded the unsaved DNS edit');
 assert.equal(state.settings.exit_policy.ip,policies.first.ip);
 assert.deepEqual(f.errors,[]);
 console.log(JSON.stringify({passed:true,checks:['node switch updates bound IP','DNS edit saved with the switch','switch back restores IP','failed switch preserves binding and unsaved DNS'],browserErrors:f.errors}));
} finally { await f.browser.close(); }
