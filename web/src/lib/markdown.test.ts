import assert from "node:assert/strict";
import { test } from "node:test";
import { isJumbo, parse } from "./markdown.ts";

const id = "0".repeat(26);

test("inline formatting nests", () => {
  assert.deepEqual(parse("a **b *c*** d"), ["a ", { t: "bold", c: ["b ", { t: "italic", c: ["c"] }] }, " d"]);
  assert.deepEqual(parse("||x|| ~~y~~"), [{ t: "spoiler", c: ["x"] }, " ", { t: "strike", c: ["y"] }]);
});

test("code is literal", () => {
  assert.deepEqual(parse("`**x**`"), [{ t: "code", text: "**x**" }]);
  assert.deepEqual(parse("hi\n```js\nlet a = '**';\n```\nbye"), ["hi", { t: "pre", lang: "js", text: "let a = '**';" }, "bye"]);
});

test("snake_case and escapes are left alone", () => {
  assert.deepEqual(parse("some_file_name"), ["some_file_name"]);
  assert.deepEqual(parse("\\*x\\*"), ["*x*"]);
});

test("links only allow http and drop trailing punctuation", () => {
  assert.deepEqual(parse("see https://a.b/c."), ["see ", { t: "link", url: "https://a.b/c", c: ["https://a.b/c"] }, "."]);
  assert.deepEqual(parse("[x](javascript:alert(1))"), ["[x](javascript:alert(1))"]);
});

test("mentions and custom emoji", () => {
  assert.deepEqual(parse(`<@${id}> <:wow:${id}> @here`), [
    { t: "user", id }, " ", { t: "emoji", name: "wow", id }, " ", { t: "everyone", text: "@here" },
  ]);
});

test("blocks", () => {
  assert.deepEqual(parse("# Hi\n> q\n> r\n- a\n- b\n1. c"), [
    { t: "heading", level: 1, c: ["Hi"] },
    { t: "quote", c: ["q\nr"] },
    { t: "list", ordered: false, items: [["a"], ["b"]] },
    { t: "list", ordered: true, items: [["c"]] },
  ]);
});

test("jumbo emoji", () => {
  assert.ok(isJumbo(parse("👍🏽 👨‍👩‍👧")));
  assert.ok(isJumbo(parse(`<:wow:${id}>`)));
  assert.ok(!isJumbo(parse("ok 👍")));
  assert.ok(!isJumbo(parse("123")));
});

test("long hostile input finishes quickly", () => {
  for (const s of ["*", "_", "`", "``a", "||", "[", "**a", "* a", "<@", "~~", "https://", "```", "- "]) {
    const start = Date.now();
    parse(s.repeat(4000 / s.length));
    assert.ok(Date.now() - start < 300, `${s} took ${Date.now() - start} ms`);
  }
});
