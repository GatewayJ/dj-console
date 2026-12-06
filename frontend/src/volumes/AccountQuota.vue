<script setup>
import FeatureState from "./FeatureState.vue";
import { ops } from "./labels.js";
import { ref } from "vue";
import { api, volumeURL } from "../api.js";
const props = defineProps({
  volume: String,
  features: Object,
  changing: Boolean,
});
const emit = defineEmits(["submitted", "action"]);
const op = ref("list"),
  scope = ref("UID"),
  id = ref(1000),
  capacity = ref(""),
  inodes = ref(""),
  busy = ref(false),
  error = ref("");
async function submit() {
  busy.value = true;
  error.value = "";
  try {
    const args = { Op: "account-quota", Kind: op.value };
    if (!["list", "repair"].includes(op.value))
      args[scope.value] = Number(id.value);
    if (op.value === "set") {
      if (capacity.value !== "") args.Capacity = Number(capacity.value);
      if (inodes.value !== "") args.Inodes = Number(inodes.value);
    }
    await api.post(volumeURL(props.volume) + "/jobs", args);
    emit("submitted");
  } catch (e) {
    error.value = e.message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <section class="panel">
    <h2>用户与用户组配额</h2>
    <div class="actions">
      <FeatureState :enabled="features?.UserGroupQuota ?? null" />
      <button
        v-if="features"
        :disabled="changing"
        @click="
          emit(
            'action',
            features.UserGroupQuota
              ? 'disable-account-quota'
              : 'enable-account-quota',
          )
        "
      >
        {{
          ops[
            features.UserGroupQuota
              ? "disable-account-quota"
              : "enable-account-quota"
          ]
        }}
      </button>
    </div>
    <form class="form" @submit.prevent="submit">
      <label>
        配额操作
        <select v-model="op">
          <option
            v-for="[key, label] in [
              ['list', '列出全部配额'],
              ['get', '查询'],
              ['set', '设置'],
              ['check', '核查'],
              ['repair', '修复全卷配额统计'],
              ['delete', '移除'],
            ]"
            :key="key"
            :value="key"
          >
            {{ label }}
          </option>
        </select>
      </label>
      <template v-if="!['list', 'repair'].includes(op)">
        <label>
          对象
          <select v-model="scope">
            <option>UID</option>
            <option>GID</option>
          </select>
        </label>
        <label>
          编号
          <input
            type="number"
            :min="scope === 'UID' ? 1 : 0"
            max="4294967295"
            required
            v-model="id"
          />
        </label>
      </template>
      <template v-if="op === 'set'">
        <label>
          容量上限（GiB）
          <input type="number" min="0" v-model="capacity" />
        </label>
        <label>
          inode 上限
          <input type="number" min="0" v-model="inodes" />
        </label>
      </template>
      <p v-if="error" role="alert" class="error">{{ error }}</p>
      <button :disabled="busy">提交配额任务</button>
    </form>
  </section>
</template>
