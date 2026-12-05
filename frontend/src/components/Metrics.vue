<script setup>
defineProps({ rows: Array });
</script>
<template>
  <div class="metrics">
    <div class="metric" v-for="[label, value] in rows" :key="label">
      <span>{{ label }}</span>
      <strong>{{ value }}</strong>
    </div>
  </div>
</template>
