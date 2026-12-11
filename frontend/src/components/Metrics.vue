<script setup>
import Icon from "./Icon.vue";
defineProps({ rows: Array });
</script>
<template>
  <div class="metrics">
    <div class="metric" v-for="[label, value, icon] in rows" :key="label">
      <span>{{ label }}<Icon v-if="icon" :name="icon" :size="18" /></span>
      <strong>{{ value }}</strong>
    </div>
  </div>
</template>
