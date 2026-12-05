<script setup>
defineProps({
  headers: Array,
  rows: Array,
  empty: { type: String, default: "暂无记录" },
});
</script>
<template>
  <table v-if="rows?.length">
    <thead>
      <tr>
        <th v-for="header in headers" :key="header">{{ header }}</th>
      </tr>
    </thead>
    <tbody>
      <tr v-for="(row, index) in rows" :key="index">
        <slot :row="row">
          <td v-for="(cell, i) in row" :key="i">{{ cell }}</td>
        </slot>
      </tr>
    </tbody>
  </table>
  <p v-else class="empty">{{ empty }}</p>
</template>
