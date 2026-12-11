<script setup>
import DataTable from "../components/DataTable.vue";
import Metrics from "../components/Metrics.vue";
import { stamp } from "../format.js";
import { number, stsStatus, duration } from "./metrics.js";
defineProps({ mounts: Object, at: String });
defineEmits(["select"]);
const modes = { storage: "存储服务签发", custom: "独立 STS", aws: "AWS STS" };
</script>
<template>
  <Metrics :rows="[['对象存储服务',mounts.Storage?.length || 0, 'database'],['活跃 RPC 挂载',number(mounts.Active), 'network'],['STS 签发成功',number(mounts.STS.Issued), 'key'],['STS 签发失败',number(mounts.STS.Failed), 'alert']]"/>
  <section class="panel">
    <h2>STS 凭证</h2>
    <DataTable class="metric-table" :headers="['签发服务','最近结果','成功 / 失败','最近成功','最近失败','最早到期','剩余时间']" :rows="mounts.Storage"
      empty="尚未配置对象存储服务" v-slot="{row, labels}">
      <td :data-label="labels[0]">{{ row.Name || row.Endpoint }}</td>
      <td :data-label="labels[1]"><span :class="{warn: !row.STSConfigured || stsStatus(row.STS,at).includes('失败')}">{{ row.STSConfigured ? stsStatus(row.STS,at) : '配置不完整' }}</span></td>
      <td :data-label="labels[2]">{{ number(row.STS.Issued) }} / {{ number(row.STS.Failed) }}</td>
      <td :data-label="labels[3]">{{ stamp(row.STS.LastIssued) }}</td><td :data-label="labels[4]">{{ stamp(row.STS.LastFailure) }}</td>
      <td :data-label="labels[5]">{{ stamp(row.STS.Expires) }}</td>
      <td :data-label="labels[6]">{{ Date.parse(row.STS.Expires) <= Date.parse(at) ? "已到期" : duration(at,row.STS.Expires) }}</td>
    </DataTable>
    <p class="note muted">统计本次 Console 启动后的签发请求。到期时间取活跃挂载中各桶最近一次凭证的最早到期时间。客户端按需刷新，重启后尚未观测到的凭证显示为「—」。</p>
  </section>
  <section class="panel" v-for="entry in mounts.Storage" :key="entry.Endpoint">
    <div class="bar"><h2>{{ entry.Name || entry.Endpoint }}</h2><span class="status-chip" :class="{amber: !entry.STSConfigured}">{{ entry.STSConfigured ? '已配置 STS' : '检查 STS 配置' }}</span></div>
    <p v-if="entry.STSProblem" class="error">{{ entry.STSProblem }}</p>
    <dl class="facts">
      <div><dt>服务地址</dt><dd>{{ entry.Endpoint }}</dd></div>
      <div><dt>客户端地址</dt><dd>{{ entry.ClientEndpoint || entry.Endpoint }}</dd></div>
      <div><dt>{{ modes[entry.STSMode] || 'STS' }} · {{ entry.Region || '默认区域' }}</dt><dd>{{ entry.STSEndpoint || '—' }}</dd></div>
      <div><dt>活跃挂载</dt><dd>{{ number(entry.Active) }}</dd></div>
    </dl>
    <DataTable class="metric-table" :headers="['文件系统','存储桶','挂载管理']" :rows="entry.Volumes" empty="暂未观察到此地址的卷绑定" v-slot="{row, labels}">
      <td :data-label="labels[0]">{{ row.Name }}</td><td :data-label="labels[1]">{{ row.Buckets?.join('、') || '—' }}</td>
      <td :data-label="labels[2]"><button class="link" @click="$emit('select',row.Name,'connection')">连接指南</button></td>
    </DataTable>
  </section>
  <section class="panel" v-if="mounts.UnboundVolumes?.length">
    <h2>待确认的卷</h2>
    <DataTable class="metric-table" :headers="['文件系统','原因']" :rows="mounts.UnboundVolumes" v-slot="{row, labels}">
      <td :data-label="labels[0]"><button class="link" @click="$emit('select',row.Name,'connection')">{{ row.Name }}</button></td><td :data-label="labels[1]">{{ row.Reason }}</td>
    </DataTable>
  </section>
</template>
