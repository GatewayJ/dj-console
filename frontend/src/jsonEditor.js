// Preserve the original number, string and key tokens, including duplicate keys.
export function formatJSON(text) {
  JSON.parse(text);
  const parts = text.match(/"(?:\\.|[^"\\])*"|[{}[\],:]|[^\s{}[\],:"]+/g);
  const result = [];
  let depth = 0;
  const newline = () => result.push("\n", "  ".repeat(depth));
  for (const [i, token] of parts.entries()) {
    if (token === "{" || token === "[") {
      result.push(token);
      depth++;
      if (parts[i + 1] !== "}" && parts[i + 1] !== "]") newline();
    } else if (token === "}" || token === "]") {
      depth--;
      if (parts[i - 1] !== "{" && parts[i - 1] !== "[") newline();
      result.push(token);
    } else if (token === ",") {
      result.push(token);
      newline();
    } else result.push(token === ":" ? ": " : token);
  }
  return result.join("") + "\n";
}

export function jsonProblem(text) {
  try {
    JSON.parse(text);
    return "";
  } catch (error) {
    // Browser parser messages may contain parts of secret values.
    const match = error.message.match(/at position (\d+)(?: \(line \d+ column \d+\))?$/);
    if (!match && !/end of JSON input/i.test(error.message)) return "JSON 格式有误";
    const prefix = text.slice(0, match ? Number(match[1]) : text.length);
    return "JSON 格式有误 · 第 " + prefix.split("\n").length + " 行，第 " +
      (prefix.length - prefix.lastIndexOf("\n")) + " 列";
  }
}
