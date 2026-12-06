<script setup>
import { stamp } from "../format.js";
import ReportButton from "./ReportButton.vue";
import { states } from "./labels.js";
defineProps({ job: Object });
</script>
<template>
  <div class="last-run">
    <template v-if="job">
      <div class="inline">
        <span class="status" :class="job.State">{{ states[job.State] || job.State }}</span>
        <small>最近执行 {{ stamp(job.Created) }}</small>
      </div>
      <ReportButton :job="job" preview />
    </template>
    <small v-else>暂无执行记录</small>
  </div>
</template>
