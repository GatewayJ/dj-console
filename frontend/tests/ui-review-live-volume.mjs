import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";

export async function checkLiveVolume(browser, { origin, username, password, volume }) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true, acceptDownloads: true });
  let deliverResponse;
  try {
    await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin });
    const page = await context.newPage();
    page.setDefaultTimeout(15000);
    const button = (name, scope = page) => scope.getByRole("button", { name, exact: true });
    const tab = name => button(name, page.getByRole("navigation", { name: "卷功能" })).click();
    await page.goto(origin);
    await page.locator('#login [name="Name"]').fill(username);
    await page.locator('#login [name="Password"]').fill(password);
    await button("登录").click();
    await page.locator(".volume-heading h2").filter({ hasText: volume }).waitFor();

    await tab("连接指南");
    await button("查看数据库直连指南（含数据库凭证）").click();
    await page.locator("#guide-target").selectOption({ label: "服务器本机" });
    const secret = page.locator(".guide-password input");
    const command = page.locator(".guide-command pre");
    assert.equal(await secret.getAttribute("type"), "password");
    assert.equal(await command.count(), 0);
    await button("显示挂载密码").click();
    assert.equal(await secret.getAttribute("type"), "text");
    await button("隐藏挂载密码").click();
    await button("显示直连命令").click();
    await command.waitFor();
    // Compare inside the browser so assertion messages cannot print credentials.
    assert.ok(await page.evaluate(() => {
      const value = document.querySelector(".guide-password input").value;
      return value.length > 0 && document.querySelector(".guide-command pre").textContent.includes(value);
    }), "the displayed command contains the disposable volume credential");
    await button("复制直连命令（可能含凭证）").click();
    await page.getByText("已复制到剪贴板", { exact: true }).waitFor();
    assert.ok(await page.evaluate(async () => {
      const copied = await navigator.clipboard.readText();
      await navigator.clipboard.writeText("");
      return copied === document.querySelector(".guide-command pre").textContent;
    }), "clipboard matches the real generated command");
    await button("隐藏直连命令").click();
    assert.equal(await command.count(), 0);
    console.log("PASS direct database guide hides credentials and shows and copies the real mount command on request");

    await tab("目录");
    const filename = "browser-upload-" + randomUUID() + ".bin";
    const original = Buffer.from([0, 255, 1, 128, 10, 42]);
    const dialog = page.getByRole("dialog");
    const isFileURL = url => url.pathname === "/api/volumes/" + encodeURIComponent(volume) + "/files"
      && url.searchParams.get("path") === "/" + filename;
    const isUpload = response => response.request().method() === "POST" && isFileURL(new URL(response.url()));
    async function chooseUpload(bytes) {
      await button("上传文件").click();
      await dialog.getByLabel("选择文件").setInputFiles({ name: filename, mimeType: "application/octet-stream", buffer: bytes });
      assert.equal(await dialog.locator('[name="replace"]').inputValue(), "no");
    }
    await chooseUpload(original);
    // Forward the actual bytes to Console. Hold only its response while checking the in-flight UI.
    const release = new Promise(done => { deliverResponse = done; });
    await page.route(isFileURL, async route => {
      const response = await route.fetch();
      try {
        await release;
        await route.fulfill({ response });
      } finally {
        await response.dispose();
      }
    }, { times: 1 });
    const uploaded = page.waitForResponse(isUpload);
    await button("上传", dialog).click();
    await button("正在上传…", dialog).waitFor();
    assert.ok(await button("正在上传…", dialog).isDisabled());
    assert.ok(await button("取消", dialog).isDisabled());
    assert.ok(await dialog.locator('input[type="file"]').isDisabled());
    assert.ok(await dialog.locator('[name="replace"]').isDisabled());
    await page.keyboard.press("Escape");
    assert.ok(await dialog.isVisible(), "upload dialog stays open until Console responds");
    deliverResponse();
    assert.ok((await uploaded).ok(), "real upload succeeded");
    await dialog.waitFor({ state: "hidden" });
    const fileRow = page.getByRole("row").filter({ hasText: filename });
    await fileRow.waitFor();

    async function checkDownload() {
      await button("操作", fileRow).click();
      const [download] = await Promise.all([
        page.waitForEvent("download"),
        dialog.getByRole("link", { name: "下载文件" }).click(),
      ]);
      try {
        assert.equal(download.suggestedFilename(), filename);
        const chunks = [];
        for await (const chunk of await download.createReadStream()) chunks.push(chunk);
        assert.deepEqual(Buffer.concat(chunks), original);
      } finally {
        await download.delete();
      }
      await page.keyboard.press("Escape");
    }
    await checkDownload();
    await chooseUpload(Buffer.from("replacement that must not be written"));
    const [duplicate] = await Promise.all([page.waitForResponse(isUpload), button("上传", dialog).click()]);
    assert.equal(duplicate.status(), 422);
    const { error } = await duplicate.json();
    assert.ok(error?.trim(), "server explained the rejected duplicate");
    await dialog.locator("form .error").filter({ hasText: error }).waitFor();
    const message = await dialog.locator("form .error").innerText();
    assert.ok(message.includes(filename) && message.includes(error), "upload feedback identifies the file and the server error");
    assert.ok(await button("上传", dialog).isEnabled());
    await button("取消", dialog).click();
    await checkDownload();
    console.log("PASS real HTTP upload, disabled controls and Escape, binary download, duplicate error and retained bytes");

    await tab("配额");
    const quota = page.locator("#view form");
    await quota.locator("select").first().selectOption("set");
    const inodes = quota.getByLabel("inode 上限");
    await inodes.fill("9007199254740993");
    assert.ok(await inodes.evaluate(input => input.validity.rangeOverflow));
    await inodes.fill(String(Number.MAX_SAFE_INTEGER));
    assert.ok(await inodes.evaluate(input => input.checkValidity()));
    console.log("PASS real account quota form rejects imprecise inode limits");
  } finally {
    deliverResponse?.();
    await context.close();
  }
}
