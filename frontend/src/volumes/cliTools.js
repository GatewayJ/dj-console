// Console page providing each command.
export const cliTools = {
  format: "maintenance",
  config: "status",
  quota: "quotas",
  destroy: "maintenance",
  gc: "maintenance",
  fsck: "maintenance",
  restore: "maintenance",
  dump: "backups",
  load: "backups",
  version: "cli",
  tier: "maintenance",
  changelog: "changes",
  status: "status",
  stats: "sessions",
  profile: "sessions",
  info: "sessions",
  debug: "sessions",
  summary: "browse",
  mount: "connection",
  umount: "sessions",
  gateway: "cli",
  webdav: "cli",
  bench: "sessions",
  objbench: "cli",
  warmup: "sessions",
  rmr: "browse",
  sync: "cli",
  clone: "browse",
  compact: "sessions",
};
export function shellCommand(command, words, windows) {
  const quote = (word) => {
    if (!windows) return "'" + word.replaceAll("'", "'\"'\"'") + "'";
    if (/[‘’‚‛]/u.test(word)) {
      const encoded = btoa(
        Array.from(new TextEncoder().encode(word), (b) =>
          String.fromCharCode(b),
        ).join(""),
      );
      return (
        "([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" +
        encoded +
        "')))"
      );
    }
    return "'" + word.replaceAll("'", "''") + "'";
  };
  return [
    windows ? "juicefs.exe" : "juicefs",
    command,
    ...words.map(quote),
  ].join(" ");
}
