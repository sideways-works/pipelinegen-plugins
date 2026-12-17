// check-map.mjs <dist>: the build names src/main.js as a module that ran,
// and its source map still takes the lookup back to its line in main.js.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { SourceMapConsumer } from "source-map-js";

const dir = join(process.argv[2], "assets");
const js = readdirSync(dir).find((f) => f.endsWith(".js"));
const code = readFileSync(join(dir, js), "utf8");
// the minifier picks the quotes
if (!/__pipelinegenLocalesModule\?\.\((["'`])src\/main\.js\1\)/.test(code)) throw new Error("the build names no module");
const map = new SourceMapConsumer(JSON.parse(readFileSync(join(dir, `${js}.map`), "utf8")));
const at = code.search(/\.t\((["'`])title\1\)/) + 1;
if (at === 0) throw new Error("the build holds no lookup of title");
const before = code.slice(0, at);
const line = before.split("\n").length;
const column = at - before.lastIndexOf("\n") - 1;
const pos = map.originalPositionFor({ line, column });
if (!pos.source?.endsWith("src/main.js") || pos.line !== 8) throw new Error(`the lookup maps to ${pos.source}:${pos.line}`);
