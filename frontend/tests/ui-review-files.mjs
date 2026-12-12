import assert from "node:assert/strict";

export async function checkFiles(browser, origin) {
  const page = await browser.newPage({ignoreHTTPSErrors: true});
  page.setDefaultTimeout(7000);
  const button = (name, area = page) => area.getByRole("button", {name, exact:true});
  const tab = name => button(name, page.getByRole("navigation", {name:"卷功能"})).click();
  const dialog = page.getByRole("dialog");
  const close = () => page.keyboard.press("Escape");
  let failList = true;
  let finishUpload;
  let uploaded;
  const uploadStarted = new Promise(resolve => { uploaded = resolve; });
  const mutations = [];
  const reads = [];
  let insertJob = false;
  const job = (ID, Action, State = "succeeded", extra = {}) =>
    ({ID, Action, State, Volume:"audit", Actor:"admin", Created:1, Detail:ID, ...extra});
  await page.route("**/api/**", async route => {
    const request = route.request();
    const url = new URL(request.url());
    const ok = (json, headers = {}) => route.fulfill({json, headers});
    switch (url.pathname) {
      case "/api/session": return ok({Name:"admin"});
      case "/api/volumes":
        if (failList) {
          failList = false;
          return route.fulfill({status:503, json:{error:"卷列表暂不可用"}});
        }
        return ok([{Name:"audit", Tenant:"test", Engine:"postgres"}]);
      case "/api/volumes/audit/status":
        return ok({Setting:{Name:"audit", Storage:"s3"}, Stat:{}, Sessions:[]});
      case "/api/volumes/audit/browse":
        return ok({entries:[{Name:"existing", Directory:false, Size:1}], more:false});
      case "/api/volumes/audit/files":
        assert.equal(url.searchParams.get("overwrite"), "true");
        uploaded();
        await new Promise(resolve => { finishUpload = resolve; });
        return ok({path:"/existing"});
      case "/api/volumes/audit/file-query": {
        const data = request.postDataJSON();
        reads.push(data);
        return ok({Length:data.Options.Length});
      }
      case "/api/volumes/audit/jobs":
        mutations.push(request.postDataJSON());
        return ok({id:"submitted"});
      case "/api/volumes/audit/features":
        return ok({ChangeLog:true});
      case "/api/jobs/original":
        return ok(job("original","mkdir",insertJob ? "succeeded" : "running"));
      case "/api/jobs": {
        const group = url.searchParams.get("group");
        const before = url.searchParams.get("before");
        if (group === "backups" || group === "changes") {
          const action = group === "backups" ? "verify-backup" : "changelog";
          if (!before) {
            const rows = Array.from({length:100}, (_,i) => job(String(100-i),action));
            return ok(rows, {"X-Next-Cursor":"1"});
          }
          assert.equal(before, "1");
          return ok(group === "changes" ? [job("old-change", action)] : [
            job("old-backup","backup","succeeded",{BackupStorage:"s3"}),
            job("file-backup","backup","succeeded",{BackupStorage:"file"}),
          ]);
        }
        return ok(insertJob ? [job("new", "compact", "running")] :
          [job("original","mkdir","running")]);
      }
      default: throw new Error("Unexpected file audit request " + url.pathname);
    }
  });
  try {
    await page.goto(origin + "/#files");
    await button("重新读取卷列表").click();
    await tab("目录");
    await button("上传文件").click();
    await dialog.getByLabel("选择文件").setInputFiles({
      name:"existing", mimeType:"text/plain", buffer:Buffer.from("test"),
    });
    await dialog.getByLabel("同名文件").selectOption("yes");
    await button("上传", dialog).click();
    await uploadStarted;
    assert.ok(await button("正在上传…",dialog).isDisabled());
    assert.ok(await button("取消",dialog).isDisabled());
    await close();
    assert.ok(await dialog.isVisible());
    const protectedUnload = () => page.evaluate(() => {
      const event = new Event("beforeunload", {cancelable:true});
      window.dispatchEvent(event);
      return event.defaultPrevented;
    });
    assert.ok(await protectedUnload());
    await page.evaluate(() => { location.hash = "operations"; });
    await page.getByRole("heading", {name:"操作记录", exact:true}).waitFor();
    await page.getByText("正在上传 1 个文件，请保持此页面打开。", {exact:true}).waitFor();
    finishUpload();
    await page.getByText("已上传文件 existing", {exact:true}).waitFor();
    assert.equal(await protectedUnload(), false);
    await page.getByRole("link",{name:"文件系统",exact:true}).click();
    await tab("目录");

    await button("操作").first().click();
    await button("文件工具", dialog).click();
    const op = dialog.getByLabel("文件操作");
    await op.selectOption("range-read");
    const length = dialog.getByLabel("长度（字节）");
    for (const invalid of ["0", "8193"]) {
      await length.fill(invalid);
      await button("查询", dialog).click();
      assert.equal(await length.evaluate(el => el.checkValidity()),false);
    }
    assert.equal(reads.length,0);
    await length.fill("64");
    await button("查询",dialog).click();
    await dialog.locator("pre").waitFor();
    assert.equal(reads.at(-1).Options.Length,64);
    await length.fill("128");
    await dialog.locator("pre").waitFor({state:"hidden"});
    await op.selectOption("tree-summary");
    const depth = dialog.getByLabel("目录深度", {exact:false});
    await depth.fill("256");
    await button("查询",dialog).click();
    assert.equal(await depth.evaluate(el => el.validity.rangeOverflow),true);
    assert.equal(reads.length,1);
    await op.selectOption("unlink");
    assert.ok(await button("提交任务",dialog).isDisabled());
    await dialog.getByLabel("输入完整路径确认删除").fill("/other");
    assert.ok(await button("提交任务",dialog).isDisabled());
    await dialog.getByLabel("输入完整路径确认删除").fill("/existing");
    await button("提交任务",dialog).click();
    await dialog.waitFor({state:"hidden"});
    assert.equal(mutations.at(-1).Op,"unlink");

    await button("查看报告").first().click();
    await dialog.getByRole("heading",{name:"新建目录报告"}).waitFor();
    insertJob = true;
    await dialog.getByRole("heading",{name:"新建目录已完成"}).waitFor();
    assert.ok(await dialog.getByRole("heading",{name:"新建目录报告"}).isVisible());
    await button("关闭报告", dialog).click();

    await tab("备份与恢复");
    await button("备份元数据").click();
    await dialog.getByLabel("备份范围（JSON）").fill("/dir");
    await dialog.getByLabel("回收站（JSON）").selectOption("yes");
    await dialog.getByLabel("备份格式").selectOption("binary");
    assert.equal(await dialog.getByLabel("备份范围（JSON）").count(),0);
    assert.equal(await dialog.getByLabel("回收站（JSON）").count(),0);
    await button("提交任务",dialog).click();
    await dialog.waitFor({state:"hidden"});
    assert.deepEqual(mutations.at(-1), {Op:"backup", BackupFormat:"binary"});
    await button("下一页").click();
    const rows = page.locator("#view tbody tr");
    await button("恢复到新服务", rows.first()).waitFor();
    assert.equal(await rows.count(),2);
    assert.equal(await rows.first().getByRole("link",{name:"下载"}).getAttribute("href"),
      "/api/jobs/old-backup/artifact");
    assert.ok(await button("验证", rows.last()).isVisible());
    assert.equal(await button("恢复到新服务", rows.last()).count(),0);
    assert.ok(await rows.last().getByText("恢复到新服务仅支持 S3", {exact:false}).isVisible());
    assert.ok(await button("下一页").isDisabled());
    await button("上一页").click();
    await button("下一页").waitFor();
    assert.equal(await rows.count(),100);
    await tab("卷变更");
    await button("下一页").click();
    await page.getByText("第 2 页").waitFor();
    await button("查看报告").waitFor();
    assert.equal(await rows.count(),1);
  } finally {
    if (finishUpload) finishUpload();
    await page.close();
  }
}
