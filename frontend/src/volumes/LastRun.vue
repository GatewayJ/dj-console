<script setup>
import { stamp } from "../format.js";
import { states } from "./labels.js";
defineProps({ job: Object });
</script>
<template>
  <div class="last-run">
    <template v-if="job">
      <small>最近执行 {{ stamp(job.Created) }}</small>
      <span class="status" :class="job.State">{{
        states[job.State] || job.State
      }}</span>
      <details v-if="job.Detail">
        <summary>查看结果</summary>
        <pre>{{ job.Detail }}</pre>
      </details>
    </template>
    <small v-else>暂无执行记录</small>
  </div>
</template>
