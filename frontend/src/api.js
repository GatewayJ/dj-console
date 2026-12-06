async function request(method, path, data, signal) {
  const options = { method, signal };
  if (data !== undefined) {
    options.headers = { "Content-Type": "application/json" };
    options.body = JSON.stringify(data);
  }
  const response = await fetch(path, options);
  return readResponse(response, path, method);
}

export const api = {
  get: (path, signal) => request("GET", path, undefined, signal),
  post: (path, data, signal) => request("POST", path, data, signal),
  put: (path, data, signal) => request("PUT", path, data, signal),
  delete: (path) => request("DELETE", path),
};

async function readResponse(response, path, method) {
  if (response.status === 401 && !(method === "POST" && path === "/api/session")) {
    window.dispatchEvent(new Event("session-expired"));
  }
  if (response.status === 204) return;
  if (!response.headers.get("Content-Type")?.includes("application/json"))
    throw new Error(`请求失败（HTTP ${response.status}）`);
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
