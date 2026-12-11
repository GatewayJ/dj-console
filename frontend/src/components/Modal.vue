<script setup>
import { ref, onMounted, onBeforeUnmount, useId } from "vue";
import Icon from "./Icon.vue";
import { notice } from "./feedback.js";
import ToastHost from "./ToastHost.vue";
defineProps({ title: String, drawer: Boolean });
const emit = defineEmits(["close"]);
const dialog = ref(null);
const titleId = useId();
onMounted(() => {
  notice.value = null;
  dialog.value.showModal();
});
onBeforeUnmount(() => dialog.value.close());
</script>
<template>
  <dialog
    id="dialog"
    :class="{ drawer }"
    ref="dialog"
    :aria-labelledby="titleId"
    @cancel.prevent="emit('close')"
  >
    <div id="modal">
      <div class="modal-title">
        <h2 :id="titleId">{{ title }}</h2>
        <button v-if="drawer" class="icon-button" aria-label="关闭详情" @click="emit('close')"><Icon name="close" /></button>
      </div>
      <ToastHost />
      <slot />
    </div>
  </dialog>
</template>
