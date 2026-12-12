<script setup>
import { computed, reactive, ref } from "vue";
import { notify } from "./feedback.js";
import SecretField from "./SecretField.vue";
const props = defineProps({
  fields: Array,
  help: String,
  submitLabel: String,
  successMessage: { type: String, default: "操作成功" },
  busyLabel: { type: String, default: "正在提交…" },
  submit: Function,
});
const emit = defineEmits(["close", "busy"]);
const values = reactive(
  Object.fromEntries(
    props.fields.map((f) => [f.name, f.value ?? f.options?.[0][0] ?? ""]),
  ),
);
const visibleFields = computed(() => props.fields.filter(field => !field.when || field.when(values)));
const confirmation = props.fields.find(f => f.name === 'Confirm');
const busy = ref(false),
  error = ref("");
async function save() {
  if (busy.value) return;
  busy.value = true;
  emit("busy", true);
  try {
    const message = await props.submit(Object.fromEntries(visibleFields.value.map(({ name }) => [name, values[name]])));
    notify(typeof message === "string" ? message : props.successMessage);
    emit("close");
  } catch (err) {
    notify(err.message, true);
    error.value = err.message;
  } finally {
    busy.value = false;
    emit("busy", false);
  }
}
</script>
<template>
  <form class="form" @submit.prevent="save">
    <p v-if="help" :class="confirmation ? 'warn' : 'muted'">{{ help }}</p>
    <template v-for="field in visibleFields" :key="field.name">
      <SecretField
        v-if="field.type === 'password'"
        :label="field.label"
        :disabled="busy"
        :name="field.name"
        :required="field.required !== false"
        v-model="values[field.name]"
      />
      <label v-else>
        {{ field.label }}
        <select
          v-if="field.options"
          :disabled="busy"
          :name="field.name"
          v-model="values[field.name]"
        >
          <option
            v-for="[value, label] in field.options"
            :key="value"
            :value="value"
          >
            {{ label }}
          </option>
        </select>
        <input
          v-else-if="field.type === 'file'"
          type="file"
          :disabled="busy"
          :name="field.name"
          required
          @change="values[field.name] = $event.target.files[0]"
        />
        <input
          v-else
          :type="field.type || 'text'"
          :disabled="busy"
          :name="field.name"
          v-model="values[field.name]"
          :required="field.required !== false"
          :min="field.min"
          :max="field.max"
          :pattern="field.pattern"
          :placeholder="field.placeholder"
          autocomplete="off"
        />
      </label>
    </template>
    <div class="error" role="alert">{{ error }}</div>
    <div class="actions">
      <button :class="confirmation ? 'danger' : 'primary'" type="submit"
        :disabled="busy || (confirmation?.placeholder && values.Confirm !== confirmation.placeholder)">
        {{ busy ? busyLabel : submitLabel }}
      </button>
      <button type="button" :disabled="busy" @click="emit('close')">取消</button>
    </div>
  </form>
</template>
