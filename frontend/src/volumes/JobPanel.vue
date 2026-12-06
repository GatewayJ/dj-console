<script setup>
import ReportButton from "./ReportButton.vue";
import FeatureState from "./FeatureState.vue";
import DataTable from "../components/DataTable.vue";
import { ops, states } from "./labels.js";
import { stamp } from "../format.js";
defineProps({ data: Array, tab: String, features: Object });
defineEmits(["action"]);
const titles = {
  jobs: "最近 100 条操作",
  backups: "元数据备份",
  changes: "卷元数据变更",
};
const headers = {
  jobs: ["操作", "执行账号", "提交时间", "状态", "结果"],
  backups: ["提交时间", "操作", "状态", "结果"],
  changes: ["操作", "执行时间", "状态", "输出"],
};
</script>
<template>
  <section class="panel">
    <h2>{{ titles[tab] }}</h2>
    <p v-if="tab === 'backups'" class="muted">备份可在本次服务运行期间下载、验证和恢复。需要保留的备份请在服务重启前下载。</p>
    <div class="actions" v-if="tab === 'changes'">
      <FeatureState :enabled="features?.ChangeLog ?? null" />
      <button
        class="primary"
        :disabled="
          !features?.ChangeLog || data.some((j) => j.State === 'running')
        "
        @click="$emit('action', 'changelog')"
      >
        {{ ops.changelog }}
      </button>
      <button
        v-if="features"
        :disabled="data.some((j) => j.State === 'running')"
        @click="
          $emit(
            'action',
            features.ChangeLog ? 'disable-changelog' : 'enable-changelog',
          )
        "
      >
        {{ ops[features.ChangeLog ? "disable-changelog" : "enable-changelog"] }}
      </button>
    </div>
    <button
      class="primary"
      v-if="tab === 'backups'"
      @click="$emit('action', 'backup')"
    >
      {{ ops.backup }}
    </button>
    <DataTable
      :headers="headers[tab]"
      :rows="data"
      :empty="
        tab === 'changes'
          ? '启用卷变更日志后，可按版本或从当前时间采样。'
          : tab === 'backups'
            ? '尚无备份'
            : '暂无记录'
      "
      v-slot="{ row: j }"
    >
      <template v-if="tab === 'jobs'">
        <td>
          {{ ops[j.Action] || j.Action }}
          <template v-if="j.Path">
            <br />
            <small>{{ j.Path }}</small>
          </template>
        </td>
        <td>{{ j.Actor }}</td>
      </template>
      <td v-if="tab === 'changes'">{{ ops[j.Action] }}</td>
      <td>{{ stamp(j.Created) }}</td>
      <td v-if="tab === 'backups'">{{ ops[j.Action] || j.Action }}</td>
      <td>
        <span class="status" :class="j.State">
          {{ states[j.State] || j.State }}
        </span>
      </td>
      <td>
        <ReportButton :job="j" />
        <div
          v-if="j.State === 'succeeded' && j.Action === 'backup'"
          class="actions"
        >
          <a class="button" :href="'/api/jobs/' + encodeURIComponent(j.ID) + '/artifact'">
            下载
          </a>
          <button @click="$emit('action', 'verify-backup', { BackupID: j.ID })">
            {{ tab === "jobs" ? "验证备份" : "验证" }}
          </button>
          <button
            v-if="tab === 'backups'"
            @click="$emit('action', 'recover', { BackupID: j.ID })"
          >
            恢复到新服务
          </button>
        </div>
        <a
          v-if="j.State === 'succeeded' && j.Action === 'debug'"
          class="button"
          :href="'/api/jobs/' + encodeURIComponent(j.ID) + '/artifact'"
        >
          下载诊断包
        </a>
      </td>
    </DataTable>
  </section>
</template>
