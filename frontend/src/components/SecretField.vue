<script setup>
import { ref } from "vue";
defineOptions({ inheritAttrs: false });
const props = defineProps({
  label: String,
  name: String,
  initiallyHidden: Boolean,
});
const model = defineModel({ type: String, default: "" });
const visible = ref(!props.initiallyHidden);
</script>
<template>
  <div>
    <label v-if="label" :for="'field-' + name">{{ label }}</label>
    <div class="secret-control">
      <input
        :id="'field-' + name"
        :name="name"
        :type="visible ? 'text' : 'password'"
        v-model="model"
        autocomplete="off"
        v-bind="$attrs"
      />
      <button
        type="button"
        :aria-label="
          (visible ? '隐藏' : '显示') + (label || $attrs['aria-label'])
        "
        :aria-pressed="visible"
        @click="visible = !visible"
      >
        <svg
          viewBox="0 0 24 24"
          width="20"
          height="20"
          fill="none"
          stroke="currentColor"
          stroke-width="1.7"
          aria-hidden="true"
        >
          <path d="M2 12s3.8-7 10-7 10 7 10 7-3.8 7-10 7-10-7-10-7Z" />
          <circle cx="12" cy="12" r="3" />
          <path v-if="!visible" d="m4 3 16 18" />
        </svg>
      </button>
    </div>
  </div>
</template>
