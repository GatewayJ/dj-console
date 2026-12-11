import { test } from "node:test";
import assert from "node:assert/strict";
import { formatJSON, jsonProblem } from "../src/jsonEditor.js";

test("formatting preserves exact numeric literals, duplicate keys and escaped strings", () => {
  const input = String.raw`{"a":9007199254740993, "a":-2.30e+56,"b":["\\\" :, \t }","测试",true,false,null,{},[]]}`;
  const result = formatJSON(input);
  assert.deepEqual(JSON.parse(result), JSON.parse(input));
  assert.ok(result.includes('"a": 9007199254740993,'));
  assert.ok(result.includes('"a": -2.30e+56,'));
  assert.equal(formatJSON(result), result);
  assert.equal(jsonProblem(result), "");
  assert.equal(formatJSON(' { } '), "{}\n");
});

test("invalid content is rejected without echoing credentials", () => {
  for (const text of ['{"password":secret}', '{"password":"secret",\n}', "secret", ""]) {
    assert.match(jsonProblem(text), /^JSON 格式有误/);
    assert.doesNotMatch(jsonProblem(text), /secret/);
    assert.throws(() => formatJSON(text));
  }
});
