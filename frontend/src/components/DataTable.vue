<script setup>
defineProps({
  headers: Array,
  rows: Array,
  empty: { type: String, default: "暂无记录" },
});
</script>
<template>
  <div v-if="rows?.length" class="table-scroll data-table" :class="{ 'many-columns': headers.length >= 5 }">
    <table>
      <thead>
        <tr>
          <th v-for="header in headers" :key="header" scope="col">{{ header }}</th>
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
  </div>
  <p v-else class="empty">{{ empty }}</p>
</template>
