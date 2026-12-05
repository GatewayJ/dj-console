<script setup>
import { ref, onMounted } from "vue";
defineProps({ title: String });
const emit = defineEmits(["close"]);
const dialog = ref(null);
onMounted(() => dialog.value.showModal());
</script>
<template>
  <dialog
    id="dialog"
    ref="dialog"
    aria-labelledby="dialog-title"
    @cancel.prevent="emit('close')"
  >
    <div id="modal">
      <h2 id="dialog-title">{{ title }}</h2>
      <slot />
    </div>
  </dialog>
</template>
