import { bytes } from "../format.js";
import { ops } from "./labels.js";

export const count = n => n.toLocaleString("zh-CN");
const categories = [
  ["valid", "有效对象", "由当前文件数据引用。"],
  ["pending delete", "等待删除", "元数据已标记删除，仍可在对象存储中找到。"],
  ["compacted", "合并后保留", "分片合并后，相关对象仍在延迟清理记录中。"],
  ["leaked", "孤立对象", "扫描判定为多余或找不到有效分片引用的对象。"],
  ["skipped", "已跳过", "近期写入的对象或无法取得属性的对象。此次未判定其归属。"],
  ["delslices", "清理分片", "JuiceFS 报告的清理分片数量，单独计数。"],
  ["delfiles", "清理文件", "JuiceFS 报告的清理文件数量，单独计数。"],
];
export const gcActions = ["gc", "gc-delete", "compact"];
export function scanStats(detail) {
  const line = [...detail.matchAll(/\bscanned (\d+) objects, ([^\n\r]+)/gi)].at(-1);
  if (!line) return null;
  const rows = [];
  for (const [key, label, meaning] of categories) {
    const match = line[2].match(new RegExp("(?:^|,\\s*)(\\d+) " + key + "(?: \\((\\d+) bytes\\))?(?=,|\\s*\\[|\\s*$)", "i"));
    if (match) rows.push({ key, label, meaning, value: Number(match[1]), size: match[2] === undefined ? null : Number(match[2]) });
  }
  const slices = detail.match(/\busing (\d+) slices \((\d+) bytes\)/i);
  return {
    total: Number(line[1]), rows,
    slices: slices && { count: Number(slices[1]), bytes: Number(slices[2]) },
    leaked: rows.find(r => r.key === "leaked")?.value,
    skipped: rows.find(r => r.key === "skipped")?.value,
  };
}

const explanations = {
  fsck: "核对元数据引用和对象存储中的数据块，日志会列出发现问题的文件。",
  repair: "检查指定目录并尝试修复元数据。请根据日志核对涉及的路径。",
  restore: "将所选小时的回收站条目恢复到原目录。日志中会记录路径冲突和恢复错误。",
  compact: "合并分片。下列分类反映对象扫描时的状态。",
  "gc-delete": "按 JuiceFS 的保留规则清理对象。扫描发现数与成功删除数分别统计。",
  gc: "本次仅扫描对象，未执行删除。",
  backup: "保存当前卷的元数据，可在备份列表中下载或验证。",
  "verify-backup": "检查已保存的元数据备份能否读取。",
  changelog: "本次采样读取到的变更保存在任务输出中。",
};

export function jobReport(job) {
  const detail = job.Detail || "";
  const scan = gcActions.includes(job.Action) ? scanStats(detail) : null;
  const notices = detail.split(/\r?\n/).filter(l => /<(WARN(?:ING)?|ERROR|FATAL)>:/i.test(l));
  const metrics = [];
  if (job.Action === "fsck") {
    for (const [regex,label] of [[/Found (\d+) blocks \((\d+) bytes\)/i,"找到数据块"], [/Used by (\d+) slices \((\d+) bytes\)/i,"引用分片"]]) {
      const m = detail.match(regex);
      if (m) metrics.push([label, count(+m[1]), bytes(m[2])]);
    }
    const lost = detail.match(/(\d+) objects are lost \((\d+) bytes\), (\d+) broken files/i);
    if (lost) metrics.push(["缺失对象", count(+lost[1]), bytes(lost[2])], ["受影响文件", count(+lost[3]), "—"]);
  }
  let title = (ops[job.Action] || job.Action) + "已完成";
  let note = explanations[job.Action] || "";
  if (job.State !== "succeeded") {
    title = { failed: "执行失败", interrupted: "执行已中断", running: "正在执行" }[job.State] || job.State;
    note = job.State === "running" ? "任务结束后可以查看结果。" : "本次未正常完成。请查看任务输出。";
  } else if (job.Action === "gc") {
    if (scan?.leaked === undefined) title = "扫描已完成，日志未提供孤立对象数量";
    else title = scan.leaked ? "发现 " + count(scan.leaked) + " 个孤立对象" : "本次未发现孤立对象";
  }
  return { title, note, scan, notices, metrics };
}
