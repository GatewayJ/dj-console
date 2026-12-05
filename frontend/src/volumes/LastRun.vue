<script setup>
import { stamp } from "../format.js";
import ReportButton from "./ReportButton.vue";
defineProps({ job: Object });
</script>
<template>
  <div class="last-run">
    <template v-if="job">
      <small>最近执行 {{ stamp(job.Created) }}</small>
      <ReportButton :job="job" preview />
    </template>
    <small v-else>暂无执行记录</small>
  </div>
</template>
