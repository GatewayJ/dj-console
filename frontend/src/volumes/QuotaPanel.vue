<script setup>
import { bytes } from "../format.js";
import AccountQuota from "./AccountQuota.vue";
import DataTable from "../components/DataTable.vue";
defineProps({ data: Object, volume: String });
defineEmits(["action", "submitted"]);
</script>
<template>
  <section class="panel">
    <h2>目录配额</h2>
    <button class="primary" @click="$emit('action', 'quota-set')">
      设置配额
    </button>
    <DataTable
      :headers="['目录', '已用 / 容量上限', '已用 / inode 上限', '操作']"
      :rows="Object.entries(data.content || {})"
      empty="此卷尚未设置目录配额"
      v-slot="{ row: [path, q] }"
    >
      <td>{{ path }}</td>
      <td>
        {{ bytes(q.UsedSpace) }} /
        {{ q.MaxSpace > 0 ? bytes(q.MaxSpace) : "无限制" }}
      </td>
      <td>
        {{ q.UsedInodes }} / {{ q.MaxInodes > 0 ? q.MaxInodes : "无限制" }}
      </td>
      <td>
        <button
          v-for="[op, label] in [
            ['quota-check', '核查'],
            ['quota-repair', '修复'],
            ['quota-delete', '移除'],
          ]"
          :key="op"
          @click="$emit('action', op, { Path: path })"
        >
          {{ label }}
        </button>
      </td>
    </DataTable>
  </section>
  <AccountQuota
    :features="data.features"
    :changing="data.rows.some((j) => j.State === 'running')"
    @action="$emit('action', $event)"
    :volume="volume"
    @submitted="$emit('submitted')"
  />
</template>
