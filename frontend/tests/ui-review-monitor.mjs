import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const schema = JSON.parse(readFileSync(new URL("../../internal/console/schema-model.json", import.meta.url)));
const button = (page, name) => page.getByRole("button", { name, exact: true });
const volumes = [{ Name: "alpha", Tenant: "sample", Engine: "postgres" }];
const sampleTime = "2026-12-12T01:00:00Z";
const overview = {
  SampledAt: sampleTime, Status: "online", Mounts: { Active: 0, Recovering: 0, STS: {} },
  Metadata: { Operations: [], Pools: [] },
};

async function checkSessionsAndHistory(page, origin) {
  const sessions = Array.from({ length: 52 }, (_, i) => ({
    Sid: i + 1, HostName: "client-" + (i + 1), MountPoint: "/mount/" + (i + 1),
  }));
  let historyReads = 0, performanceReads = 0, submitted;
  await page.route("**/api/**", async route => {
    const { pathname, searchParams } = new URL(route.request().url());
    let json;
    switch (pathname) {
      case "/api/session": json = { Name: "tester" }; break;
      case "/api/volumes": json = volumes; break;
      case "/api/monitoring":
        if (searchParams.get("view") === "summary") json = overview;
        else json = { SampledAt: sampleTime, Status: "online", Sessions: [], Operations: [] };
        break;
      case "/api/volumes/alpha/status": json = { Setting: {}, Stat: {}, Sessions: sessions }; break;
      case "/api/volumes/alpha/session": json = sessions.find(s => s.Sid === Number(searchParams.get("sid"))); break;
      case "/api/volumes/alpha/connection": json = { host: "client-52", localMount: "/mount/52" }; break;
      case "/api/volumes/alpha/mount-guide": json = { Mode: "token", Targets: [] }; break;
      case "/api/volumes/alpha/jobs": submitted = route.request().postDataJSON(); json = { id: "job" }; break;
      case "/api/jobs": json = []; break;
      case "/api/volumes/alpha/history": historyReads++; json = [[1760000000, historyReads, 2, 0]]; break;
      case "/api/volumes/alpha/performance":
        performanceReads++;
        json = {
          enabled: true, sampledAt: new Date(Date.parse(sampleTime) + performanceReads * 60000).toISOString(),
          values: { ops: performanceReads },
        };
        break;
      default: throw new Error("Unexpected request " + pathname);
    }
    await route.fulfill({ json });
  });
  await page.goto(origin + "/#overview");
  const channelHelp = "元数据修改、文件锁和 STS 凭证请求经过 Console。客户端直接读写对象存储中的文件内容。";
  for (const name of ["元数据服务", "系统概览"]) {
    await page.getByRole("link", { name, exact: true }).click();
    await page.getByRole("heading", { level: 1, name, exact: true }).waitFor();
    await page.getByRole("heading", { name: "元数据读取通道", exact: true }).waitFor();
    await page.getByText(channelHelp, { exact: true }).waitFor();
  }
  await page.getByRole("link", { name: "选择文件系统" }).click();
  await page.getByRole("heading", { name: "卷配置" }).waitFor();
  await page.getByRole("link", { name: "系统概览", exact: true }).click();
  await button(page, "查看 alpha 的连接指南").click();
  await page.waitForFunction(() => document.querySelector('nav[aria-label="卷功能"] [aria-current]')?.textContent.trim() === "连接指南");

  await button(page, "挂载客户端").click();
  const filter = page.getByRole("searchbox", { name: "筛选挂载客户端" });
  await filter.fill("client-");
  await button(page, "下一页").click();
  await page.getByLabel("选择 51", { exact: true }).check();
  await page.getByLabel("选择 52", { exact: true }).check();
  sessions.splice(50, 1);
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith("/alpha/status")),
    button(page, "更新列表").click(),
  ]);
  await page.getByText("共 51 条 · 第 2 / 2 页").waitFor();
  assert.equal(await filter.inputValue(), "client-");
  assert(await page.getByLabel("选择 52", { exact: true }).isChecked());
  assert.equal(await page.locator(".batch b").textContent(), "1");
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith("/alpha/status")),
    button(page, "刷新").click(),
  ]);
  await page.getByText("共 51 条 · 第 2 / 2 页").waitFor();
  assert(await page.getByLabel("选择 52", { exact: true }).isChecked());
  await button(page, "详情与诊断").click();
  await button(page, "卸载服务器挂载点").click();
  const confirmation = page.getByRole("dialog");
  for (const expected of ["alpha", "client-52", "/mount/52", "SID 52"]) {
    assert((await confirmation.innerText()).includes(expected), expected);
  }
  await button(page, "卸载此挂载点").click();
  await confirmation.waitFor({ state: "hidden" });
  assert.deepEqual(submitted, { Op: "server-umount", SID: 52 });

  await page.clock.install();
  await button(page, "监控记录").click();
  const timestamp = page.getByText(/查询时间 .*每分钟更新/);
  await timestamp.waitFor();
  const firstTimestamp = await timestamp.textContent();
  await page.getByText("1.0", { exact: true }).waitFor();
  await page.clock.fastForward(61_000);
  await page.getByText("2.0", { exact: true }).waitFor();
  assert.notEqual(await timestamp.textContent(), firstTimestamp);
  assert.equal(historyReads, 2);
  assert.equal(performanceReads, 2);
}

async function checkTablePreview(page, origin) {
  let revision = "v1", removed = false, transient = false;
  const requests = [];
  await page.route("**/api/**", async route => {
    const { pathname } = new URL(route.request().url());
    let json, status = 200;
    if (pathname === "/api/session") json = { Name: "tester" };
    else if (pathname === "/api/volumes") json = volumes;
    else if (pathname === "/api/schema") {
      json = { model: schema, consoleDatabase: "console", catalog: "console.entries", volumeDatabase: "default_db" };
    } else if (pathname === "/api/schema/node/rows") {
      json = {
        Database: "other_db", Schema: "tenant", Table: "jfs_custom_node",
        Columns: ["inode", "data"], PrimaryKey: ["inode"], Types: ["bigint", "text"],
        Rows: removed ? [] : [["7", "example"]], More: false,
      };
    } else if (pathname === "/api/schema/node/cell") {
      const req = route.request().postDataJSON();
      requests.push(req);
      if (removed) { status = 404; json = { error: "记录已移除" }; }
      else if (transient) { status = 503; json = { error: "服务暂时不可用" }; }
      else if (req.Version && req.Version !== revision) { status = 409; json = { error: "这条记录已更新" }; }
      else json = {
        Version: revision, Format: "text", Unit: "字符", Total: 8,
        Next: req.Offset ? 8 : 4, Value: revision + "-" + (req.Offset ? "last" : "first"),
      };
    } else throw new Error("Unexpected request " + pathname);
    await route.fulfill({ status, json });
  });
  await page.goto(origin + "/#schema");
  const tableCount = schema.tables.length;
  await page.getByText(`图中展示 Console 卷登记表和 ${tableCount} 张 JuiceFS 卷元数据表。`, { exact: true }).waitFor();
  assert.equal(await page.locator("svg [data-table]").count(), tableCount + 1);
  await page.locator('[data-table="node"]').click();
  await button(page, "预览表数据").click();
  await page.getByRole("dialog", { name: "other_db.tenant.jfs_custom_node · 数据预览" }).waitFor();
  await button(page, "查看 data 字段详情").click();
  await page.getByRole("dialog", { name: "other_db.tenant.jfs_custom_node.data · 字段详情" }).waitFor();
  await page.getByText("v1-first").waitFor();
  transient = true;
  await button(page, "下一段").click();
  await button(page, "重新读取").waitFor();
  transient = false;
  revision = "v2";
  await button(page, "重新读取").click();
  await button(page, "从头读取新版").click();
  await page.getByText("v2-first").waitFor();
  assert.deepEqual(requests.map(({ Offset, Version }) => [Offset, Version]),
    [[0, ""], [4, "v1"], [4, "v1"], [0, ""]]);
  await button(page, "下一段").click();
  await page.getByText("v2-last").waitFor();
  removed = true;
  await button(page, "上一段").click();
  await button(page, "返回并刷新表格").click();
  await page.getByText("该表暂无记录。").waitFor();
}

export async function checkMonitor(browser, origin) {
  for (const check of [checkSessionsAndHistory, checkTablePreview]) {
    const page = await browser.newPage({ ignoreHTTPSErrors: true });
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    try {
      await check(page, origin);
      assert.deepEqual(errors, []);
    } finally {
      await page.close();
    }
  }
}
