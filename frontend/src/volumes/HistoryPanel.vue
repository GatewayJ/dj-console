<script setup>
import { computed } from "vue";
import { bytes, stamp } from "../format.js";
import Metrics from "../components/Metrics.vue";
import DataTable from "../components/DataTable.vue";
import { useMonitoring } from "../monitor/useMonitoring.js";
import RpcPanel from "../monitor/RpcPanel.vue";
import { serviceStatus } from "../monitor/metrics.js";
const props = defineProps({ data: Object, volume: String });
const {data: monitor, error: monitorError} = useMonitoring(() => new URLSearchParams({view:"operations", volume:props.volume}).toString());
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
    <template v-if="data.performance.enabled">
      <Metrics :rows="rates" />
      <p class="muted">查询时间 {{ stamp(data.performance.sampledAt) }} · 每分钟更新</p>
    </template>
    <p v-else class="empty">
      {{
        data.performance.error ||
        "接入采集挂载客户端指标的 Prometheus 后可查看吞吐、操作数和延迟。"
      }}
    </p>
  </section>
  <p role="alert" class="error" v-if="monitorError">{{ monitorError }}</p>
  <RpcPanel v-if="monitor?.Status === 'online'" :operations="monitor.Operations" :volume="volume" />
  <p class="muted" v-else-if="monitor">元数据服务{{serviceStatus[monitor.Status]}}，当前没有可用的 RPC 指标。</p>
  <section class="panel">
    <h2>本次运行的最近 96 次容量采样</h2>
    <p v-if="data.historyError" class="error" role="alert">{{ data.historyError }}</p>
    <DataTable v-else
      :headers="['时间', '已用空间', '已用 inode', '挂载客户端']"
      :rows="data.points.map(([t, b, i, c]) => [stamp(t), bytes(b), i, c])"
      empty="每五分钟采样一次，访问卷概况也会更新采样"
    />
  </section>
</template>
