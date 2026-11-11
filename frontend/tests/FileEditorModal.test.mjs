import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";
import ts from "typescript";

// Execute the production module; never duplicate the implementation in tests.
const source = await readFile(
  new URL("../src/lib/utils/fileEditor.ts", import.meta.url),
  "utf8",
);
const { outputText } = ts.transpileModule(source, {
  compilerOptions: {
    module: ts.ModuleKind.ESNext,
    target: ts.ScriptTarget.ES2022,
  },
});
const {
  findMatches,
  replaceMatches,
  nextMatch,
  decodeText,
  encodeText,
  detectLanguage,
  formatNginx,
  highlightLine,
} = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString("base64")}`
);

test("literal search and replacement handle regex syntax and dollar substitutions", () => {
  const replacement = "$&-$`-$'-$1";
  for (const needle of [".", "[", "]", "\\", "$", "a+b", "(?i)"]) {
    const content = `before ${needle} after ${needle}`;
    assert.deepEqual(findMatches(content, needle, true), [
      7,
      14 + needle.length,
    ]);
    assert.equal(
      replaceMatches(content, needle, replacement, true),
      `before ${replacement} after ${replacement}`,
    );
  }
  assert.deepEqual(findMatches("Foo foo FOO", "foo", false), [0, 4, 8]);
  assert.deepEqual(findMatches("Foo foo FOO", "foo", true), [4]);
  assert.deepEqual(findMatches("anything", "", false), []);
  assert.deepEqual(findMatches("İ foo", "foo", false), [2]);
});

test("next and previous match advance, wrap and optionally include the cursor", () => {
  const matches = [0, 4, 8];
  assert.equal(nextMatch(matches, 0), 4);
  assert.equal(nextMatch(matches, 8), 0);
  assert.equal(nextMatch(matches, 0, -1), 8);
  assert.equal(nextMatch(matches, 4, 1, true), 4);
  assert.equal(nextMatch([], 0), undefined);
});

test("encoding and newline selections round trip BOM, Unicode and all line endings", () => {
  for (const encoding of ["UTF-8", "UTF-8 BOM"]) {
    for (const ending of ["LF", "CRLF", "CR"]) {
      const content = "中文 😀\nsecond\n";
      const raw = encodeText(content, encoding, ending);
      assert.deepEqual(decodeText(raw), { content, encoding, ending });
      assert.equal(encodeText(decodeText(raw).content, encoding, ending), raw);
    }
  }
  assert.deepEqual(decodeText(""), {
    content: "",
    encoding: "UTF-8",
    ending: "LF",
  });
});

test("nginx indentation preserves nested siblings, comments and quoted braces", () => {
  const input =
    'http {\nserver {\nlocation / {\nset $x "}"; # {\n}\nlisten 80;\n}\ninclude mime.types;\n}\n';
  const expected =
    'http {\n    server {\n        location / {\n            set $x "}"; # {\n        }\n        listen 80;\n    }\n    include mime.types;\n}\n';
  assert.equal(formatNginx(input), expected);
  assert.equal(formatNginx(expected), expected);
  assert.equal(
    formatNginx('http {\nset $x "a\n    b  \nc";\n}'),
    'http {\n    set $x "a\n    b  \nc";\n}',
  );
  assert.equal(formatNginx('set $x "a  \nb";'), 'set $x "a  \nb";');
});

test("syntax highlight escapes HTML and detects supported file modes", () => {
  for (const [path, language] of [
    ["a.CONF", "nginx"],
    ["a.json", "json"],
    ["a.sh", "shell"],
    ["a.txt", "text"],
  ]) {
    assert.equal(detectLanguage(path), language);
  }
  assert.match(highlightLine("listen 80;", "nginx"), /tok-keyword/);
  assert.match(highlightLine("listen 80;", "nginx"), /tok-number/);
  for (const language of ["nginx", "json", "shell", "text"]) {
    const result = highlightLine('<img src=x onerror="alert(1)"> &', language);
    assert.doesNotMatch(result, /<img/);
    assert.match(result, /&lt;/);
    assert.match(result, /&amp;/);
  }
});
