// Run only against the disposable HTTPS mount fixture, after its clients exit.
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { chromium } from "playwright";

const { origin, username, password, volume } = JSON.parse(readFileSync(0, "utf8"));
const root = origin + "/api/volumes/" + encodeURIComponent(volume);
const guide = root + "/mount-guide?mode=token";
const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || undefined });
try {
  const page = await browser.newPage({ ignoreHTTPSErrors: true, acceptDownloads: true });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const click = (name) => button(name).click();
  let tokenRequests = 0, pageErrors = 0;
  page.on("pageerror", () => pageErrors++);
  page.on("request", (request) => {
    if (request.url() === root + "/mount-token") tokenRequests++;
  });
  await page.goto(origin + "/#files");
  await page.locator('#login [name="Name"]').fill(username);
  await page.locator('#login [name="Password"]').fill(password);
  await click("登录");
  await page.locator(".volume-heading").getByRole("heading", { name: volume, exact: true }).waitFor();
  const [response] = await Promise.all([page.waitForResponse(guide), click("连接指南")]);
  const data = await response.json();
  assert.equal(data.TLS, true);
  assert.equal(data.ClientMetaURL, origin.replace("https://", "djfs://") + "/" + volume);
  assert.ok(data.STSMode && !data.STSWarning);
  assert.ok(Number.isSafeInteger(data.ActiveRPC) && data.ActiveRPC >= 0);
  await page.locator(".mount-info").getByText(data.ActiveRPC + " 个", { exact: true }).waitFor();
  for (const field of ["Token", "MetaURL", "Password"])
    assert.ok(!(field in data), "guide must omit credentials and private metadata URLs");
  assert.equal(tokenRequests, 0);

  // Hash Playwright's private download stream and remove it even on failure.
  async function digestDownload(trigger, filename) {
    const [file] = await Promise.all([page.waitForEvent("download"), trigger()]);
    try {
      assert.equal(file.suggestedFilename(), filename);
      const hash = createHash("sha256");
      let size = 0;
      for await (const chunk of await file.createReadStream()) {
        hash.update(chunk);
        size += chunk.length;
      }
      assert.ok(size > 0);
      return hash.digest("hex");
    } finally {
      await file.delete();
    }
  }
  const downloadToken = () => digestDownload(() => click("下载 Token 文件"), volume + ".token");
  const original = await downloadToken();
  assert.equal(tokenRequests, 1);
  await page.context().grantPermissions(["clipboard-read","clipboard-write"], { origin });
  await click("复制 Token");
  await page.getByText("Token 已复制，请妥善保管").waitFor();
  const copyVerified = await page.evaluate(async expected => {
    const token = await navigator.clipboard.readText();
    await navigator.clipboard.writeText("");
    const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(token + "\n"));
    return Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, "0")).join("") === expected
      && !document.body.innerText.includes(token);
  }, original);
  assert.ok(copyVerified, "copied token matches download and stays out of the page");

  const [info] = await Promise.all([
    page.waitForResponse(origin + "/api/client-binary/info"),
    click("查看 djfs 客户端"),
  ]);
  const binary = await info.json();
  const download = page.getByRole("link", { name: "下载 djfs 客户端" });
  let verified = false;
  for (const [label, system] of [["Linux", "linux"], ["macOS", "darwin"], ["Windows", "windows"]]) {
    await page.locator("#guide-target").selectOption({ label });
    const release = page.getByRole("link", { name: "版本发布页" });
    assert.equal(await release.getAttribute("href"), "https://github.com/GatewayJ/dj-console/releases");
    const text = await page.locator(".guide-command pre").textContent();
    assert.ok(text.includes(system === "windows" ? "djfs.exe mount " : "djfs mount "));
    assert.ok(text.includes("--token-file") && text.includes(data.ClientMetaURL));
    assert.equal(text.includes("--read-only"), data.MountAccess === "read-only");
    if (binary.OS === system) {
      assert.equal(binary.Filename, system === "windows" ? "djfs.exe" : "djfs");
      assert.equal(await digestDownload(() => download.click(), binary.Filename), binary.SHA256);
      verified = true;
    } else {
      assert.equal(await download.count(), 0);
    }
  }
  assert.ok(verified);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator("#guide-target").selectOption({ label: "Linux" });
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));

  async function change(action, confirmation) {
    await Promise.all([page.waitForResponse(guide), click(action)]);
    await page.getByRole("dialog").getByRole("textbox").fill(volume);
    const [reply] = await Promise.all([page.waitForResponse(guide), click(confirmation)]);
    assert.ok(reply.ok());
    return reply.json();
  }
  await click("撤销 Token");
  await click("取消");
  assert.equal(await downloadToken(), original);
  await change("重新签发 Token", "确认重新签发");
  const rotated = await downloadToken();
  assert.notEqual(rotated, original);
  const revoked = await change("撤销 Token", "确认撤销");
  try {
    assert.equal(revoked.TokenRevoked, true);
    await page.getByText("已撤销", { exact: true }).waitFor();
    assert.equal(await button("下载 Token 文件").count(), 0);
    const denied = await page.request.post(root + "/mount-token", { data: {} });
    assert.equal(denied.status(), 409);
  } finally {
    await change("重新签发 Token", "确认重新签发");
  }
  assert.notEqual(await downloadToken(), rotated);
  await click("查看数据库直连指南（含数据库凭证）");
  assert.equal(await page.locator(".guide-password input").getAttribute("type"), "password");
  await click("查看 Token 挂载指南");
  await button("下载 Token 文件").waitFor();
  assert.equal(await page.locator(".guide-password input").count(), 0);
  assert.equal(pageErrors, 0);
  console.log("PASS browser token guide, CLI checksum, rotation, revocation and direct mode");
} finally {
  await browser.close();
}
