import { checkLayouts } from "./layout.mjs";
import { cliTools } from "../src/volumes/cliTools.js";
// The smoke fixture supplies a temporary PostgreSQL database, volume and administrator.
import { bytes } from "../src/format.js";
import { chromium } from "playwright";
import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
const { origin, username, password, meta, metaPassword, volume } = JSON.parse(
  readFileSync(0, "utf8"),
);
const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || undefined,
});
try {
  const page = await browser.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const button = (label, root = page) =>
    root.getByRole("button", { name: label, exact: true });
  const click = (label, root) => button(label, root).click();
  const dialog = page.getByRole("dialog");
  const heading = (label) =>
    page.getByRole("heading", { name: label, exact: true }).waitFor();
  const tab = (label) => click(label, page.locator(".tabs"));
  await page.goto(origin);
  const loginPassword = page.getByLabel("密码", { exact: true });
  assert.equal(await loginPassword.getAttribute("type"), "password");
  assert.equal(
    await loginPassword.getAttribute("autocomplete"),
    "current-password",
  );
  await click("显示密码");
  assert.equal(await loginPassword.getAttribute("type"), "text");
  await click("隐藏密码");
  assert.equal(await loginPassword.getAttribute("type"), "password");
  await page.locator('#login [name="Name"]').fill(username);
  await page.locator('#login [name="Password"]').fill(password);
  await click("登录");
  await heading("文件系统");
  await page.getByRole("link", {name: "API 文档"}).click();
  await page.locator("#swagger-ui .info .title").filter({hasText: "DriveJFS Console API"}).waitFor();
  await page.locator('.opblock-tag[data-tag="会话"]').click();
  await page.getByRole("button", {name: /读取当前账号/}).click();
  await button("Try it out").click();
  await button("Execute").click();
  await page.locator(".live-responses-table .response-col_status").filter({hasText:"200"}).waitFor();
  await page.goto(origin);
  await heading("文件系统");
  await click("创建或接入文件系统");
  await click("初始化 PostgreSQL + S3 卷", dialog);
  const newName = dialog.getByLabel("JuiceFS 卷名");
  await newName.fill("v".repeat(41));
  assert.equal(await newName.evaluate((el) => el.validity.patternMismatch), true);
  await newName.fill("preview-volume");
  assert.equal(await dialog.locator('[name="AccountMode"]').isVisible(), false);
  await dialog.getByText("高级设置 · 数据库账号和直连权限").click();
  await page.waitForFunction(() =>
    Boolean(document.querySelector('[name="MountPassword"]')?.value),
  );
  assert.equal(await dialog.locator('[name="MountPassword"]').getAttribute("type"), "password");
  const write = dialog.getByLabel("写入文件");
  const quota = dialog.getByLabel("管理目录配额");
  assert.ok(await write.isChecked());
  assert.equal(await quota.isChecked(), false);
  await quota.check();
  await write.uncheck();
  assert.ok(await quota.isEnabled());
  assert.ok(await quota.isChecked());
  const account = dialog.getByLabel("元数据库账号模式");
  assert.equal(await account.inputValue(), "independent");
  // Inspect the browser payload in each mode without provisioning on this fixture's mock endpoints.
  let submission;
  const capture = async route => {
    submission = route.request().postDataJSON();
    await route.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: "form test" }) });
  };
  await dialog.getByLabel("卷容量上限（GiB）").fill("5");
  await dialog.getByLabel("inode 数量上限").fill("100000");
  await dialog.getByLabel("回收站保留天数").fill("0");
  await dialog.getByLabel("数据压缩算法").selectOption("zstd");
  await dialog.getByLabel("数据块大小").selectOption({ label: "1 MiB" });
  await dialog.getByLabel("启用 POSIX ACL", { exact: false }).check();
  const formatOptions = { Capacity: 5, Inodes: 100000, TrashDays: 0, Compression: "zstd", BlockSizeKiB: 1024, EnableACL: true };
  await page.route("**/api/volumes", capture);
  await click("提交初始化", dialog);
  await dialog.getByText("form test").waitFor();
  assert.equal(submission.AccountMode, "independent");
  assert.deepEqual(submission.FormatOptions, formatOptions);
  assert.equal(submission.MountAccess, "read-only");
  assert.ok(submission.DirectoryQuota && submission.PasswordTicket);
  await account.selectOption("shared");
  assert.equal(await dialog.locator('[name="MountPassword"], [name="WriteFiles"], [name="DirectoryQuota"]').count(), 0);
  await click("提交初始化", dialog);
  await dialog.getByText("form test").waitFor();
  assert.equal(submission.AccountMode, "shared");
  assert.deepEqual(submission.FormatOptions, formatOptions);
  for (const field of ["MountAccess", "DirectoryQuota", "PasswordTicket"]) assert.ok(!(field in submission));
  await page.unroute("**/api/volumes", capture);
  await click("取消", dialog);
  await click("创建或接入文件系统");
  await click("接入已有 JuiceFS 卷", dialog);
  const existingName = dialog.locator('[name="Name"]');
  await existingName.waitFor();
  assert.equal(await dialog.locator('[name="Endpoint"]').count(), 0);
  for (const length of [40, 41, 63, 64]) {
    await existingName.fill("v".repeat(length));
    assert.equal(await existingName.evaluate((el) => el.validity.patternMismatch), length > 63);
  }
  await existingName.fill(volume);
  await dialog.locator('[name="Tenant"]').fill("test-team");
  await dialog.locator('[name="MetaURL"]').fill(meta);
  await dialog.locator('[name="Password"]').fill(metaPassword);
  await click("验证并接入", dialog);
  await heading("卷配置");
  await checkLayouts(page);
  await heading("卷配置");
  const volumeSearch = page.getByRole("searchbox", { name: "搜索卷名或租户" });
  await volumeSearch.fill("missing-volume");
  await page.getByText("没有匹配的卷", { exact: true }).waitFor();
  await volumeSearch.fill("test-team");
  await page.locator("aside .volume.chosen").waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  assert.equal(await page.getByRole("combobox", { name: "文件系统", exact: true }).inputValue(), volume);
  await page.getByRole("combobox", { name: "卷功能", exact: true }).selectOption("browse");
  await heading("目录浏览");
  await page.setViewportSize({ width: 1280, height: 800 });
  await tab("目录");
  await click("新建目录");
  await dialog.locator('[name="Path"]').fill("/ui-files");
  await click("提交任务", dialog);
  await heading("最近 100 条操作");
  await page
    .locator("tr")
    .filter({ hasText: "新建目录" })
    .getByText("完成", { exact: true })
    .waitFor();
  await tab("目录");
  await click("ui-files/");
  await page.getByRole("navigation", { name: "目录路径" }).getByRole("button", { name: "根目录" }).click();
  await click("ui-files/");
  await click("上传文件");
  await dialog.locator("input[type=file]").setInputFiles({
    name: "hello.txt",
    mimeType: "text/plain",
    buffer: Buffer.from("shared file"),
  });
  await click("上传", dialog);
  await page.getByRole("cell", { name: "hello.txt", exact: true }).waitFor();
  await page.getByLabel("筛选本页文件").fill("not-present");
  await page.getByText("本页没有匹配的文件或目录").waitFor();
  await page.getByLabel("筛选本页文件").clear();
  await click("操作", page.getByRole("row").filter({ hasText: "hello.txt" }));
  const download = dialog.getByRole("link", { name: "下载文件" });
  const [file] = await Promise.all([
    page.waitForEvent("download"),
    download.click(),
  ]);
  assert.equal(file.suggestedFilename(), "hello.txt");
  assert.equal(readFileSync(await file.path(), "utf8"), "shared file");
  await click("移动或重命名", dialog);
  await dialog.locator('[name="Destination"]').fill("/ui-files/renamed.txt");
  await click("提交任务", dialog);
  await page
    .locator("tr")
    .filter({ hasText: "移动或重命名" })
    .getByText("完成", { exact: true })
    .waitFor();
  await tab("目录");
  await page.getByRole("cell", { name: "renamed.txt", exact: true }).waitFor();
  await click("文件工具");
  await dialog.getByLabel("文件操作").selectOption("info");
  await dialog.getByLabel("卷内路径").fill("/ui-files/renamed.txt");
  await click("查询", dialog);
  await dialog.locator("pre").waitFor();
  assert.equal(
    JSON.parse(await dialog.locator("pre").textContent()).Length,
    11,
  );
  await click("关闭", dialog);
  await tab("CLI 工具");
  await heading("djfs CLI 工具");
  const menu = page.getByLabel("命令", { exact: true });
  await menu.locator("option").first().waitFor({ state: "attached" });
  const installed = await menu
    .locator("option")
    .evaluateAll((options) => options.map((option) => option.value));
  assert.deepEqual(installed.sort(), Object.keys(cliTools).sort());
  await page.getByLabel("命令", { exact: true }).selectOption("sync");
  await page.getByRole("button", { name: "同步目录" }).waitFor();
  await tab("目录");
  const [summary] = await Promise.all([
    page.waitForResponse((r) => new URL(r.url()).pathname.endsWith("/summary")),
    click("目录统计"),
  ]);
  const report = await summary.json();
  assert.ok(report.Files >= 1 && report.Dirs >= 1, "SDK summary");
  const summaryRow = dialog.locator("tbody tr").first();
  await summaryRow.waitFor();
  assert.deepEqual(await summaryRow.locator("td").allTextContents(), [
    report.Path,
    bytes(report.Size),
    String(report.Files),
    String(report.Dirs),
  ]);
  await click("关闭", dialog);
  async function submitOperation(label, fields = {}) {
    await click(label);
    for (const [key, value] of Object.entries(fields))
      await dialog.locator('[name="' + key + '"]').fill(value);
    await click("提交任务", dialog);
    await dialog.waitFor({ state: "hidden" });
  }
  await tab("卷变更");
  assert.ok(await button("读取变更日志").isDisabled());
  await submitOperation("启用变更日志", { Confirm: volume });
  await button("关闭变更日志").waitFor();
  await submitOperation("关闭变更日志", { Confirm: volume });
  await button("启用变更日志").waitFor();
  assert.ok(await button("读取变更日志").isDisabled());

  await tab("维护");
  const card = (title) =>
    page
      .locator(".tool")
      .filter({ has: page.getByRole("heading", { name: title, exact: true }) });
  await submitOperation("启用 POSIX ACL", { Confirm: volume });
  await card("POSIX ACL").getByText("已启用", { exact: true }).waitFor();
  assert.equal(await button("启用 POSIX ACL", card("POSIX ACL")).count(), 0);
  await button("查看报告", card("POSIX ACL")).waitFor();
  await submitOperation("关闭回收站", { Confirm: volume });
  await card("回收站").getByText("已关闭", { exact: true }).waitFor();
  await submitOperation("启用回收站", { TrashDays: "3" });
  await card("回收站").getByText("已启用 · 保留 3 天").waitFor();
  await submitOperation("检查文件一致性");
  const check = card("检查文件一致性");
  await check.getByText("完成", { exact: true }).waitFor();
  await check.getByText(/最近执行.*\d{4}/).waitFor();
  await tab("配额");
  await submitOperation("启用用户及用户组配额统计", { Confirm: volume });
  await submitOperation("关闭用户及用户组配额统计", { Confirm: volume });
  await button("启用用户及用户组配额统计").waitFor();
  console.log(
    "PASS browser feature toggles, irreversible ACL and last maintenance result",
  );
  for (const [label, title] of [
    ["配额", "目录配额"],
    ["挂载客户端", "活跃挂载客户端"],
    ["备份与恢复", "元数据备份"],
    ["卷变更", "卷元数据变更"],
    ["维护", "维护操作"],
    ["监控记录", "本次运行的最近 96 次容量采样"],
    ["连接指南", "挂载连接"],
  ]) {
    await tab(label);
    await heading(title);
  }
  // This local file volume has no STS. Reading credentials requires an
  // explicit switch to the direct guide.
  await page.getByText("Token 挂载需要 S3 存储").waitFor();
  assert.equal(await page.locator(".guide-password input").count(), 0);
  await click("查看数据库直连指南（含数据库凭证）");
  await page.locator("#guide-target").selectOption({ label: "服务器本机" });
  await click("显示直连命令");
  await page.locator(".guide-command pre").waitFor();
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"], { origin });
  await click("复制直连命令（可能含凭证）");
  assert.ok(
    (await page.evaluate(() => navigator.clipboard.readText())) ===
      (await page.locator(".guide-command pre").textContent()),
    "copied mount command matches the displayed command",
  );
  assert.ok(
    (await page.locator(".guide-password input").inputValue()) === metaPassword,
    "guide password",
  );
  await page.getByRole("link", { name: "配置文件" }).click();
  const editor = page.locator("#config-json");
  const original = await editor.inputValue();
  await page.getByText("配置字段说明", {exact:true}).click();
  await click("复制 DJFS_READ_LISTEN 示例");
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), "DJFS_READ_LISTEN=192.0.2.10:19121");
  await editor.fill('{"password": temporary_invalid_value}');
  assert.ok(await button("保存并重新加载").isDisabled());
  assert.ok(!(await page.locator("#json-feedback").innerText()).includes("temporary_invalid_value"));
  await editor.fill('{"precision":9007199254740993}');
  await click("格式化 JSON");
  assert.ok((await editor.inputValue()).includes("9007199254740993"));
  await editor.fill(original + "\n");
  await page.getByRole("link", { name: "元数据 ER 图" }).click();
  await page.locator(".er-map").waitFor();
  assert.equal(await page.locator(".er-node").count(), 22);
  await click("展开全部字段");
  assert.equal(await page.locator(".svg-field").count(), 94);
  await page.getByRole("searchbox").fill("retired_endpoint");
  await page.locator(".matches button").first().click();
  await heading("console.catalog");
  const node = page
    .locator("svg")
    .getByRole("button", { name: "jfs_node", exact: true });
  await node.focus();
  await page.keyboard.press("Enter");
  await heading("jfs_node");
  await page.setViewportSize({ width: 390, height: 844 });
  assert.ok(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    "mobile ER layout",
  );
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.getByRole("link", { name: "配置文件" }).click();
  assert.ok(
    (await editor.inputValue()) === original + "\n",
    "retained config draft",
  );
  await editor.focus();
  await page.keyboard.press("Control+s");
  await page.getByText("配置已保存并生效。", { exact: true }).waitFor();
  await click("从磁盘重新加载");
  await page.getByText("已加载磁盘配置。", { exact: true }).waitFor();
  await page.getByRole("link", { name: "文件系统", exact: true }).click();
  await tab("概况");
  const uuid = await page
    .getByRole("row")
    .filter({ hasText: "文件系统 UUID" })
    .locator("td")
    .last()
    .innerText();
  assert.match(uuid, /^[0-9a-f-]{36}$/i);
  await tab("维护");
  // Use the disposable fixture only. A well-formed mismatched UUID reaches the CLI.
  await submitOperation("销毁文件系统", {
    UUID: "00000000-0000-0000-0000-000000000000",
    Confirm: volume,
  });
  await page
    .getByRole("row")
    .filter({ hasText: "销毁文件系统" })
    .getByText("失败", { exact: true })
    .waitFor();
  await page
    .locator("aside .volume.chosen")
    .filter({ hasText: volume })
    .waitFor();
  await tab("维护");
  await submitOperation("销毁文件系统", { UUID: uuid, Confirm: volume });
  await page.getByText("当前账号尚无可访问的卷").waitFor();
  assert.equal(await page.locator("aside .volume").count(), 0);
  await page.getByRole("link", { name: "操作记录", exact: true }).click();
  await page.getByRole("searchbox").fill(volume);
  await click("查询");
  const destroys = page
    .getByRole("row")
    .filter({ hasText: "销毁文件系统" })
    .filter({ hasText: volume });
  await destroys.getByText("完成", { exact: true }).waitFor();
  await destroys.getByText("失败", { exact: true }).waitFor();
  await page.getByLabel("本页状态").selectOption("failed");
  assert.equal(await destroys.count(), 1);
  await page.getByLabel("全选本页").check();
  await click("批量复制任务 ID");
  await page.getByText(/已复制 [1-9][0-9]* 项/).first().waitFor();
  await click("取消选择");
  await page.getByLabel("本页状态").selectOption("");
  for (const width of [1280, 390, 320]) {
    await page.setViewportSize({ width, height: 800 });
    const bounds = await page.locator(".filter-bar").evaluate(form => {
      const input = form.querySelector("input").getBoundingClientRect();
      const submit = form.querySelector('[type="submit"]').getBoundingClientRect();
      return [Math.abs(input.top - submit.top), Math.abs(input.bottom - submit.bottom)];
    });
    assert.ok(bounds.every(distance => distance <= 1), "filter controls share both edges");
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  }
  await click("重置");
  assert.equal(await page.getByRole("searchbox").inputValue(), "");
  console.log(
    "PASS failed destroy retained its connection, successful destroy removed the last volume and preserved both audit records",
  );
  await click("退出");
  await heading("登录控制台");
  assert.deepEqual(errors, []);
  console.log(
    "PASS browser login, preview, attach, file create/upload/download/rename, all volume tabs, config reload, ER search and logout",
  );
} finally {
  await browser.close();
}
