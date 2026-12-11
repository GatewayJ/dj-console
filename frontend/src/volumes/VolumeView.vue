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
const jobs = ["jobs", "backups"];
const directGuide = ref(false);
watch(() => [props.name, props.tab], () => { directGuide.value = false; });
const { data, error, pending, refresh } = useResource(
  () => [props.name, props.tab, props.directory, props.offset, directGuide.value],
  async ([name, tab, path, offset, direct], signal) => {
    const root = volumeURL(name);
    const read = (suffix) => api.get(root + suffix, signal);
    const readJobs = (group) =>
      api.get(
        "/api/jobs?" +
          new URLSearchParams(
            group ? { volume: name, group } : { volume: name },
          ),
        signal,
      );
    if (["changes", "maintenance", "quotas"].includes(tab)) {
      const [rows, content] = await Promise.all([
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
      return { rows, features, featureError, content };
    }
    if (jobs.includes(tab)) return readJobs(tab === "jobs" ? "" : tab);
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
    if (tab === "connection") return read(direct ? "/mount-guide?mode=direct" : "/mount-guide?mode=token");
    if (tab === "history") {
      const [points, performance] = await Promise.all([
        read("/history"),
        read("/performance").catch((e) => ({ error: e.message })),
      ]);
      return { points, performance };
    }
    return read(
      {
        sessions: "/status",
        status: "/status",
      }[tab],
    );
  },
  (result) =>
    (result?.rows ?? (Array.isArray(result) ? result : [])).some(
      (j) => j.State === "running",
    ),
);
function action(...args) {
  emit("action", ...args);
}
</script>
<template>
  <div id="view" :aria-busy="pending || undefined">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <Skeleton v-else-if="pending" />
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
        :tab="tab"
        @action="action"
      />
    </template>
  </div>
</template>
