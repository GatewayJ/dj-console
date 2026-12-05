<script setup>
import { computed, ref } from "vue";
import Modal from "../components/Modal.vue";
import DataTable from "../components/DataTable.vue";
import CopyButton from "../components/CopyButton.vue";
import { api } from "../api.js";
import { bytes, stamp } from "../format.js";
import { useResource } from "../useResource.js";
import { count, jobReport, scanStats } from "./jobReport.js";
import { ops, states } from "./labels.js";
const props = defineProps({ job: Object, preview: Boolean });
const open = ref(false), search = ref("");
const report = computed(() => jobReport(props.job));
const filtered = computed(() => (props.job.Detail || "").split("\n").filter(line => line.toLowerCase().includes(search.value.trim().toLowerCase())).join("\n"));
const { data: previous, error, pending } = useResource(
  () => open.value && props.job.Action === "gc" && report.value.scan && props.job.ID,
  async (id, signal) => {
    if (!id) return null;
    const query = new URLSearchParams({ volume: props.job.Volume, group: "previous-scan", before: id });
    const [job] = await api("/api/jobs?" + query, undefined, signal);
    return job && { time: job.Created, stats: scanStats(job.Detail || "") };
  },
);
function delta(n) { return n > 0 ? "+" + count(n) : count(n); }
</script>
<template>
  <template v-if="preview">
    <strong class="result-title">{{ report.title }}</strong>
    <small v-if="report.scan">扫描 {{ count(report.scan.total) }} 个对象<template v-if="report.scan.skipped != null">，跳过 {{ count(report.scan.skipped) }} 个</template>。</small>
    <small v-else-if="report.metrics.length">{{ report.metrics.map(([label, value]) => label + ' ' + value).join('，') }}</small>
    <small v-else-if="report.notices.length">已保存的日志含 {{ report.notices.length }} 条警告或错误。</small>
  </template>
  <button type="button" class="report-link" @click="open = true; search = ''">查看报告</button>
  <Teleport to="body">
    <Modal v-if="open" class="report-dialog" :title="(ops[job.Action] || job.Action) + '报告'" @close="open = false">
      <div class="report-meta">{{ job.Volume }} · {{ stamp(job.Created) }} · {{ states[job.State] || job.State }}
        <span v-if="job.Path"> · {{ job.Path }}</span>
        <button autofocus aria-label="关闭报告" @click="open = false">关闭</button>
      </div>
      <section class="report-conclusion">
        <h3>{{ report.title }}</h3>
        <p v-if="report.note">{{ report.note }}</p>
        <p v-if="report.scan?.skipped">本次跳过 {{ count(report.scan.skipped) }} 个对象。需要确认其状态时，可在写入结束并经过保护期后再次扫描。</p>
      </section>
      <template v-if="report.scan">
        <p v-if="report.scan.slices">元数据记录了 {{ count(report.scan.slices.count) }} 个分片，合计 {{ bytes(report.scan.slices.bytes) }}。</p>
        <h3>扫描分类 · 共扫描 {{ count(report.scan.total) }} 个对象</h3>
        <div class="table-scroll"><DataTable :headers="['分类','数量','数据量','含义']" :rows="report.scan.rows" v-slot="{row}">
          <td>{{ row.label }}</td><td>{{ count(row.value) }}</td><td :title="row.size == null ? undefined : count(row.size) + ' 字节'">{{ row.size == null ? '—' : bytes(row.size) }}</td><td>{{ row.meaning }}</td>
        </DataTable></div>
        <template v-if="job.Action === 'gc'">
          <h3>与上次成功扫描比较</h3>
          <p v-if="error" class="error">{{ error }}</p>
          <p v-else-if="pending">正在读取上次记录…</p>
          <p v-else-if="previous?.stats">上次 {{ stamp(previous.time) }}。扫描对象变化 {{ delta(report.scan.total - previous.stats.total) }} 个<template v-if="report.scan.leaked != null && previous.stats.leaked != null">，孤立对象变化 {{ delta(report.scan.leaked - previous.stats.leaked) }} 个</template>。</p>
          <p v-else class="muted">暂无可比较的上次成功扫描统计。</p>
        </template>
      </template>
      <DataTable v-if="report.metrics.length" :headers="['检查项目','数量','数据量']" :rows="report.metrics" />
      <section v-if="report.notices.length"><h3>警告与错误 · {{ report.notices.length }} 条</h3><pre>{{ report.notices.join('\n') }}</pre></section>
      <details v-if="job.Detail" :open="!report.scan && !report.metrics.length" class="report-log">
        <summary>原始日志</summary>
        <div class="actions"><input type="search" v-model="search" placeholder="按关键字筛选日志行" aria-label="筛选日志"/><CopyButton label="复制已保存日志" :text="job.Detail" /></div>
        <pre tabindex="0">{{ filtered || '没有匹配的日志行' }}</pre>
      </details>
      <p v-else class="muted">此记录尚无任务输出。</p>
    </Modal>
  </Teleport>
</template>
