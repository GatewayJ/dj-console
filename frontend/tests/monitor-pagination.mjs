import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";

// Exercise both tables beyond their first page using the real rendered Console.
export async function checkMonitorPagination(browser, origin) {
  const page = await browser.newPage({ ignoreHTTPSErrors: true });
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  const now = "2026-01-01T00:00:00Z";
  const volume = { Name: "alpha", Tenant: "test", Engine: "PostgreSQL" };
  const clients = Array.from({ length: 102 }, (_, i) => ({
    Sid: i+1, HostName: "client-"+(i+1), MountPoint: "/vol/"+(i+1), MountTime: now, Version: "test",
  }));
  const mount = sid => ({ Volume:"alpha", State:"active", RecoveredAt:now, STS:{},
    Metadata:{ SID:sid, DirectReads:1, OpenFiles:sid } });
  const byButton = name => page.getByRole("button", {name,exact:true});
  const nav = name => page.getByRole("link", {name,exact:true}).click();
  await page.route("**/api/**", async route => {
    const {pathname,searchParams:q} = new URL(route.request().url());
    let json;
    switch (pathname) {
      case "/api/session": json = {Name:"admin"}; break;
      case "/api/volumes": json = [volume]; break;
      case "/api/volumes/alpha/status": json = {Sessions:clients}; break;
      case "/api/volumes/alpha/connection": json = {}; break;
      case "/api/volumes/alpha/session": json = clients[Number(q.get("sid"))-1]; break;
      case "/api/monitoring":
        if (q.get("view") === "summary") {
          json = {SampledAt:now, Status:"online", Mounts:{
            Active:102, Recovering:0, Recovered:102, STS:{}, VolumeCounts:{alpha:{Active:102}},
            ChannelCounts:{direct:102},
          }, Metadata:{Pools:[],Operations:[]}};
        } else if (q.get("view") === "sessions" && q.get("state") === "recovery") {
          const offset = Number(q.get("offset")), limit = Number(q.get("limit"));
          assert.equal(limit,50);
          json = { SampledAt:now, Status:"online", Total:102, Offset:offset,
            Sessions:clients.slice(offset,offset+limit).map(s => mount(s.Sid)) };
        } else if (q.get("view") === "sessions" && q.get("volume") === "alpha" && q.has("sids")) {
          const sids = q.get("sids").split(",").filter(Boolean).map(Number);
          assert.ok(sids.length<=50);
          json = {SampledAt:now, Status:"online", Unlinked:0, Total:sids.length, Sessions:sids.map(mount)};
        }
        break;
    }
    if (json === undefined) {
      errors.push("Unexpected API request " + pathname + "?" + q);
      await route.fulfill({ status:400, json:{error:"unexpected request"} });
    } else await route.fulfill({ json });
  });
  try {
    await page.goto(origin + "/#overview");
    await page.getByRole("progressbar",{name:"HTTPS 直达"}).waitFor();
    await nav("元数据服务");
    await byButton("会话恢复").click();
    await page.getByText("共 102 条 · 第 1 / 3 页").waitFor();
    await byButton("下一页").click();
    await page.getByText("共 102 条 · 第 2 / 3 页").waitFor();
    assert.equal(await page.locator("tbody tr:first-child td:nth-child(2)").innerText(),"51");
    await byButton("下一页").click();
    await page.getByText("共 102 条 · 第 3 / 3 页").waitFor();
    assert.equal(await page.locator("tbody tr").count(),2);
    assert.ok(await byButton("下一页").isDisabled());
    await nav("系统概览");
    await byButton("挂载客户端").click();
    await page.getByRole("heading",{name:"活跃挂载客户端"}).waitFor();
    await byButton("下一页").click();
    await page.getByText("SID 51",{exact:true}).waitFor();
    const search = page.getByLabel("筛选挂载客户端");
    await search.fill("client-102");
    await page.getByText("HTTPS 直达",{exact:true}).waitFor();
    assert.equal(await page.locator("tbody tr").count(),1);
    await byButton("详情与诊断").click();
    const openFiles = page.locator("dialog").getByText("打开文件数",{exact:true});
    assert.equal(await openFiles.locator("..").locator("dd").textContent(),"102");
    assert.deepEqual(errors,[]);
  } finally {
    await page.close();
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { preview } = await import("vite");
  const { chromium } = await import("playwright");
  const site = await preview({preview:{host:"127.0.0.1",port:0}});
  try {
    const browser = await chromium.launch({channel:process.env.CHROME_CHANNEL || undefined});
    try {
      await checkMonitorPagination(browser,"http://127.0.0.1:"+site.httpServer.address().port);
      console.log("PASS recovery pagination, filtered session pages and SID details");
    } finally {
      await browser.close();
    }
  } finally {
    await site.close();
  }
}
