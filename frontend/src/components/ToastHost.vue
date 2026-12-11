<script setup>
import { notice } from "./feedback.js";
import Icon from "./Icon.vue";
</script>
<template>
  <div class="toast-host" role="status" aria-atomic="true">
    <Transition name="toast">
      <div v-if="notice" class="toast-body" :class="{ failure: notice.failed }">
        <Icon :name="notice.failed ? 'alert' : 'check'" :size="18" />
        {{ notice.message }}
        <button type="button" class="icon-button" aria-label="关闭提示" @click="notice = null"><Icon name="close" /></button>
      </div>
    </Transition>
  </div>
</template>
