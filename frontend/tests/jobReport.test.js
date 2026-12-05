import { test } from "node:test";
import assert from "node:assert/strict";
import { jobReport, scanStats } from "../src/volumes/jobReport.js";

const detail = "<INFO>: scanned 3500 objects, 3024 valid, 0 pending delete (0 bytes), 32 compacted (68047704 bytes), 0 leaked (0 bytes), 0 delslices (0 bytes), 0 delfiles (0 bytes), 444 skipped (3918080 bytes) [logSummary@gc.go:633]";
test("historical scan shows skipped objects alongside the conclusion", () => {
  const report = jobReport({ Action: "gc", State: "succeeded", Detail: detail });
  assert.equal(report.title, "本次未发现孤立对象");
  assert.deepEqual([report.scan.total, report.scan.leaked, report.scan.skipped], [3500,0,444]);
  assert.equal(report.scan.rows.find(r=>r.key==="compacted").size, 68047704);
  assert.equal(report.scan.rows.find(r=>r.key==="valid").size, null);
});
test("missing and incomplete logs cannot imply zero leaks", () => {
  assert.equal(scanStats("using 15 slices"), null);
  assert.equal(scanStats("scanned 5 objects, 4 valid").leaked, undefined);
  assert.match(jobReport({Action:"gc", State:"succeeded", Detail:""}).title,/未提供/);
  assert.equal(jobReport({Action:"gc", State:"failed", Detail:detail}).title,"执行失败");
});
test("fsck reports lost blocks rather than just its exit status", () => {
  const report = jobReport({Action:"fsck",State:"failed",Detail:"<FATAL>: 3 objects are lost (100 bytes), 2 broken files:"});
  assert.deepEqual(report.metrics,[["缺失对象","3","100 B"],["受影响文件","2","—"]]);
  assert.equal(report.notices.length,1);
});
