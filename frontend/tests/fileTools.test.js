import test from "node:test";
import assert from "node:assert/strict";
import { optionsFor } from "../src/volumes/fileTools.js";
import { shellCommand } from "../src/volumes/cliTools.js";

test("file tools preserve byte positions, Unicode text, binary and empty attribute values", () => {
  assert.deepEqual(
    optionsFor("range-write", { Offset: "0", Data: "工作", Encoding: "text" }),
    { Offset: 0, Data: Buffer.from("工作").toString("base64") },
  );
  assert.deepEqual(
    optionsFor("xattr-set", {
      Attribute: "user.bin",
      XattrFlag: "2",
      Data: "AP8=",
      Encoding: "base64",
    }),
    { Attribute: "user.bin", XattrFlag: 2, Data: "AP8=" },
  );
  assert.equal(optionsFor("append", { Data: "", Encoding: "text" }).Data, "");
  assert.throws(() => optionsFor("range-write", { Offset: "-1", Data: "X" }));
  assert.throws(() =>
    optionsFor("append", { Data: "invalid!", Encoding: "base64" }),
  );
});
test("terminal commands retain each argument as one word", () => {
  assert.equal(
    shellCommand("info", ["/my path/a'b"], false),
    `djfs info '/my path/a'"'"'b'`,
  );
  assert.equal(
    shellCommand("info", ["C:\\my path\\a'b"], true),
    `djfs.exe info 'C:\\my path\\a''b'`,
  );
});

test("file operations enforce the SDK limits for each numeric field and data encoding", () => {
  assert.throws(() => optionsFor("tree-summary",{Depth:256, Entries:20}));
  assert.deepEqual(optionsFor("tree-summary",{Depth:255, Entries:0}),{Depth:255, Entries:0});
  assert.throws(() => optionsFor("sdk-cache-check",{Threads:256}));
  assert.throws(() => optionsFor("lchown",{UID:4294967295, GID:0}));
  for (const Length of [0,8193]) assert.throws(() => optionsFor("range-read",{Offset:0, Length}));
  assert.deepEqual(optionsFor("range-read",{Offset:0, Length:8192}),{Offset:0, Length:8192});
  assert.deepEqual(optionsFor("truncate",{Length:0}),{Length:0});
  assert.throws(() => optionsFor("append",{Encoding:"base64", Data:Buffer.alloc(8193).toString("base64")}));
  assert.deepEqual(optionsFor("append",{Encoding:"base64", Data:"YQ"}),{Data:"YQ=="});
});
