import assert from "node:assert/strict";
import { test } from "node:test";
import type { FunctionCoverage } from "../src/intervals.ts";
import { scriptText } from "../src/playwright.ts";

// Nothing listens there, so the fetch from the test process fails at once.
const url = "http://127.0.0.1:1/assets/lazy-L.js";
const text = "var lazy=function(){return 1};\n";
const ran: FunctionCoverage[] = [
  { ranges: [{ startOffset: 0, endOffset: text.length, count: 1 }] },
  { ranges: [{ startOffset: 9, endOffset: 29, count: 1 }] },
];

function answering(status: number, type: string, body: string) {
  return { evaluate: async () => ({ status, type, text: body }) } as never;
}

test("a script that came with its text keeps it, and nothing is fetched", async () => {
  const page = {
    evaluate: async () => {
      throw new Error("fetched");
    },
  } as never;
  assert.equal(await scriptText(page, url, text, ran), text);
});

test("a script that came without its text is fetched again from its URL", async () => {
  assert.equal(
    await scriptText(answering(200, "text/javascript", text), url, undefined, ran),
    text,
  );
  assert.equal(await scriptText(answering(200, "text/javascript", text), url, "", ran), text);
});

test("an answer that can't be the script that ran is no text", async () => {
  for (const page of [
    answering(200, "text/html", "<!doctype html><title>app</title>"),
    answering(404, "text/plain", ""),
    answering(200, "text/javascript", text.slice(0, 10)),
  ])
    assert.equal(await scriptText(page, url, undefined, ran), undefined);
});
