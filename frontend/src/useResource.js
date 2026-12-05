import { ref, shallowRef, watch } from "vue";

// Cancel a previous read when its volume, route or page changes.
export function useResource(source, load, poll = () => false) {
  const data = shallowRef(null),
    error = ref(""),
    pending = ref(true),
    version = ref(0);
  const refresh = () => {
    version.value++;
  };
  watch(
    [source, version],
    async ([key], _, cleanup) => {
      const controller = new AbortController();
      let timer;
      cleanup(() => {
        controller.abort();
        clearTimeout(timer);
      });
      data.value = null;
      error.value = "";
      pending.value = true;
      async function read() {
        try {
          const result = await load(key, controller.signal);
          if (controller.signal.aborted) return;
          data.value = result;
          if (poll(result)) timer = setTimeout(read, 1500);
        } catch (err) {
          if (!controller.signal.aborted) error.value = err.message;
        } finally {
          if (!controller.signal.aborted) pending.value = false;
        }
      }
      await read();
    },
    { immediate: true },
  );
  return { data, error, pending, refresh };
}
