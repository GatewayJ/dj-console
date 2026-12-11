<script setup>
import { reactive, ref } from "vue";
import { notify } from "./feedback.js";
import SecretField from "./SecretField.vue";
const props = defineProps({
  fields: Array,
  help: String,
  submitLabel: String,
  submit: Function,
});
const emit = defineEmits(["close"]);
const values = reactive(
  Object.fromEntries(
    props.fields.map((f) => [f.name, f.value ?? f.options?.[0][0] ?? ""]),
  ),
);
const confirmation = props.fields.find(f => f.name === 'Confirm');
const busy = ref(false),
  error = ref("");
async function save() {
  if (busy.value) return;
  busy.value = true;
  try {
    await props.submit({ ...values });
    notify(props.submitLabel === "提交任务" ? "任务已提交" : "操作成功");
    emit("close");
  } catch (err) {
    notify("操作失败，请检查表单提示。", true);
    error.value = err.message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <form class="form" @submit.prevent="save">
    <p v-if="help" :class="confirmation ? 'warn' : 'muted'">{{ help }}</p>
    <template v-for="field in fields" :key="field.name">
      <SecretField
        v-if="field.type === 'password'"
        :label="field.label"
        :name="field.name"
        :required="field.required !== false"
        v-model="values[field.name]"
      />
      <label v-else>
        {{ field.label }}
        <select
          v-if="field.options"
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
          :name="field.name"
          required
          @change="values[field.name] = $event.target.files[0]"
        />
        <input
          v-else
          :type="field.type || 'text'"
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
        {{ submitLabel }}
      </button>
      <button type="button" @click="emit('close')">取消</button>
    </div>
  </form>
</template>
