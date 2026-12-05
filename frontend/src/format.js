export const bytes = (n) => {
  let v = Number(n) || 0;
  const u = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let i = 0;
  while (v >= 1024 && i < u.length - 1) {
    i++;
    v /= 1024;
  }
  return (v < 10 && i ? v.toFixed(1) : Math.round(v)) + " " + u[i];
};
export const stamp = (t) =>
  t
    ? new Date(typeof t === "number" ? t * 1000 : t).toLocaleString("zh-CN", {
        hour12: false,
      })
    : "—";
