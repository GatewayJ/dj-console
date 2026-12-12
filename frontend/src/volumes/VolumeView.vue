<script setup>
import Skeleton from "../components/Skeleton.vue";
import { ref, watch } from "vue";
import { api, volumeURL } from "../api.js";
import { useResource } from "../useResource.js";
import StatusPanel from "./StatusPanel.vue";
import SessionsPanel from "./SessionsPanel.vue";
import BrowsePanel from "./BrowsePanel.vue";
import QuotaPanel from "./QuotaPanel.vue";
import HistoryPanel from "./HistoryPanel.vue";
import JobPanel from "./JobPanel.vue";
import MaintenancePanel from "./MaintenancePanel.vue";
import CLIPanel from "./CLIPanel.vue";
import GuidePanel from "./GuidePanel.vue";

const props = defineProps({
  name: String,
  tab: String,
  directory: String,
  offset: Number,
});
const emit = defineEmits([
  "action",
  "edit",
  "directory",
  "paginate",
  "submitted",
  "navigate",
]);
const cursors = ref([]);
const directGuide = ref(false);
watch(() => [props.name, props.tab], () => { directGuide.value = false; cursors.value = []; });
const { data, error, pending, refresh } = useResource(
  () => [props.name, props.tab, props.directory, props.offset, directGuide.value, cursors.value.at(-1)],
  async ([name, tab, path, offset, direct, before], signal) => {
    const root = volumeURL(name);
    const read = (suffix) => api.get(root + suffix, signal);
    const readJobs = (group) => {
      const params = new URLSearchParams({ volume: name });
      if (group) params.set("group", group);
      if (before) params.set("before", before);
      const url = "/api/jobs?" + params;
      if (group === "changes" || group === "backups") return api.getPage(url, signal);
      return api.get(url, signal);
    };
    if (["changes", "maintenance", "quotas"].includes(tab)) {
      const [jobs, content] = await Promise.all([
        readJobs(tab === "changes" ? "changes" : "latest"),
        tab === "maintenance"
          ? read("/connection")
          : tab === "quotas"
            ? read("/quotas")
            : null,
      ]);
      // Read the volume after the jobs so a completed change is reflected in its controls.
      let features = null,
        featureError = "";
      try {
        features = await read("/features");
      } catch (err) {
        featureError = err.message;
      }
      return { ...(Array.isArray(jobs) ? { rows: jobs } : jobs), features, featureError, content };
    }
    if (tab === "jobs" || tab === "backups") return readJobs(tab === "jobs" ? "" : tab);
    if (tab === "cli") {
      const [catalog, services, connection, volumes] = await Promise.all([
        api.get("/api/cli", signal),
        read("/services"),
        read("/connection"),
        api.get("/api/volumes", signal),
      ]);
      return { catalog, services, connection, volumes };
    }
    if (tab === "browse")
      return read("/browse?" + new URLSearchParams({ path, offset }));
    if (tab === "connection") {
      try {
        return await read(direct ? "/mount-guide?mode=direct" : "/mount-guide?mode=token");
      } catch (err) {
        if (signal.aborted) throw err;
        const connection = await read("/connection");
        return { GuideError: err.message, CanEdit: connection.canEdit };
      }
    }
    if (tab === "history") {
      const [history, performance] = await Promise.all([
        read("/history").then(
          points => ({ points }),
          error => ({ points: [], historyError: error.message }),
        ),
        read("/performance").catch((e) => ({ error: e.message })),
      ]);
      return { ...history, performance };
    }
    return read(
      {
        sessions: "/status",
        status: "/status",
      }[tab],
    );
  },
  (result) => props.tab === "history" ? 60_000 :
    (result?.rows ?? (Array.isArray(result) ? result : [])).some(
      (j) => j.State === "running",
    ),
  () => props.tab === "sessions",
);
defineExpose({ refresh });
function action(...args) {
  emit("action", ...args);
}
</script>
<template>
  <div id="view" :aria-busy="pending || undefined">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <Skeleton v-else-if="pending && !data" />
    <p v-if="data?.featureError" class="error" role="alert">
      {{ data.featureError }}
    </p>
    <template v-if="data">
      <StatusPanel v-if="tab === 'status'" :data="data" @action="action" />
      <SessionsPanel
        :key="name"
        @refresh="refresh"
        v-else-if="tab === 'sessions'"
        :data="data"
        :volume="name"
        @action="action"
      />
      <QuotaPanel
        v-else-if="tab === 'quotas'"
        :volume="name"
        @submitted="emit('submitted')"
        :data="data"
        @action="action"
      />
      <BrowsePanel
        v-else-if="tab === 'browse'"
        :data="data"
        :volume="name"
        :directory="directory"
        :offset="offset"
        @action="action"
        @refresh="refresh"
        @submitted="emit('submitted')"
        @directory="emit('directory', $event)"
        @paginate="emit('paginate', $event)"
      />
      <CLIPanel
        v-else-if="tab === 'cli'"
        :key="name"
        :data="data"
        :volume="name"
        @action="action"
        @navigate="emit('navigate', $event)"
      />
      <GuidePanel
        v-else-if="tab === 'connection'"
        :data="data"
        :direct="directGuide"
        :volume="name"
        @refresh="refresh"
        @toggle-mode="directGuide = !directGuide"
        @edit="emit('edit')"
      />
      <HistoryPanel v-else-if="tab === 'history'" :volume="name" :data="data" />
      <MaintenancePanel
        v-else-if="tab === 'maintenance'"
        :data="data"
        :volume="name"
        @action="action"
        @directory="emit('directory', $event)"
      />
      <JobPanel
        v-else
        :data="data.rows ?? data"
        :features="data.features"
        :page="cursors.length + 1"
        :next="data.next"
        @previous="cursors.pop()"
        @next="cursors.push(data.next)"
        :tab="tab"
        @action="action"
      />
    </template>
  </div>
</template>
