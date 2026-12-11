<script setup>
import { computed, ref } from "vue";
import DataTable from "../components/DataTable.vue";
import { metricTotal, number } from "./metrics.js";
const props = defineProps({ operations: Array, volume: String });
const filter = ref(""), order = ref("QPS"), ascending = ref(false);
const columns = ["Name", "Calls", null, "Failures", "QPS", "P50MS", "P95MS", "P99MS"];
function sort(key) {
  ascending.value = order.value === key ? !ascending.value : key === "Name";
  order.value = key;
}
function compare(a, b) {
  const key = order.value;
  const diff = key === "Name" ? a.Name.localeCompare(b.Name) : a[key] - b[key];
  return (ascending.value ? diff : -diff) || b.Calls - a.Calls || a.Name.localeCompare(b.Name);
}
function decimal(value, digits) {
  return Number.isFinite(value) ? value.toLocaleString("zh-CN", {
    minimumFractionDigits: digits, maximumFractionDigits: digits,
  }) : "—";
}
const totals = computed(() => metricTotal(props.operations, "Calls"));
const rows = computed(() => (props.operations ?? [])
  .filter(row => row.Name.toLowerCase().includes(filter.value.trim().toLowerCase()))
  .sort(compare));
</script>
<template>
  <section class="panel rpc-panel">
    <div class="bar">
      <h2>RPC 性能</h2>
      <div class="actions">
        <input type="search" v-model="filter" aria-label="筛选 RPC 操作" placeholder="查找 GetAttr、Lookup 等" />
        <select v-model="order" aria-label="RPC 排序依据" @change="ascending = order === 'Name'">
          <option value="Name">按操作名</option>
          <option value="P50MS">按 P50 延迟</option><option value="P99MS">按 P99 延迟</option>
          <option value="QPS">按每秒请求数</option><option value="P95MS">按 P95 延迟</option>
          <option value="Calls">按累计请求数</option><option value="Failures">按错误数</option>
        </select>
        <button class="direction" :aria-label="ascending ? '切换为降序' : '切换为升序'" @click="ascending = !ascending">{{ ascending ? "↑" : "↓" }}</button>
      </div>
    </div>
    <DataTable class="metric-table" row-key="Name" :sort-keys="columns" :order="order" :ascending="ascending" @sort="sort" :headers="['操作', '累计请求', '请求占比', '错误', '每秒请求', 'P50 (ms)', 'P95 (ms)', 'P99 (ms)']" :rows="rows"
      :empty="filter ? '没有匹配的 RPC 操作' : '尚未收到可统计的元数据请求'" v-slot="{ row, labels }">
      <td :data-label="labels[0]"><code>{{ row.Name }}</code></td>
      <td :data-label="labels[1]">{{ number(row.Calls) }}</td>
      <td :data-label="labels[2]"><div class="share"><meter :value="row.Calls" :max="totals || 1" :aria-label="row.Name + ' 请求占比'" />{{ decimal(100 * row.Calls / (totals || 1), 1) }}%</div></td>
      <td :data-label="labels[3]">{{ number(row.Failures) }}</td>
      <td :data-label="labels[4]">{{ decimal(row.QPS, 2) }}</td>
      <td :data-label="labels[5+i]" v-for="(q,i) in ['P50MS','P95MS','P99MS']" :key="q">{{ decimal(row[q], 3) }}</td>
    </DataTable>
    <p class="muted note">每秒请求数按最近 60 秒计算。{{ volume ? "当前卷最后一个会话结束后清除统计" : "累计值从元数据服务启动时计算" }}。延迟为服务端处理时长的估计分位数，错误数包括文件不存在等文件系统返回值。</p>
  </section>
</template>
<style scoped>
.rpc-panel .actions { flex: 1; justify-content: flex-end; }
.rpc-panel .actions > * { width: auto; max-width: 100%; }
.share { display: flex; align-items: center; gap: 8px; white-space: nowrap; }
.direction { padding-inline: 10px; }
@media(min-width:721px) {
  .rpc-panel :deep(th:not(:first-child)), .rpc-panel td:not(:first-child) { text-align: right; white-space: nowrap; }
  .share { justify-content: end; }
}
.share meter { width: 68px; height: 12px; }
meter::-webkit-meter-optimum-value { background: var(--accent); }
@media(max-width: 690px) {
  .rpc-panel .actions { flex-basis:100%; justify-content: flex-start; }
  .rpc-panel .actions input { flex: 1 1 10rem; min-width: 0; }
}
</style>
