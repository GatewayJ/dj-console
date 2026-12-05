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
    `juicefs info '/my path/a'"'"'b'`,
  );
  assert.equal(
    shellCommand("info", ["C:\\my path\\a'b"], true),
    `juicefs.exe info 'C:\\my path\\a''b'`,
  );
});
