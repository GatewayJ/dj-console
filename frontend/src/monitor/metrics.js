export function number(value, digits = 0) {
  return Number.isFinite(value)
    ? value.toLocaleString("zh-CN", { maximumFractionDigits: digits })
    : "—";
}

export const metricTotal = (rows, key) =>
  (rows ?? []).reduce((sum, item) => sum + (item[key] ?? 0), 0);

export function duration(start, end) {
  const seconds = Math.floor((Date.parse(end) - Date.parse(start)) / 1000);
  if (!Number.isFinite(seconds) || seconds < 0) return "—";
  if (seconds < 60) return seconds + " 秒";
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return minutes + " 分钟";
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return hours + " 小时 " + (minutes % 60) + " 分钟";
  return Math.floor(hours / 24) + " 天 " + (hours % 24) + " 小时";
}

export const serviceStatus = {
  online: "运行中",
  idle: "按需启动",
  offline: "未连接",
  unavailable: "无法读取指标",
};

export function stsStatus(s, at) {
  if (!s) return "—";
  if (s.LastFailure && (!s.LastIssued || Date.parse(s.LastFailure) > Date.parse(s.LastIssued)))
    return "最近签发失败";
  if (!s.LastIssued) return "暂无签发记录";
  if (Date.parse(s.Expires) <= Date.parse(at)) return "上次凭证已到期";
  return "最近签发成功";
}

export function readChannel(s) {
  if (!s) return "—";
  if (s.State === "recovering") return "恢复中";
  const m = s.Metadata;
  if (!m) return s.ReadStreams ? "读取长连接" : "未采集";
  return [
    m.DirectReads && "HTTPS 直达",
    m.LocalReads && "Unix Socket",
    m.ProxyReads && "Console 转发",
  ].filter(Boolean).join(" / ") || "普通 RPC";
}

export function lastActivity(s) {
  const t = s?.Metadata?.LastActivity;
  return t && (!s.LastActivity || Date.parse(t) > Date.parse(s.LastActivity)) ? t : s?.LastActivity;
}
