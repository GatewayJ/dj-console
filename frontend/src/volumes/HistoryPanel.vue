<script setup>
import { computed } from "vue";
import { bytes, stamp } from "../format.js";
import Metrics from "../components/Metrics.vue";
import DataTable from "../components/DataTable.vue";
const props = defineProps({ data: Object });
const rates = computed(() => {
  const fmt = (key, fn) =>
    props.data.performance.values?.[key] == null
      ? "无样本"
      : fn(props.data.performance.values[key]);
  return [
    ["每秒操作", fmt("ops", (v) => v.toFixed(1))],
    ["读取速率", fmt("read", (v) => bytes(v) + "/s")],
    ["写入速率", fmt("write", (v) => bytes(v) + "/s")],
    ["操作延迟 P95", fmt("p95", (v) => v.toFixed(2) + " ms")],
  ];
});
</script>
<template>
  <section class="panel">
    <h2>客户端性能 · 最近五分钟</h2>
    <Metrics v-if="data.performance.enabled" :rows="rates" />
    <p v-else class="empty">
      {{
        data.performance.error ||
        "接入采集挂载客户端指标的 Prometheus 后可查看吞吐、操作数和延迟。"
      }}
    </p>
  </section>
  <section class="panel">
    <h2>本次运行的最近 96 次容量采样</h2>
    <DataTable
      :headers="['时间', '已用空间', '已用 inode', '挂载客户端']"
      :rows="data.points.map(([t, b, i, c]) => [stamp(t), bytes(b), i, c])"
      empty="每五分钟采样一次，访问卷概况也会更新采样"
    />
  </section>
</template>
