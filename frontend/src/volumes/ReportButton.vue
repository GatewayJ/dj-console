<script setup>
import { computed, ref } from "vue";
import ReportDialog from "./ReportDialog.vue";
import { count, jobReport } from "./jobReport.js";
const props = defineProps({ job: Object, preview: Boolean });
const selected = ref(null);
const report = computed(() => jobReport(props.job));
</script>
<template>
  <template v-if="preview">
    <strong class="result-title">{{ report.title }}</strong>
    <small v-if="report.scan">扫描 {{ count(report.scan.total) }} 个对象<template v-if="report.scan.skipped != null">，跳过 {{ count(report.scan.skipped) }} 个</template>。</small>
    <small v-else-if="report.metrics.length">{{ report.metrics.map(([label, value]) => label + ' ' + value).join('，') }}</small>
    <small v-else-if="report.notices.length">已保存的日志含 {{ report.notices.length }} 条警告或错误。</small>
  </template>
  <button type="button" class="report-link" @click="selected = job">查看报告</button>
  <ReportDialog v-if="selected" :selected="selected" @close="selected = null" />
</template>
