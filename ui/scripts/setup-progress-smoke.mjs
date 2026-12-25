import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const { browser, page, state, errors } = await createWorkbench();
try {
  let starts = 0;
  await page.route("**/api/start", (route) => {
    starts++;
    state.status.job = { id: "setup-" + starts, kind: "start", running: true, message: "正在准备基础环境",
      setup_progress: { phase: "image", label: "正在下载 Debian 13 镜像", received: 25 * 1048576, total: 100 * 1048576 } };
    return route.fulfill({ json: state.status.job });
  });
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  const panel = page.getByRole("region", { name: "环境安装进度" });
  const bar = panel.getByRole("progressbar");
  await panel.getByText("25 MiB / 100 MiB").waitFor();
  // The bar is the whole install (setup-weight.mjs): (2 + 24 x 25%) / 114.
  assert.equal(await bar.getAttribute("aria-valuenow"), "7");
  assert.equal(await panel.locator('[aria-current="step"]').textContent(), "系统镜像");
  await page.getByRole("button", { name: "操作日志", exact: true }).click();
  await page.getByRole("dialog", { name: "操作日志", exact: true }).waitFor();
  await page.keyboard.press("Escape");
  if (process.env.CAGE_SETUP_SCREENSHOT) await page.screenshot({ path: process.env.CAGE_SETUP_SCREENSHOT, animations: "disabled" });
  state.status.job.setup_progress = { phase: "tools", label: "正在下载网页编辑器 code-server", received: 8 * 1048576 };
  await panel.getByText("已接收 8 MiB").waitFor();
  assert.equal(await bar.getAttribute("aria-valuenow"), "77"); // step 13 of 16 starts at 88/114
  state.status.job.setup_progress = { phase: "services", label: "正在配置浏览器与终端" };
  await panel.getByRole("heading", { name: "正在配置浏览器与终端" }).waitFor();
  // A label the weights do not know keeps the step and the number.
  assert.equal(await bar.getAttribute("aria-valuenow"), "77");
  assert.equal(await panel.locator(".setup-transfer-bytes").textContent(), "第 13/16 步");
  await panel.getByRole("button", { name: "停止安装" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "取消" }).click();
  assert.equal(state.requests.filter(r => r.path === "/stop").length, 0);
  await page.setViewportSize({ width: 600, height: 600 });
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
  state.status.job = { ...state.status.job, running: false, error: "下载重试次数已用尽，未完成文件已保存" };
  await panel.getByRole("alert").waitFor();
  assert.match(await bar.getAttribute("class"), /\bfailed\b/, "the bar stays, in red");
  assert.equal(starts, 1);
  await panel.getByRole("button", { name: "继续安装" }).click();
  await panel.getByText("25 MiB / 100 MiB").waitFor();
  assert.equal(starts, 2);
  state.status.job = { ...state.status.job, running: false, error: "下载再次中断，未完成文件已保存" };
  await panel.getByRole("alert").waitFor();
  await panel.getByRole("button", { name: "继续安装" }).click();
  await panel.getByText("25 MiB / 100 MiB").waitFor();
  assert.equal(starts, 3);
  await panel.getByRole("button", { name: "停止安装" }).click();
  const stopped = page.waitForRequest("**/api/stop");
  await page.getByRole("dialog").getByRole("button", { name: "停止安装" }).click();
  await stopped;
  assert.deepEqual(errors, []);
  console.log("PASS: measured bytes and percent, unknown size, phase only, details, compact layout, cancel and retry.");
} finally { await browser.close(); }

{
  const {browser,page,state,errors} = await createWorkbench();
  try {
    state.status.job = {id:"mac-install",kind:"guest-install",running:true,message:"正在安装所选系统…",setup_progress:{system:"macos",operation:"download",phase:"image",label:"正在下载 macOS 系统镜像",received:8*1024**3,total:20*1024**3,bytes_per_second:26*1024**2}};
    const panel = page.getByRole("region",{name:"环境安装进度"});
    const bar = panel.getByRole("progressbar");
    // Bytes and rate share one line; the bar is the whole install and only
    // moves forward (setup-weight.mjs).
    const percent = async () => Number(await bar.getAttribute("aria-valuenow"));
    await panel.getByText("8 GiB / 20 GiB · 26 MiB/s",{exact:true}).waitFor();
    const downloading = await percent();
    assert.ok(downloading > 0 && downloading < 100, `download percent ${downloading}`);
    if (process.env.CAGE_SETUP_NATIVE_SCREENSHOT) await page.screenshot({path:process.env.CAGE_SETUP_NATIVE_SCREENSHOT,animations:"disabled"});
    await page.reload();
    await panel.getByText("8 GiB / 20 GiB · 26 MiB/s",{exact:true}).waitFor();
    assert.equal(await percent(), downloading);
    state.status.job.setup_progress = {...state.status.job.setup_progress,operation:"verify",label:"正在校验 macOS 系统镜像",received:0};
    await panel.getByRole("heading",{name:"正在校验 macOS 系统镜像"}).waitFor();
    const verifying = await percent();
    assert.ok(verifying >= downloading, `verify ${verifying} after download ${downloading}`);
    assert.equal(await panel.getByText(/MiB\/s/).count(),0);
    state.status.job.setup_progress = {system:"macos",phase:"packages",label:"正在安装 macOS 系统"};
    await panel.getByRole("heading",{name:"正在安装 macOS 系统"}).waitFor();
    assert.equal(await panel.locator('[aria-current="step"]').textContent(),"系统安装");
    assert.ok(await percent() >= verifying);
    await page.setViewportSize({width:375,height:812});
    await page.getByRole("button",{name:"收起侧栏",exact:true}).click();
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
    if (process.env.CAGE_SETUP_MOBILE_SCREENSHOT) await page.screenshot({path:process.env.CAGE_SETUP_MOBILE_SCREENSHOT,animations:"disabled"});
    state.status.job = {...state.status.job,running:false,error:"安装中断，原文件和磁盘已保留"};
    await panel.getByRole("alert").waitFor();
    let submitted;
    await page.route("**/api/start",route=>{
      submitted = route.request().postDataJSON();
      state.status.job = {...state.status.job,running:true,error:""};
      return route.fulfill({json:state.status.job});
    });
    const response = page.waitForResponse("**/api/start");
    await panel.getByRole("button",{name:"继续安装"}).click();
    await response;
    assert.equal(submitted.guest_system,"macos");
    assert.deepEqual(errors,[]);
    console.log("PASS: native image bytes, percent, measured rate, refresh, separate verification, install stage, 375px layout and native retry.");
  } finally {await browser.close();}
}

// The home page's install card: its failure's tools do what they say
// (button audit A1, cage-6d 12-12). Before, the card got no onTool and its
// tools did nothing.
{
  const {browser,page,state,errors} = await createWorkbench();
  try {
    state.status.job = {id:"setup-tools",kind:"setup",running:false,error:"代理出口不可用",message:"环境安装未完成",
      setup_progress:{phase:"packages",label:"正在安装系统软件",received:10,total:100},
      failure:{level:"error",stage:"安装系统软件",reason:"代理出口不可用",tools:["continue-install","settings:network"]}};
    const panel = page.getByRole("region",{name:"环境安装进度"});
    await panel.getByRole("alert").waitFor();
    // 网络代理 opens 设置 › 网络与代理.
    await panel.getByRole("button",{name:"网络代理",exact:true}).click();
    await page.locator(".settings-page").waitFor();
    await page.keyboard.press("Escape");
    await page.locator(".settings-page").waitFor({state:"detached"});
    // 继续安装 starts the environment again.
    const started = page.waitForRequest(request => new URL(request.url()).pathname === "/api/start");
    await panel.getByRole("button",{name:"继续安装",exact:true}).click();
    await started;
    assert.deepEqual(errors,[]);
    console.log("PASS: the home install card's failure tools call through: 网络代理 opens the settings, 继续安装 starts.");
  } finally {await browser.close();}
}

// The first use's install card ends with 完成, then 进入工作台 in the same
// place: a click on 完成 does nothing, and only the next one goes in.
{
  const {browser,page,state,errors} = await createWorkbench({
    initialization: {required:true,tracked:true}, waitForReady: false,
    beforeNavigate: async page => {
      await page.route("**/api/environment/storage",route=>route.fulfill({json:{directory:"/preview/cage-state",has_environment:false}}));
      await page.route("**/api/host/debian-mirrors",route=>route.fulfill({json:{decided:true}}));
    },
  });
  try {
    await page.route("**/api/start",route=>{
      state.status.job = {id:"setup-1",kind:"start",running:true,message:"正在安装…",setup_progress:{phase:"services",label:"正在配置浏览器与终端"}};
      return route.fulfill({json:state.status.job});
    });
    await page.getByRole("button",{name:"下一步：配置代理"}).click();
    await page.getByRole("button",{name:"下一步：安装",exact:true}).click();
    const panel = page.getByRole("region",{name:"环境安装进度"});
    await panel.getByRole("heading",{name:"正在配置浏览器与终端"}).waitFor();
    const {setup_progress,...job} = state.status.job;
    Object.assign(state.status,{ready:true,vm_running:true,network_open:true,job:{...job,running:false,message:"已完成"},
      safety:{gate:{mode:"open",until:new Date(Date.now()+3600000).toISOString()}}});
    const button = panel.locator(".setup-transfer-actions button");
    await panel.getByRole("button",{name:"完成",exact:true}).waitFor();
    const before = state.requests.filter(({method})=>method==="POST").length;
    assert.equal(await button.getAttribute("aria-disabled"),"true","完成 looks like a button to press");
    await button.evaluate(node=>{node.click();node.click();});
    await panel.getByRole("button",{name:"进入工作台",exact:true}).waitFor();
    assert.equal(state.requests.filter(({method})=>method==="POST").length,before,"a click on 完成 sent something");
    await panel.getByRole("button",{name:"进入工作台",exact:true}).click();
    await panel.waitFor({state:"detached"});
    assert.equal(state.requests.filter(({path,body})=>path==="/environment/initialization"&&body?.action==="complete").length,1);
    assert.deepEqual(errors,[]);
    console.log("PASS: the first use's card: 完成 takes no click, 进入工作台 goes in once.");
  } finally {await browser.close();}
}

// Windows 11 guests (VMConnect first-time setup) were removed upstream in #531
// (only Debian environments remain); their section went with them.
