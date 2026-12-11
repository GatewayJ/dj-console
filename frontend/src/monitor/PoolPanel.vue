<script setup>
import DataTable from "../components/DataTable.vue";
import { number } from "./metrics.js";
defineProps({ pools: Array });
</script>
<template>
  <section class="panel">
    <h2>PostgreSQL 连接池</h2>
    <DataTable class="metric-table" :headers="['连接池 / 卷', '会话引用', '使用中', '空闲', '已连接 / 上限', '累计等待', '平均等待 (ms)', '事务重试']"
      :rows="pools" empty="当前没有活跃的连接池" v-slot="{ row, labels }">
      <td :data-label="labels[0]"><span><b>#{{ row.ID }}</b> {{ row.Volumes?.join('、') || '—' }}</span></td>
      <td :data-label="labels[1]">{{ number(row.References) }}</td>
      <td :data-label="labels[2]">{{ number(row.InUse) }}</td>
      <td :data-label="labels[3]">{{ number(row.Idle) }}</td>
      <td :data-label="labels[4]"><div class="level">{{ row.Open }} / {{ row.Limit }}
        <meter v-if="row.Limit" min="0" :max="row.Limit" :value="row.Open" :aria-label="'连接池 ' + row.ID + ' 已连接数量'" />
      </div></td>
      <td :data-label="labels[5]">{{ number(row.WaitCount) }}</td>
      <td :data-label="labels[6]">{{ row.WaitCount ? number(row.WaitMS / row.WaitCount, 3) : "—" }}</td>
      <td :data-label="labels[7]">{{ number(row.TxRetries) }}</td>
    </DataTable>
    <p class="muted note">等待次数和时间从连接池创建时累计。事务重试统计当前会话。</p>
  </section>
</template>
<style scoped>
.level { display:grid; gap:3px; }
.level meter { width: 84px; height: 12px; }
</style>
