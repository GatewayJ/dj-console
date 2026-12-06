<script setup>
import { ref, onMounted, onBeforeUnmount, useId } from "vue";
defineProps({ title: String });
const emit = defineEmits(["close"]);
const dialog = ref(null);
const titleId = useId();
onMounted(() => dialog.value.showModal());
onBeforeUnmount(() => dialog.value.close());
</script>
<template>
  <dialog
    id="dialog"
    ref="dialog"
    :aria-labelledby="titleId"
    @cancel.prevent="emit('close')"
  >
    <div id="modal">
      <h2 :id="titleId">{{ title }}</h2>
      <slot />
    </div>
  </dialog>
</template>
