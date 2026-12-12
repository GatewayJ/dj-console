import { computed, ref, shallowRef, watch } from "vue";

// Cancel a previous read when its volume, route or page changes.
export function useResource(source, load, poll = () => false, keepOnRefresh = () => false) {
  const data = shallowRef(null),
    error = ref(""),
    errorStatus = ref(0),
    pending = ref(true),
    version = ref(0);
  const refresh = () => {
    version.value++;
  };
  watch(
    [computed(source), version],
    async ([key], previous, cleanup) => {
      const controller = new AbortController();
      let timer;
      cleanup(() => {
        controller.abort();
        clearTimeout(timer);
      });
      if (key !== previous[0] || !keepOnRefresh()) data.value = null;
      errorStatus.value = 0;
      error.value = "";
      pending.value = true;
      async function read() {
        try {
          const result = await load(key, controller.signal);
          if (controller.signal.aborted) return;
          data.value = result;
          const delay = poll(result);
          if (delay) timer = setTimeout(read, delay === true ? 1500 : delay);
        } catch (err) {
          if (!controller.signal.aborted) {
            error.value = err.message;
            errorStatus.value = err.status || 0;
          }
        } finally {
          if (!controller.signal.aborted) pending.value = false;
        }
      }
      await read();
    },
    { immediate: true },
  );
  return { data, error, errorStatus, pending, refresh };
}
