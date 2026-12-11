import test from "node:test";
import assert from "node:assert/strict";
import { duration, lastActivity, number, readChannel, stsStatus } from "../src/monitor/metrics.js";

const at = "2026-06-01T09:10:00Z";
const older = "2026-06-01T08:10:00Z";
test("monitor distinguishes missing data, zero and expired credentials", () => {
  assert.equal(number(0), "0");
  assert.equal(number(undefined), "—");
  assert.equal(duration(older, at), "1 小时 0 分钟");
  assert.equal(duration(at, older), "—");
  assert.equal(stsStatus({}, at), "暂无签发记录");
  assert.equal(stsStatus({ LastIssued: older, LastFailure: at }, at), "最近签发失败");
  assert.equal(stsStatus({ LastIssued: at, LastFailure: older }, at), "最近签发成功");
  assert.equal(stsStatus({ LastIssued: older, Expires: at }, at), "上次凭证已到期");
});
test("RPC sessions report observed channels and the newest activity", () => {
  assert.equal(readChannel({ State: "recovering" }), "恢复中");
  assert.equal(readChannel({}), "未采集");
  assert.equal(readChannel({ Metadata: {} }), "普通 RPC");
  assert.equal(readChannel({ Metadata: { DirectReads: 1, ProxyReads: 1 } }), "HTTPS 直达 / Console 转发");
  assert.equal(readChannel({ Metadata: { LocalReads: 2 } }), "Unix Socket");
  assert.equal(lastActivity({ LastActivity: older, Metadata: { LastActivity: at } }), at);
  assert.equal(lastActivity({ LastActivity: at, Metadata: { LastActivity: older } }), at);
});
