<script setup>
import Skeleton from "../components/Skeleton.vue";
import Icon from "../components/Icon.vue";
import { computed, ref, watch } from "vue";
import { api } from "../api.js";
import { useResource } from "../useResource.js";
import { stamp } from "../format.js";
import DataTable from "../components/DataTable.vue";
import Metrics from "../components/Metrics.vue";
import PoolPanel from "./PoolPanel.vue";
import RpcPanel from "./RpcPanel.vue";
import StoragePanel from "./StoragePanel.vue";
import { useMonitoring } from "./useMonitoring.js";
import { duration, metricTotal, number, channelLabel, serviceStatus } from "./metrics.js";

const props = defineProps({ page: String, selectedVolume: String });
defineEmits(["select"]);
const { data, busy, error, paused, refresh } = useMonitoring();
const {data: volumes, error: volumeError, refresh: reloadVolumes} = useResource(
  () => props.page,
  (page, signal) => page === "overview" ? api.get("/api/volumes", signal) : null,
);
const guideVolume = computed(() => props.page === "overview"
  ? volumes.value?.find(v => v.Name === props.selectedVolume)?.Name
  : props.selectedVolume);
const titles = { overview: "系统概览", metadata: "元数据服务", storage: "对象存储" };
const md = computed(() => data.value?.Metadata);
const mounts = computed(() => data.value?.Mounts);
const operationCount = computed(() => metricTotal(md.value?.Operations, "QPS"));
const volumeRows = computed(() => (volumes.value ?? []).map(v => ({
  ...v, ...mounts.value?.VolumeCounts?.[v.Name],
})));
const channels = computed(() => Object.entries(mounts.value?.ChannelCounts ?? {})
  .map(([key,count]) => ({ name:channelLabel(key), count })).sort((a,b) => b.count-a.count));
const section = ref("pools");
const recoveryOffset = ref(0), pageSize = 50;
const {data: recovery, error: recoveryError, pending: recoveryPending} = useResource(
  () => [props.page === "metadata" && section.value === "recovery", data.value?.SampledAt, recoveryOffset.value],
  ([selected, stamp, offset], signal) => selected && stamp
    ? api.get("/api/monitoring?" + new URLSearchParams({view:"sessions",state:"recovery",limit:pageSize,offset}), signal)
    : null,
);
watch(recovery, sample => {
  if (sample && recoveryOffset.value && recoveryOffset.value >= sample.Total)
    recoveryOffset.value = Math.max(0, Math.floor((sample.Total-1)/pageSize)*pageSize);
});
const sections = { pools: "连接池", rpc: "RPC 性能", recovery: "会话恢复" };
function reload() {
  refresh();
  if (props.page === "overview") reloadVolumes();
}
</script>
<template>
  <div class="monitor">
    <div class="head">
      <h1>{{ titles[page] }}</h1>
      <div class="actions refresh-controls">
        <small v-if="data">采样于 <time>{{ stamp(data.SampledAt) }}</time></small>
        <button @click="paused = !paused" :aria-pressed="paused">{{ paused ? "恢复自动刷新" : "暂停自动刷新" }}</button>
        <button class="with-icon" @click="reload" :disabled="busy"><Icon name="refresh" />{{ busy ? "采样中…" : "刷新" }}</button>
      </div>
    </div>
    <p class="error" v-if="error" role="alert">{{ error }}{{ data ? "，显示上一次采样。" : "" }}</p>
    <Skeleton v-if="!data && busy" />
    <template v-if="data">
      <StoragePanel v-if="page === 'storage'" :mounts="mounts" :at="data.SampledAt" @select="(name,tab) => $emit('select', name,tab)" />
      <template v-else>
        <Metrics v-if="page === 'overview'" :rows="[
          ['文件系统',number(volumes?.length), 'layers'],['活跃 RPC 挂载',number(mounts.Active), 'network'],
          ['RPC 请求 / 秒',md ? number(operationCount,2) : '—', 'pulse'],['STS 签发失败',number(mounts.STS.Failed), 'alert']
        ]" />
        <Metrics v-else :rows="[
          ['活跃 RPC 挂载',number(mounts.Active), 'network'],
          ['数据库连接 · 使用中 / 已连接',md ? number(metricTotal(md.Pools,'InUse')) + ' / ' + number(metricTotal(md.Pools,'Open')) : '—', 'database'],
          ['RPC 请求 / 秒',md ? number(operationCount,2) : '—', 'pulse'],
          ['正在恢复', number(mounts.Recovering), 'clock']
        ]" />
        <div class="monitor-grid">
          <section class="panel service-summary">
            <div class="bar"><h2>Metadata Server</h2>
              <span class="status-chip" :class="{amber: !md, neutral: data.Status === 'idle'}">{{ serviceStatus[data.Status] }}</span>
            </div>
            <dl class="facts">
              <div><dt>部署方式</dt><dd>{{ data.External ? "独立管理" : "Console 按需启动" }}</dd></div>
              <div><dt>服务版本</dt><dd>{{ md?.Version || "—" }}</dd></div>
              <div><dt>运行时间</dt><dd>{{ duration(md?.StartedAt,data.SampledAt) }}</dd></div>
              <div><dt>独立 HTTPS 读取端口</dt><dd>{{ md ? md.ReadPort || '未启用' : '—' }}</dd></div>
              <div><dt>每个连接池上限</dt><dd>{{ number(md?.PoolLimit) }}</dd></div>
              <div><dt>会话保留时间</dt><dd>{{ md?.LeaseSeconds ? md.LeaseSeconds + ' 秒' : '—' }}</dd></div>
            </dl>
            <p v-if="!md" class="note" :class="data.Status === 'idle' ? 'muted' : 'warn'">
              {{ data.Status === "idle" ? "服务将在需要处理元数据请求时启动。" :
                data.Status === "offline" ? "请检查元数据服务进程和 Console 的会话目录。" :
                "无法读取服务指标，请检查 djfs 版本和本机服务连接。" }}
            </p>
            <a v-if="page === 'overview'" href="#metadata">查看连接池和 RPC 性能 →</a>
          </section>
          <section class="panel channel-panel">
            <div class="bar"><h2>元数据读取通道</h2><span class="muted">挂载数</span></div>
            <div v-for="item in channels" :key="item.name" class="channel-item">
              <div>{{ item.name }}<strong>{{ item.count }}</strong></div>
              <progress :value="item.count" :max="mounts.Active + mounts.Recovering" :aria-label="item.name" />
            </div>
            <div v-if="!channels.length" class="empty">
              <Icon name="network" :size="24" /><p>当前没有 RPC 挂载</p>
              <button v-if="guideVolume" class="link" @click="$emit('select', guideVolume, 'connection')">查看 {{ guideVolume }} 的连接指南</button>
              <a v-else href="#files">选择文件系统</a>
            </div>
            <p class="note muted">元数据修改、文件锁和 STS 凭证请求经过 Console。客户端直接读写对象存储中的文件内容。</p>
          </section>
        </div>
        <template v-if="page === 'overview'">
          <section class="panel">
            <div class="bar"><h2>文件系统与挂载</h2><a href="#files">管理文件系统 →</a></div>
            <p role="alert" v-if="volumeError" class="error">{{ volumeError }}</p>
            <Skeleton v-else-if="!volumes" />
            <DataTable class="metric-table" v-else :headers="['卷名','租户','数据库','活跃 RPC 挂载','恢复中','操作']" :rows="volumeRows"
              empty="在文件系统页面创建或接入卷后，可在这里查看挂载状态。" v-slot="{row, labels}">
              <td :data-label="labels[0]"><button class="link" @click="$emit('select',row.Name,'status')">{{ row.Name }}</button></td>
              <td :data-label="labels[1]">{{ row.Tenant }}</td><td :data-label="labels[2]">{{ row.Engine }}</td><td :data-label="labels[3]">{{ row.Active || 0 }}</td><td :data-label="labels[4]">{{ row.Recovering || 0 }}</td>
              <td :data-label="labels[5]"><div class="actions"><button @click="$emit('select',row.Name,'sessions')">挂载客户端</button>
                <button @click="$emit('select',row.Name,'connection')">连接指南</button></div></td>
            </DataTable>
          </section>
        </template>
        <template v-else>
          <nav class="tabs" aria-label="元数据服务指标">
            <button v-for="(label,id) in sections" :key="id" :class="{active: section===id}" :aria-pressed="section===id" @click="section=id">{{ label }}</button>
          </nav>
          <section v-if="section === 'recovery'" class="panel">
            <h2>会话恢复</h2>
            <dl class="facts">
              <div><dt>正在恢复</dt><dd>{{ mounts.Recovering }}</dd></div><div><dt>已恢复</dt><dd>{{ mounts.Recovered }}</dd></div>
              <div><dt>重试次数</dt><dd>{{ mounts.RecoveryRetries }}</dd></div><div><dt>恢复失败</dt><dd>{{ mounts.RecoveryFailures }}</dd></div>
              <div><dt>最近成功恢复</dt><dd>{{ stamp(mounts.LastRecovery) }}</dd></div>
            </dl>
            <p class="muted note">Console 重启后可重新连接仍在运行的原会话。元数据服务退出或会话过期后，请在客户端卸载原挂载点，使用连接指南中的命令重新挂载。</p>
            <p v-if="recoveryError" class="error" role="alert">{{ recoveryError }}</p>
            <Skeleton v-else-if="recoveryPending" />
            <DataTable v-else class="metric-table" :headers="['卷名','SID','恢复状态','最近恢复时间']"
              :rows="recovery?.Sessions"
              empty="当前没有正在恢复或已恢复的挂载" v-slot="{row, labels}">
              <td :data-label="labels[0]"><button class="link" @click="$emit('select',row.Volume,'sessions')">{{ row.Volume }}</button></td>
              <td :data-label="labels[1]">{{row.Metadata?.SID || '—'}}</td><td :data-label="labels[2]">{{ row.State==="recovering" ? "恢复中" : "已恢复" }}</td><td :data-label="labels[3]">{{stamp(row.RecoveredAt)}}</td>
            </DataTable>
            <div class="pagination" v-if="recovery && recovery.Total > pageSize">
              <span>共 {{ recovery.Total }} 条 · 第 {{ recoveryOffset / pageSize + 1 }} / {{ Math.ceil(recovery.Total / pageSize) }} 页</span>
              <button @click="recoveryOffset -= pageSize" :disabled="!recoveryOffset">上一页</button>
              <button @click="recoveryOffset += pageSize" :disabled="recoveryOffset + pageSize >= recovery.Total">下一页</button>
            </div>
          </section>
          <p v-else-if="!md" class="empty">待元数据服务提供运行指标后显示。</p>
          <PoolPanel v-else-if="section === 'pools'" :pools="md.Pools" />
          <RpcPanel v-else :operations="md.Operations" />
        </template>
      </template>
      <p class="muted note">Console 启动于 <time>{{ stamp(data.ConsoleStartedAt) }}</time>。会话恢复与 STS 统计从本次启动开始计算。{{ paused ? "自动刷新已暂停。" : "每 10 秒刷新一次。" }}</p>
    </template>
  </div>
</template>
<style scoped>
.monitor .head { margin-bottom: 16px; }
.refresh-controls button { font-size: 13px; min-height: 36px; }
.monitor-grid { display: grid; grid-template-columns: minmax(0,1.7fr) minmax(0,1fr); gap: 16px; margin: 16px 0; }
.monitor-grid .panel { margin:0; }
.monitor-grid .facts { grid-template-columns: repeat(3,minmax(0,1fr)); }
.monitor a { display: inline-block; color:var(--accent); font-size:14px; font-weight:600; text-decoration:none; }
.monitor a:hover { text-decoration:underline; }
.service-summary a { margin-top: 12px; }
.channel-item { margin:12px 0; font-size:14px; }
.channel-item strong { float:right; font-variant-numeric:tabular-nums; }
.channel-item progress { width:100%; display:block; height:9px; margin-top:5px; }
@media(max-width:900px) { .monitor-grid {grid-template-columns:1fr;} }
@media(max-width:600px) {
  .monitor-grid .facts { grid-template-columns: repeat(2,minmax(0,1fr)); }
  .refresh-controls { display: contents; }
  .refresh-controls small { order: 1; width: 100%; }
  .refresh-controls button { padding-inline: 8px; }
  .monitor .head { justify-content: start; }
  .monitor .head h1 { margin-right: auto; }
}
</style>
