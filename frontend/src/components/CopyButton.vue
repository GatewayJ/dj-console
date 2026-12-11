<script setup>
import Icon from "./Icon.vue";
import { copyText } from "./feedback.js";
defineProps({ label: String, text: String, compact: Boolean });
</script>
<template>
  <button type="button" :class="compact ? 'icon-button row-quick' : 'with-icon'"
    :aria-label="label" :title="label" @click="copyText(text)">
    <Icon name="copy" :size="15" /><template v-if="!compact">{{ label }}</template>
  </button>
</template>
