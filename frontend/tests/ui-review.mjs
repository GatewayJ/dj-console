import { readFileSync } from "node:fs";
import { chromium } from "playwright";
import { checkGlobal } from "./ui-review-global.mjs";
import { checkLiveVolume } from "./ui-review-live-volume.mjs";
import { checkFiles } from "./ui-review-files.mjs";
import { checkMonitor } from "./ui-review-monitor.mjs";
import { checkVolumes } from "./ui-review-volumes.mjs";

const fixture = JSON.parse(readFileSync(0, "utf8"));
const browser = await chromium.launch({channel: process.env.CHROME_CHANNEL || undefined});
try {
  console.log("Chrome " + browser.version());
  await checkGlobal(browser, fixture);
  await checkLiveVolume(browser, fixture);
  await checkFiles(browser, fixture.origin);
  console.log("PASS file tools, uploads, report identity, backup formats, restore eligibility and history pagination");
  await checkVolumes(browser, fixture.origin);
  console.log("PASS connection forms, direct and Token guides, CLI credentials, version bounds and quota validation");
  await checkMonitor(browser, fixture.origin);
  console.log("PASS monitoring samples, session refresh, unmount target, ER table names and field-version retries");
} finally {
  await browser.close();
}
