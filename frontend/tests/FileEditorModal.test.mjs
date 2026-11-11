import assert from "node:assert/strict";
import test from "node:test";

test("replace-all escapes every regular-expression metacharacter", () => {
  const escape = (value) => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

  for (const needle of [".", "[", "]", "\\", "$", "a+b", "(?i)"]) {
    assert.doesNotThrow(() => new RegExp(escape(needle), "gi"), needle);
    assert.equal(
      `before ${needle} after`.replace(new RegExp(escape(needle), "gi"), "X"),
      "before X after",
      needle,
    );
  }
});

test("replacement text is literal, including dollar substitutions", () => {
  const needle = "foo";
  const replacement = "$&-$`-$'-$1";
  const result = "foo".replace(new RegExp(needle, "gi"), () => replacement);
  assert.equal(result, replacement);
});

test("replace-all escapes square brackets and backslashes", () => {
  const escape = (value) => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  assert.equal(
    "a[b] a[b]".replace(new RegExp(escape("a[b]"), "g"), () => "$&"),
    "$& $&",
  );
  assert.equal(
    "a\\b".replace(new RegExp(escape("a\\b"), "g"), () => "x"),
    "x",
  );
});
