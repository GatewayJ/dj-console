import test from "node:test";
import assert from "node:assert/strict";
import {
  volumeSettingsValues,
  actionSpec,
  actionPayload,
  resultTab,
} from "../src/volumes/actions.js";
import { layout } from "../src/schema/layout.js";
import { readFileSync } from "node:fs";

test("action forms preserve numeric zero, optional limits, and confirmation fields", () => {
  assert.deepEqual(
    actionPayload(
      "settings",
      {},
      { Capacity: "", Inodes: "0", TrashDays: "0" },
    ),
    { Op: "settings", Inodes: 0, TrashDays: 0 },
  );
  assert.deepEqual(
    actionPayload("chown", { Path: "/a" }, { UID: "0", GID: "7" }),
    { Op: "chown", Path: "/a", UID: 0, GID: 7 },
  );
  assert.deepEqual(
    actionPayload("backup", {}, { SkipTrash: "no", BackupFormat: "binary" }),
    { Op: "backup", SkipTrash: false, BackupFormat: "binary" },
  );
  assert.deepEqual(
    actionSpec("remove", { Path: "/a" }, "demo", "/").fields.map((f) => f.name),
    ["Confirm"],
  );
  assert.deepEqual(["backup", "recover", "changelog", "mkdir"].map(resultTab), [
    "backups",
    "backups",
    "changes",
    "jobs",
  ]);
});
test("volume settings display all current limits and submit only changed fields", () => {
  const current = volumeSettingsValues({
    Capacity: 11 * 2 ** 30, Inodes: 0, TrashDays: 3,
    UploadLimit: 0, DownloadLimit: 24,
    MinClientVersion: "1.3.0", MaxClientVersion: "",
  });
  const fields = actionSpec("settings", current, "demo", "/").fields;
  const values = Object.fromEntries(fields.map(({ name, value }) => [name, value]));
  assert.deepEqual(values, {
    Capacity: 11, Inodes: 0, TrashDays: 3, UploadLimit: 0, DownloadLimit: 24,
    MinVersion: "1.3.0", MaxVersion: "",
  });
  assert.throws(() => actionPayload("settings", current, { ...values, Capacity: "11" }));
  assert.deepEqual(actionPayload("settings", current, {
    ...values, TrashDays: "0", MaxVersion: "1.5.0",
  }), { Op: "settings", TrashDays: 0, MaxVersion: "1.5.0" });
});

test("both diagram layouts include the catalog and anchor every metadata relationship", () => {
  const model = JSON.parse(
    readFileSync(
      new URL("../../internal/console/schema-model.json", import.meta.url),
    ),
  );
  for (const expanded of [false, true]) {
    const graph = layout(model, expanded);
    assert.equal(graph.nodes.length, model.tables.length + 1);
    assert.equal(graph.nodes[0].table.id, model.console.id);
    assert.equal(graph.paths.length, model.links.length);
    assert.ok(graph.paths.every((p) => !p.d.includes("NaN")));
    assert.ok(graph.nodes.every((n) => n.y + n.height <= graph.height));
  }
});
