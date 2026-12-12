import { onMounted, onBeforeUnmount, ref, shallowRef, watch, toValue } from "vue";
import { api } from "../api.js";

// Keep the last good sample visible while refreshing. A hidden tab stops
// polling and fetches a fresh sample when it becomes visible again.
export function useMonitoring(query = "view=summary") {
  const data = shallowRef(null);
  const busy = ref(false), error = ref(""), paused = ref(false);
  let timer, request;
  function stop() {
    clearTimeout(timer);
    request?.abort();
    request = undefined;
    busy.value = false;
  }
  async function refresh() {
    stop();
    const controller = new AbortController();
    request = controller;
    busy.value = true;
    const params = toValue(query);
    try {
      const next = await api.get("/api/monitoring?" + params, controller.signal);
      if (controller.signal.aborted) return;
      data.value = next;
      error.value = "";
    } catch (e) {
      if (!controller.signal.aborted) error.value = e.message;
    } finally {
      if (request === controller) {
        busy.value = false;
        if (!paused.value && !document.hidden) timer = setTimeout(refresh, 10000);
      }
    }
  }
  function resume() {
    if (document.hidden || paused.value) stop();
    else refresh();
  }
  watch(paused, resume);
  if (typeof query === "function") watch(query, () => {
    data.value = null;
    error.value = "";
    refresh();
  });
  onMounted(() => {
    document.addEventListener("visibilitychange", resume);
    refresh();
  });
  onBeforeUnmount(() => {
    document.removeEventListener("visibilitychange", resume);
    stop();
  });
  return { data, busy, error, paused, refresh };
}
