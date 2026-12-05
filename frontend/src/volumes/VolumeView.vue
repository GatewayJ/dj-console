<script setup>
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
const jobs = ["jobs", "changes", "backups"];
const { data, error, pending, refresh } = useResource(
  () => [props.name, props.tab, props.directory, props.offset],
  async ([name, tab, path, offset], signal) => {
    const root = volumeURL(name);
    const read = (suffix) => api(root + suffix, undefined, signal);
    if (jobs.includes(tab))
      return api(
        "/api/jobs?" +
          new URLSearchParams(
            tab === "jobs" ? { volume: name } : { volume: name, group: tab },
          ),
        undefined,
        signal,
      );
    if (tab === "cli") {
      const [catalog, services, connection, volumes] = await Promise.all([
        api("/api/cli", undefined, signal),
        read("/services"),
        read("/connection"),
        api("/api/volumes", undefined, signal),
      ]);
      return { catalog, services, connection, volumes };
    }
    if (tab === "browse")
      return read("/browse?" + new URLSearchParams({ path, offset }));
    if (tab === "connection") return api(root + "/mount-guide", {}, signal);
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
        maintenance: "/connection",
        quotas: "/quotas",
      }[tab],
    );
  },
  (result) =>
    Array.isArray(result) &&
    jobs.includes(props.tab) &&
    result.some((j) => j.State === "running"),
);
function action(...args) {
  emit("action", ...args);
}
</script>
<template>
  <div id="view" :aria-busy="pending || undefined">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-else-if="pending">正在读取…</p>
    <StatusPanel v-else-if="tab === 'status'" :data="data" @action="action" />
    <SessionsPanel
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
      @edit="emit('edit')"
    />
    <HistoryPanel v-else-if="tab === 'history'" :data="data" />
    <MaintenancePanel
      v-else-if="tab === 'maintenance'"
      :data="data"
      :volume="name"
      @action="action"
      @directory="emit('directory', $event)"
    />
    <JobPanel v-else :data="data" :tab="tab" @action="action" />
  </div>
</template>
