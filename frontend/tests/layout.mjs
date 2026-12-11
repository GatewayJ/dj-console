import assert from "node:assert/strict";

// Run with an authenticated browser on the disposable smoke-test volume.
export async function checkLayouts(page) {
  const viewport = page.viewportSize();
  const widths = [320, 390, 768, 1024, 1250, 1440];
  const routes = {
    overview: ".service-summary",
    metadata: ".monitor .tabs",
    storage: ".monitor .metrics",
    schema: ".er-map",
    operations: ".filter-bar",
    config: "#config-json",
    files: ".volume-heading",
  };
  const click = name => page.getByRole("button", { name, exact: true }).click();
  await click("切换到浅色模式");
  await click("切换到深色模式");
  await page.reload();
  await page.locator('html[data-theme="dark"] .volume-heading').waitFor();
  for (const theme of ["dark", "light"]) {
    if (theme === "light") {
      await click("切换到跟随系统");
      await click("切换到浅色模式");
    }
    await page.locator('html[data-theme="' + theme + '"]').waitFor();
    for (const [route, selector] of Object.entries(routes)) {
      await page.locator('#global-nav a[href="#' + route + '"]').click();
      await page.locator(selector).first().waitFor();
      if (route === "config") {
        const editor = page.locator("#config-json");
        const original = await editor.inputValue();
        await editor.fill(JSON.stringify({ test: Array.from({ length: 80 }, (_, i) => i) }, null, 2));
        await editor.evaluate(el => { el.scrollTop = 450; });
        await page.waitForFunction(() => document.querySelector(".gutter").scrollTop === 450);
        await editor.fill(original);
        assert.ok(await page.locator("#save-config").isDisabled());
        await page.getByText("配置字段说明", { exact: true }).click();
      }
      for (const width of widths) {
        await page.setViewportSize({ width, height: 880 });
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
          [theme, route, width].join(" "));
      }
    }
  }
  await page.setViewportSize(viewport);
  await click("切换到深色模式");
  await click("切换到跟随系统");
  console.log("PASS 84 responsive layouts, theme persistence and JSON line numbers");
}
