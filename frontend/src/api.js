export async function api(path, data, signal) {
  const response = await fetch(
    path,
    data === undefined
      ? { signal }
      : {
          signal,
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(data),
        },
  );
  return readResponse(response, path);
}

async function readResponse(response, path) {
  if (response.status === 401 && path !== "/api/login") {
    window.dispatchEvent(new Event("session-expired"));
  }
  const result = await response.json();
  if (!response.ok) throw new Error(result.error || "请求失败");
  return result;
}

export const volumeURL = (name) => "/api/volumes/" + encodeURIComponent(name);
export const filesURL = (name, path) =>
  volumeURL(name) + "/files?path=" + encodeURIComponent(path);
export async function upload(name, directory, file, overwrite) {
  const path = (directory === "/" ? "" : directory) + "/" + file.name;
  const address = filesURL(name, path) + "&overwrite=" + overwrite;
  const response = await fetch(address, {
    method: "POST",
    headers: {
      "Content-Type": "application/octet-stream",
      "X-JuiceFS-Upload": "1",
    },
    body: file,
  });
  return readResponse(response, address);
}
