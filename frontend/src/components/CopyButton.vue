<script setup>
import { ref, onBeforeUnmount } from "vue";
const props = defineProps({ label: String, text: String });
const message = ref("");
let timer;
async function copy() {
  try {
    await navigator.clipboard.writeText(props.text);
    message.value = "已复制";
  } catch (err) {
    message.value = err.message;
  }
  clearTimeout(timer);
  timer = setTimeout(() => (message.value = ""), 1500);
}
onBeforeUnmount(() => clearTimeout(timer));
</script>
<template>
  <button type="button" @click="copy">{{ message || label }}</button>
</template>
