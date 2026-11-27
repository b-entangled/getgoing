// Behaviour tests for assets/search.js. Run by TestSearchBehaviour, or
// directly: node tools/buildsite/search_test.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";

const source = readFileSync(new URL("./assets/search.js", import.meta.url), "utf8");
const module_ = { exports: {} };
new Function("module", "require", source)(module_, createRequire(import.meta.url));
const S = module_.exports;

const entry = (id, docId, docTitle, heading, text, extra = {}) =>
  ({ id, docId, docTitle, heading, text, code: "", level: 2, category: "c", ...extra });

const index = S.buildIndex([
  entry("a", "d1", "Database internals", "Write-ahead logging", "The log is flushed before the page."),
  entry("b", "d1", "Database internals", "Indexes", "A B-tree index speeds reads; logging is unrelated."),
  entry("c", "d2", "Go basics", "Goroutines", "A goroutine is scheduled by the runtime.", { code: "ch := make(chan int)" }),
  entry("d", "d3", "Algorithms", "Graphs", "Breadth-first search explores an algorithm frontier."),
  entry("e", "d4", "Containers", "Kubernetes scheduling", "Pods are placed on nodes."),
]);
const ids = (q, o) => S.search(index, q, o).results.map((r) => r.id);

assert.deepEqual(ids(""), [], "empty query");
assert.deepEqual(ids("flushed page"), ["a"], "body text is searched");
assert.equal(ids("logging")[0], "a", "heading match outranks body match");
assert.deepEqual(ids("database flushed"), ["a"], "terms may span title and body");
assert.deepEqual(ids("flushed goroutine"), [], "every term is required");
assert.deepEqual(ids("chan int"), ["c"], "code is searched");
assert.deepEqual(ids("go"), ["c"], "short terms only match at a word start");
assert.deepEqual(ids("k8s"), ["e"], "aliases expand");
assert.deepEqual(ids('"before the page"'), ["a"], "quoted phrase");
assert.deepEqual(ids('"page before the"'), [], "phrase order matters");
assert.deepEqual(ids("logging", { docId: "d2" }), [], "scope limits results");
assert.match(S.search(index, "flushed").results[0].snippet, /flushed/);
assert.match(S.search(index, "chan").results[0].snippet, /make\(chan int\)/, "code-only hits show code");

assert.equal(S.suggest(index, "gorutine"), "goroutine", "typo is corrected");
assert.equal(S.suggest(index, "indxes"), "indexes");
assert.equal(S.suggest(index, "logging"), "", "no suggestion for a word that matches");
assert.equal(S.suggest(index, "zzzzzzzz"), "", "no suggestion without a near word");

assert.equal(S.fold("Café ÉTÉ"), "cafe ete");
assert.equal(S.fold("naïve — x").length, "naïve — x".length, "folding preserves offsets");
assert.deepEqual(S.matchRanges("a <b> & logs log", S.parseQuery("log logs")), [[8, 12], [13, 16]]);

const many = S.buildIndex(Array.from({ length: 9 }, (_, i) => entry("m" + i, "one", "T", "cache " + i, "cache")));
assert.equal(S.search(many, "cache").results.length, 4, "one guide cannot flood the results");
assert.equal(S.search(many, "cache").total, 9);
assert.equal(S.search(many, "cache", { docId: "one" }).results.length, 9);

console.log("search: ok");
