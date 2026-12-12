import assert from "node:assert/strict";

// Exercise the rendered UI with controlled API results for failed and pending requests.
export async function checkVolumes(browser, origin) {
  const context = await browser.newContext({ permissions: ["clipboard-read", "clipboard-write"] });
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  const name = "test-volume", uuid = "98357544-2c69-4ab2-b39e-e5d662c20eae";
  const volumes = [{ Name: name, Tenant: "tenant", Engine: "PostgreSQL" }];
  const features = { Capacity: 0, Inodes: 0, UploadLimit: 0, DownloadLimit: 0, TrashDays: 1,
    MinClientVersion: "1.4.0", MaxClientVersion: "2.0.0", UserGroupQuota: false };
  let defaultsStatus = 500, canCreate = false, guideAvailable = false, canEdit = true, active = 0, revoked = false;
  let completeCreate, createStarted;
  const acceptedCreate = new Promise(done => { createStarted = done; });
  const jobs = [], tokens = [], errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/**", async route => {
    const req = route.request(), url = new URL(req.url()), path = url.pathname;
    const reply = (json, status = 200) => route.fulfill({ json, status });
    if (req.method() === "POST") {
      const data = req.postDataJSON();
      if (path === "/api/volumes") {
        createStarted();
        await new Promise(done => { completeCreate = done; });
        volumes.push({ Name: data.Name, Tenant: "tenant", Engine: "PostgreSQL" });
        return reply({ id: "create-job" }, 202);
      }
      if (path.endsWith("/jobs")) { jobs.push(data); return reply({ id: "job" }, 202); }
      if (path.endsWith("/rotate") || path.endsWith("/revoke")) {
        tokens.push({ path, data });
        revoked = path.endsWith("/revoke");
        return reply({ Revoked: revoked });
      }
    }
    if (path === "/api/session") return reply({ Name: "admin" });
    if (path === "/api/volumes") return reply(volumes);
    if (path === "/api/volume-defaults") return defaultsStatus !== 200
      ? reply({ error: "defaults unavailable" }, defaultsStatus)
      : reply({ CanCreate: canCreate, AccountModes: ["independent"], Endpoints: [], NamePattern: "[a-z-]+" });
    if (path.endsWith("/status")) return reply({
      Setting: { Name: name, UUID: uuid, BlockSize: 4194304, TrashDays: 1, Storage: "s3" },
      Stat: { UsedSpace: 0, UsedInodes: 0 }, Sessions: [],
    });
    if (path.endsWith("/features")) return reply(features);
    if (path.endsWith("/connection")) return reply({ canEdit, meta: "postgres://tester@db/volume" });
    if (path.endsWith("/mount-guide")) {
      if (!guideAvailable) return reply({ error: "metadata unavailable" }, 422);
      if (url.searchParams.get("mode") === "direct") return reply({
        UUID: uuid, CanEdit: canEdit, CanSelectDirect: true, Password: "sample-db-password",
        Targets: ["Linux", "服务器本机"].map(Label => ({ Label, Commands: [{
          Title: "挂载", Text: "META_PASSWORD=sample-db-password djfs mount …",
        }] })),
      });
      return reply({ UUID: uuid, CanEdit: canEdit, CanSelectDirect: true, TokenRevoked: revoked, TLS: true, ActiveRPC: active });
    }
    if (path.endsWith("/quotas")) return reply({});
    if (path === "/api/jobs") return reply([]);
    if (path === "/api/cli") return reply({ Version: "test", Commands: ["mount", "version", "gateway", "webdav", "gc"]
      .map(Name => ({ Name, Group: "Tools", Included: true })) });
    if (path.startsWith("/api/cli/")) return reply("djfs " + path.split("/").pop() + " --help");
    if (path.endsWith("/services")) return reply(["gateway", "webdav"].map(Kind => ({
      Kind, Username: "test", Password: Kind + "-sample-password", Address: "127.0.0.1",
    })));
    throw new Error("Unexpected request: " + req.method() + " " + path);
  });

  const dialog = page.getByRole("dialog"), button = (title, scope = page) => scope.getByRole("button", { name: title, exact: true });
  const click = (title, scope) => button(title, scope).click();
  const tab = title => click(title, page.getByRole("navigation", { name: "卷功能" }));
  const openCreate = async () => { await click("创建或接入文件系统"); await click("初始化 PostgreSQL + S3 卷", dialog); };
  try {
    await page.goto(origin + "/#files");
    await page.getByRole("heading", { name: "卷配置" }).waitFor();
    await openCreate();
    await dialog.getByText("defaults unavailable").waitFor();
    defaultsStatus = 200;
    await click("重新读取配置", dialog);
    await dialog.getByText("创建文件系统需要配置 PostgreSQL 和对象存储。").waitFor();
    await click("关闭", dialog);
    canCreate = true;
    await openCreate();
    await dialog.locator('[name="Name"]').fill("new-volume");
    await click("提交初始化", dialog);
    await acceptedCreate;
    assert.ok(await button("取消", dialog).isDisabled());
    assert.ok(await dialog.locator('[name="Name"]').isDisabled());
    await page.keyboard.press("Escape");
    assert.ok(await dialog.isVisible());
    completeCreate();
    await dialog.waitFor({ state: "hidden" });
    await page.locator(".volume-heading h2").filter({ hasText: "new-volume" }).waitFor();
    await page.locator("aside .volume").filter({ hasText: name }).click();

    await click("修改卷设置");
    const guidance = dialog.getByText(/版本限制使用文件系统客户端版本/);
    await guidance.waitFor();
    const versionHelp = await guidance.innerText();
    assert.ok(versionHelp.includes("例如 1.4.0"));
    assert.ok(versionHelp.includes("已有版本限制不能清空"));
    assert.ok(versionHelp.includes("最低版本只能提高"));
    for (const key of ["MinVersion", "MaxVersion"]) {
      const input = dialog.locator('[name="' + key + '"]'), original = await input.inputValue();
      await input.fill("");
      await dialog.locator('[name="TrashDays"]').fill("3");
      await click("提交任务", dialog);
      assert.equal(await input.evaluate(e => e.validity.valueMissing), true);
      assert.equal(jobs.length, 0);
      await input.fill(original);
    }
    await click("取消", dialog);

    await tab("连接指南");
    await page.getByText("metadata unavailable").waitFor();
    await click("编辑连接");
    assert.equal(await dialog.locator('[name="MetaURL"]').inputValue(), "postgres://tester@db/volume");
    await click("取消", dialog);
    canEdit = false;
    await click("重新读取指南");
    await page.getByText("metadata unavailable").waitFor();
    assert.equal(await button("编辑连接").count(), 0);
    canEdit = true;
    guideAvailable = true;
    await click("重新读取指南");
    await click("查看数据库直连指南（含数据库凭证）");
    await page.locator("#guide-target").selectOption({ label: "服务器本机" });
    const command = page.locator(".guide-command pre");
    assert.equal(await command.count(), 0);
    assert.equal(await page.locator(".guide-password input").getAttribute("type"), "password");
    await click("复制直连命令（可能含凭证）");
    assert.ok((await page.evaluate(() => navigator.clipboard.readText())).includes("sample-db-password"));
    assert.equal(await command.count(), 0);
    await click("显示直连命令");
    assert.ok((await command.textContent()).includes("sample-db-password"));
    await click("隐藏直连命令");
    assert.equal(await command.count(), 0);
    await click("显示直连命令");
    await page.locator("#guide-target").selectOption({ label: "Linux" });
    assert.equal(await command.count(), 0);

    await click("查看 Token 挂载指南");
    await button("撤销 Token").waitFor();
    active = 2;
    await click("撤销 Token");
    await dialog.getByText(/刚读取到 2 个活跃 RPC 挂载/).waitFor();
    assert.ok(await button("确认撤销", dialog).isDisabled());
    await dialog.getByRole("textbox").fill(name);
    await click("确认撤销", dialog);
    await page.getByText("已撤销", { exact: true }).waitFor();
    active = 0;
    await click("重新签发 Token");
    await dialog.getByText(/刚读取到 0 个活跃 RPC 挂载/).waitFor();
    assert.ok(await button("确认重新签发", dialog).isDisabled());
    await dialog.getByRole("textbox").fill(name);
    await click("确认重新签发", dialog);
    await button("撤销 Token").waitFor();
    assert.deepEqual(tokens.map(t => t.data), [{ UUID: uuid }, { UUID: uuid }]);

    await tab("配额");
    await click("设置配额");
    await click("提交任务", dialog);
    await dialog.getByRole("alert").filter({ hasText: "容量和 inode 上限至少有一项大于零" }).last().waitFor();
    assert.equal(jobs.length, 0);
    await click("取消", dialog);
    const quotaForm = page.locator("#view form");
    await quotaForm.locator("select").first().selectOption("set");
    const submit = button("提交配额任务", quotaForm);
    assert.ok(await submit.isDisabled());
    await quotaForm.getByPlaceholder(name).fill(name);
    await submit.click();
    await quotaForm.getByRole("alert").filter({ hasText: "至少有一项大于零" }).waitFor();
    assert.equal(jobs.length, 0);
    const inodes = quotaForm.getByLabel("inode 上限");
    await inodes.fill("9007199254740993");
    await submit.click();
    assert.ok(await inodes.evaluate(e => e.validity.rangeOverflow));
    assert.equal(jobs.length, 0);
    await inodes.fill("9007199254740991");
    await submit.click();
    await page.getByRole("heading", { name: "最近 100 条操作" }).waitFor();
    assert.deepEqual(jobs, [{ Op: "account-quota", Kind: "set", UID: 1000, Inodes: Number.MAX_SAFE_INTEGER }]);
    features.UserGroupQuota = true;
    await tab("配额");
    await quotaForm.locator("select").first().selectOption("set");
    assert.equal(await quotaForm.getByPlaceholder(name).count(), 0);

    await tab("CLI 工具");
    await page.getByText("生成终端命令", { exact: true }).click();
    const builder = page.locator("details").last();
    assert.equal((await builder.innerText()).includes("密码"), false);
    await page.locator("#cli-command").selectOption("mount");
    await click("打开本卷 Token 挂载指南", builder);
    await button("撤销 Token").waitFor();
    await tab("CLI 工具");
    await page.getByText("生成终端命令", { exact: true }).click();
    await page.locator("#cli-command").selectOption("gc");
    await builder.getByText(/需要原生元数据连接/).waitFor();
    for (const cmd of ["gateway", "webdav"]) {
      await page.locator("#cli-command").selectOption(cmd);
      assert.equal(await page.locator('[name="service-password"]').getAttribute("type"), "password");
      await click("显示访问服务密码");
      assert.equal(await page.locator('[name="service-password"]').inputValue(), cmd + "-sample-password");
      await click("复制服务密码");
      assert.equal(await page.evaluate(() => navigator.clipboard.readText()), cmd + "-sample-password");
    }
    assert.deepEqual(errors, []);
  } finally {
    await context.close();
  }
}
