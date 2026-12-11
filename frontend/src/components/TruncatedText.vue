<script setup>
defineProps({ text: String });
</script>
<template>
  <span class="clipped" :title="text" tabindex="0">{{ text }}</span>
</template>
<style scoped>
.clipped {
  display: block;
  max-width: min(28ch, 100%);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.clipped:focus, .clipped:active { white-space: normal; overflow-wrap: anywhere; outline-color: var(--focus); }
</style>
