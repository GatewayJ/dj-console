<script setup>
defineProps({ enabled: { type: Boolean, default: null }, detail: String });
</script>
<template>
  <span class="status" :class="{ inactive: enabled !== true }">
    {{ enabled == null ? "状态未知" : enabled ? "已启用" : "已关闭"
    }}{{ detail ? " · " + detail : "" }}
  </span>
</template>
