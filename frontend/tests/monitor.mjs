import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { chromium } from "playwright";
import { checkMonitorPagination } from "./monitor-pagination.mjs";

const { origin, username, password, volume, phase } = JSON.parse(readFileSync(0, "utf8"));
const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || undefined });
const page = await browser.newPage({ignoreHTTPSErrors:true, viewport:{width:1440,height:950}});
page.setDefaultTimeout(9000);
const errors = [];
page.on("pageerror", e => errors.push(e.message));
const button = name => page.getByRole("button", {name, exact:true});
const nav = name => page.getByRole("link", {name,exact:true}).click();
const text = name => page.getByText(name,{exact:true}).first().waitFor();
const shot = async (name) => {
  if (process.env.DJFS_TEST_SCREENSHOTS)
    await page.screenshot({path: process.env.DJFS_TEST_SCREENSHOTS + "/" + name + ".png",fullPage:true});
};
try {
  await page.goto(origin);
  await page.locator('#login [name="Name"]').fill(username);
  await page.locator('#login [name="Password"]').fill(password);
  await button("登录").click();
  await nav("系统概览");
  await page.getByRole("progressbar",{name:"HTTPS 直达"}).waitFor();
  await text(volume);
  await shot("overview");
  await button("暂停自动刷新").click();
  await button("恢复自动刷新").click();
  await nav("元数据服务");
  await text("PostgreSQL 连接池");
  assert.ok((await page.locator(".data-table").innerText()).includes(volume));
  await shot("pools");
  await button("会话恢复").click();
  if (phase === "recovered") {
    await page.locator("td").filter({hasText:"已恢复"}).first().waitFor();
    assert.equal(await page.locator("tbody tr").count(),2);
    await shot("recovery");
    console.log("PASS recovered session list");
  } else {
    await button("RPC 性能").click();
    await text("GetAttr");
    await text("Lookup");
    await shot("rpc");
    await page.keyboard.press("/");
    assert.ok(await page.getByLabel("筛选 RPC 操作").evaluate(el => el === document.activeElement));
    await button("按累计请求排序").click();
    assert.equal(await page.getByLabel("RPC 排序依据").inputValue(), "Calls");
    await button("按累计请求排序").click();
    await page.locator('th[aria-sort="ascending"]').getByText("累计请求", {exact:false}).waitFor();
    const counts = await page.locator("tbody tr td:nth-child(2)").evaluateAll(
      cells => cells.map(c => Number(c.textContent.replaceAll(",", ""))));
    assert.deepEqual(counts, [...counts].sort((a,b)=>a-b));
    await page.emulateMedia({colorScheme:"dark"});
    await page.locator('html[data-theme="dark"]').waitFor();
    await page.getByLabel("筛选 RPC 操作").blur();
    await shot("dark-rpc");
    await button("切换到浅色模式").click();
    await page.locator('html[data-theme="light"]').waitFor();
    await button("切换到深色模式").click();
    await button("切换到跟随系统").click();
    await page.emulateMedia({colorScheme:"light"});
    await page.locator('html[data-theme="light"]').waitFor();
    await page.getByLabel("筛选 RPC 操作").fill("getattr");
    assert.equal(await page.locator("tbody tr").count(), 1);
    await page.getByLabel("RPC 排序依据").selectOption("P95MS");
    await nav("对象存储");
    await text("最近签发成功");
    await text(volume);
    await shot("storage");
    await nav("系统概览");
    await button("挂载客户端").click();
    await text("活跃挂载客户端");
    await text("HTTPS 直达");
    assert.equal(await button("详情与诊断").count(),2);
    await shot("sessions");
    await page.context().grantPermissions(["clipboard-read", "clipboard-write"], { origin });
    await page.getByLabel("全选本页").check();
    await button("批量复制 SID").click();
    const copied = await page.evaluate(() => navigator.clipboard.readText());
    assert.equal(new Set(copied.trim().split("\n")).size, 2);
    await page.getByLabel("筛选挂载客户端").fill("monitor-0");
    assert.equal(await page.locator("tbody tr").count(), 1);
    await page.getByLabel("筛选挂载客户端").clear();
    assert.equal(await page.locator("tbody input:checked").count(), 1);
    await shot("batch");
    await page.setViewportSize({width:390,height:844});
    await page.getByRole("checkbox", {name:"全选本页"}).check();
    assert.equal(await page.locator("tbody input:checked").count(), 2);
    assert.ok(await page.locator(".metric-table").evaluate(t => t.scrollWidth <= t.clientWidth + 1));
    await shot("mobile-sessions");
    await page.setViewportSize({width:1440,height:950});
    await button("取消选择").click();
    const client = page.locator("tbody tr").filter({hasText:"monitor-0"});
    await client.getByRole("button",{name:"详情与诊断"}).click();
    await text("打开文件数");
    for (const label of ["打开文件数","flock 锁","fcntl 锁记录"])
      assert.equal(await page.locator("dialog").getByText(label,{exact:true}).locator("..").locator("dd").textContent(),"1");
    await page.locator("dialog").getByText("挂载参数与重试").click();
    await text("数据库事务重试");
    await text("心跳间隔（秒）");
    await shot("session-detail");
    await button("关闭").click();
    await button("连接指南").click();
    await button("撤销 Token").click();
    assert.equal(await button("确认撤销").isDisabled(),true);
    await page.getByText("刚读取到 2 个活跃 RPC 挂载。确认前新接入的挂载也会中断。", {exact:true}).waitFor();
    await page.locator(".confirm-volume input").fill(volume);
    assert.equal(await button("确认撤销").isEnabled(),true);
    await page.keyboard.press("Escape");
    await page.keyboard.press("Control+k");
    const search = page.getByRole("combobox", {name:"快速导航"});
    await search.fill("监控记录");
    await shot("palette");
    await page.keyboard.press("Enter");
    await text("GetAttr");
    await text("客户端性能 · 最近五分钟");
    await shot("history");
    await page.setViewportSize({width:390,height:844});
    for (const [id,name,check] of [["overview","系统概览","文件系统与挂载"],["metadata","元数据服务","PostgreSQL 连接池"],["storage","对象存储","STS 凭证"]]) {
      await nav(name);
      await text(check);
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),name);
      assert.ok(await page.locator(".metric-table").evaluateAll(
        tables => tables.length > 0 && tables.every(t=> t.scrollWidth <= t.clientWidth + 1)), id);
      await shot("mobile-"+id);
      if (id === "metadata") {
        await button("RPC 性能").click();
        await text("GetAttr");
        await shot("mobile-rpc");
        await button("会话恢复").click();
        await text("最近成功恢复");
        await button("连接池").click();
      }
    }
    await checkMonitorPagination(browser, origin);
    console.log("PASS overview, pools, RPC filter and sort, STS, session locks, per-volume RPC and mobile layouts");
  }
  assert.deepEqual(errors,[]);
} catch (e) {
  await shot("failed");
  throw e;
} finally {
  await browser.close();
}
