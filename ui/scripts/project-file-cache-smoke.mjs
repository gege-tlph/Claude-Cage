import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const root = fileURLToPath(new URL("..", import.meta.url));
const vite = await createServer({root, configFile:`${root}/vite.config.js`, server:{host:"127.0.0.1",port:0}});
await vite.listen();
const url = `http://127.0.0.1:${vite.httpServer.address().port}`;
const screenshots = fileURLToPath(new URL("../../output/project-file-cache/", import.meta.url));
await mkdir(screenshots, {recursive:true});
const open = (platform, change) => createWorkbench({url,
  clientContext:{mode:"local",connection_id:"local",client_platform:platform,server_platform:platform,connection:{state:"disconnected"}},
  beforeNavigate:async (_page,state) => {
    Object.assign(state.status,{ready:true,vm_running:true});
    state.settings.project_file_cache = true;
    change?.(state);
  },
});
try {
  for (const platform of ["darwin","windows","linux"]) {
    // A Linux environment with the cache on: the button sits beside "添加项目".
    let {browser,page,state,errors} = await open(platform);
    try {
      const refresh = page.getByRole("button",{name:"刷新项目文件",exact:true});
      await refresh.waitFor();
      const add = page.getByRole("button",{name:"添加项目",exact:true});
      const [left,right] = [await refresh.boundingBox(), await add.boundingBox()];
      assert.ok(left.x + left.width <= right.x + 1 && Math.abs(left.y - right.y) < 2, "the refresh button is not directly left of the add button");
      await page.screenshot({path:`${screenshots}/${platform}-sidebar.png`});
      await refresh.click();
      await page.getByText("项目文件已刷新",{exact:true}).first().waitFor(); // also in the status announcer
      assert.equal(state.projectRefreshes,1);
      state.failRefresh = true;
      await refresh.click();
      await page.getByText("项目文件未能刷新，请稍后重试",{exact:true}).first().waitFor();
      assert.equal(state.projectRefreshes,1);
      assert.equal(await refresh.isEnabled(),true,"the button stays usable after a failure");
      // The setting is with the other general options and can be turned off.
      await openSettings(page);
      const toggle = page.getByRole("switch",{name:/项目文件缓存/});
      assert.equal(await toggle.isChecked(),true);
      await page.screenshot({path:`${screenshots}/${platform}-setting.png`});
      await toggle.uncheck();
      // Read at the next start (RESTART_TIME_SETTINGS): with the environment running, 应用并重启 asks first.
      await page.locator(".settings-submit-bar").getByRole("button", { name: "应用并重启", exact: true }).click();
      await page.getByRole("dialog", { name: "应用设置并重启环境？", exact: true }).getByRole("button", { name: "保存并重启", exact: true }).click();
      await page.locator(".settings-submit.open").waitFor({ state: "detached" });
      await page.getByRole("button",{name: "返回",exact:true}).click();
      await page.getByRole("region",{name:"设置",exact:true}).waitFor({state:"hidden"});
      assert.equal(state.settings.project_file_cache,false);
      await refresh.waitFor({state:"hidden"});
      assert.deepEqual(errors,[]);
    } finally { await browser.close(); }

    // Only the Debian environment is left (4129aa21: the macOS and Windows
    // guests, which read project files directly, are gone). A controller
    // that does not offer the cache (no project_file_cache in its settings)
    // gets no button and no setting.
    ({browser,page,state,errors} = await open(platform, state => { delete state.settings.project_file_cache; }));
    try {
      await page.getByRole("button",{name:"添加项目",exact:true}).waitFor();
      assert.equal(await page.getByRole("button",{name:"刷新项目文件",exact:true}).count(),0,"the refresh button without the cache");
      await openSettings(page);
      await page.getByRole("region",{name:"设置",exact:true}).waitFor();
      await page.getByRole("heading",{name:"键盘习惯",exact:true}).waitFor();
      assert.equal(await page.getByRole("switch",{name:/项目文件缓存/}).count(),0,"the cache setting without the controller's");
      assert.deepEqual(errors,[]);
    } finally { await browser.close(); }
  }
  console.log("project file cache smoke passed");
} finally {
  await vite.close();
}
