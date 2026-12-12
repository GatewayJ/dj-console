import assert from "node:assert/strict";

export async function checkGlobal(browser, fixture) {
  const {origin, username, password, volume} = fixture;
  const context = await browser.newContext();
  try {
    const page = await context.newPage();
    page.setDefaultTimeout(10000);
    const button = name => page.getByRole("button", {name, exact: true});
    const editor = page.locator("#config-json");
    const tab = name => page.locator("nav.tabs").getByRole("button", {name, exact: true});
    const failRead = (route) => route.fulfill({status: 503, json: {error: "暂时无法读取"}});
    await page.route("**/api/session", failRead, {times: 1});
    await page.goto(origin);
    await page.getByRole("heading", {name: "无法读取登录状态"}).waitFor();
    assert.equal(await page.locator("#login").count(), 0);
    await button("重试").click();
    await page.locator('#login [name="Name"]').fill(username);
    await page.locator('#login [name="Password"]').fill(password);
    await button("登录").click();
    await page.locator(".volume-heading").getByRole("heading", {name: volume, exact: true}).waitFor();
    console.log("PASS session outage, retry, unauthenticated response and login");

    const workDir = "/ui-review-directory";
    await tab("目录").click();
    await button("新建目录").click();
    const dialog = page.getByRole("dialog");
    await dialog.locator('[name="Path"]').fill(workDir);
    await dialog.getByRole("button", {name: "提交任务"}).click();
    await page.getByRole("row").filter({hasText: "新建目录"}).getByText("完成", {exact: true}).waitFor();
    await tab("目录").click();
    await button(workDir.slice(1) + "/").click();
    const deepLink = page.url();
    assert.equal(new URLSearchParams(new URL(deepLink).hash.split("?")[1]).get("directory"), workDir);
    await tab("维护").click();
    await page.goBack();
    await page.locator('nav[aria-label="目录路径"]').getByText(workDir.slice(1), {exact: true}).waitFor();
    await page.reload();
    await page.locator('nav[aria-label="目录路径"]').getByText(workDir.slice(1), {exact: true}).waitFor();
    assert.equal(page.url(), deepLink);
    const shared = await context.newPage();
    await shared.goto(deepLink);
    await shared.locator('nav[aria-label="目录路径"]').getByText(workDir.slice(1), {exact: true}).waitFor();
    await shared.goto(origin + "/#files?volume=missing-volume&tab=maintenance");
    await shared.getByRole("alert").filter({hasText: "missing-volume 不可访问"}).waitFor();
    assert.equal(await shared.locator(".volume-heading").count(), 0);
    await shared.getByRole("button", {name: volume + " · team-alpha", exact: true}).click();
    await shared.locator(".volume-heading").waitFor();
    await shared.close();
    console.log("PASS shared volume directory link, history and refresh");

    await page.route("**/api/config", failRead, {times: 1});
    await page.locator('#global-nav a[href="#config"]').click();
    await button("重新读取配置").click();
    await editor.waitFor();
    const original = await editor.inputValue();
    const submitted = original + "\n";
    await editor.fill(submitted);
    const leave = page.waitForEvent("dialog");
    await page.evaluate(() => setTimeout(() => location.reload(), 0));
    const warning = await leave;
    assert.equal(warning.type(), "beforeunload");
    await warning.dismiss();
    assert.ok(await editor.inputValue() === submitted, "draft survived cancelled reload");

    let writes = 0;
    const configRoute = async route => {
      if (route.request().method() === "PUT") {
        writes++;
        await route.continue();
      } else if (writes) {
        await failRead(route);
      } else {
        await route.continue();
      }
    };
    await page.route("**/api/config", configRoute);
    await button("保存并重新加载").click();
    await page.getByText("配置已保存并生效。", {exact: true}).waitFor();
    await button("重新读取配置").waitFor();
    assert.ok(await editor.inputValue() === submitted, "saved text retained during read failure");
    const stored = await (await context.request.get(origin + "/api/config")).json();
    assert.ok(stored.text === submitted, "server saved exactly the submitted text");
    await page.unroute("**/api/config", configRoute);
    await button("重新读取配置").click();
    await page.getByText("配置已生效", {exact: true}).waitFor();
    assert.equal(writes, 1);
    console.log("PASS configuration load retry, unsaved draft warning, successful save and failed readback");

    await editor.fill(original);
    let releaseSave, markStarted;
    const permit = new Promise(resolve => { releaseSave = resolve; });
    const started = new Promise(resolve => { markStarted = resolve; });
    await page.route("**/api/config", async route => {
      if (route.request().method() === "PUT") { markStarted(); await permit; }
      await route.continue();
    });
    await button("保存并重新加载").click();
    await started;
    await page.locator('#global-nav a[href="#operations"]').click();
    const persisted = page.waitForResponse(r => r.url().endsWith("/api/config") && r.request().method() === "PUT");
    releaseSave();
    assert.ok((await persisted).ok());
    await page.locator('#global-nav a[href="#config"]').click();
    await page.getByText("配置已生效", {exact:true}).waitFor();
    assert.ok(await button("保存并重新加载").isDisabled());
    assert.ok(await editor.inputValue() === original);
    console.log("PASS config save remains attached to its draft across navigation");

    await page.goto(origin + "/#files?volume=ui-unavailable&tab=connection");
    const root = origin + "/api/volumes/ui-unavailable";
    assert.equal((await context.request.get(root + "/mount-guide?mode=token")).status(), 422);
    assert.equal((await (await context.request.get(root + "/connection")).json()).canEdit, true);
    await button("编辑连接").click();
    await dialog.locator('[name="MetaURL"]').waitFor();
    console.log("PASS edit registration while the volume database is unavailable");
  } finally {
    await context.close();
  }
}
