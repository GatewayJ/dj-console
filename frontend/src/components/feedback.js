import { shallowRef } from "vue";

export const notice = shallowRef(null);
export const activeUploads = shallowRef(0);
let timer;
export function notify(message, failed = false) {
  clearTimeout(timer);
  notice.value = { message, failed };
  timer = setTimeout(() => (notice.value = null), failed ? 5000 : 2600);
}

export async function copyText(text, success = "已复制到剪贴板") {
  try {
    await navigator.clipboard.writeText(text);
    notify(success);
    return true;
  } catch {
    notify("复制失败，请检查浏览器的剪贴板权限。", true);
    return false;
  }
}
