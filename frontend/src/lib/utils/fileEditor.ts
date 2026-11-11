export type Language = "nginx" | "json" | "shell" | "text";
export type Encoding = "UTF-8" | "UTF-8 BOM";
export type Ending = "LF" | "CRLF" | "CR";

export function decodeText(raw: string) {
  const encoding: Encoding = raw.startsWith("\uFEFF") ? "UTF-8 BOM" : "UTF-8";
  const ending: Ending = raw.includes("\r\n")
    ? "CRLF"
    : raw.includes("\r")
      ? "CR"
      : "LF";
  return {
    content: raw.replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n"),
    encoding,
    ending,
  };
}

export function encodeText(
  content: string,
  encoding: Encoding,
  ending: Ending,
) {
  return (
    (encoding === "UTF-8 BOM" ? "\uFEFF" : "") +
    content
      .replace(/\r\n?/g, "\n")
      .replace(
        /\n/g,
        ending === "CRLF" ? "\r\n" : ending === "CR" ? "\r" : "\n",
      )
  );
}

export function detectLanguage(path: string): Language {
  if (/\.conf$/i.test(path)) return "nginx";
  if (/\.json$/i.test(path)) return "json";
  if (/\.(sh|bash)$/i.test(path)) return "shell";
  return "text";
}

export function findMatches(
  content: string,
  needle: string,
  matchCase: boolean,
) {
  if (!needle) return [];
  const escaped = needle.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return Array.from(
    content.matchAll(new RegExp(escaped, matchCase ? "gu" : "giu")),
    (match) => match.index!,
  );
}

export function replaceMatches(
  content: string,
  needle: string,
  replacement: string,
  matchCase: boolean,
) {
  if (!needle) return content;
  const escaped = needle.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return content.replace(
    new RegExp(escaped, matchCase ? "gu" : "giu"),
    () => replacement,
  );
}

export function nextMatch(
  matches: number[],
  cursor: number,
  direction = 1,
  includeCurrent = false,
) {
  return direction > 0
    ? (matches.find((index) =>
        includeCurrent ? index >= cursor : index > cursor,
      ) ?? matches[0])
    : ([...matches].reverse().find((index) => index < cursor) ??
        matches.at(-1));
}

// Count braces outside comments and strings; a leading closing brace only
// changes this line's indentation, never the following depth twice.
export function formatNginx(content: string) {
  let depth = 0;
  let quote = "";
  return content
    .split("\n")
    .map((raw) => {
      const continuedString = Boolean(quote);
      const text = raw.trimStart();
      if (!text.trim()) return continuedString ? raw : "";
      const leadingClose = !quote && text.startsWith("}") ? 1 : 0;
      const result = continuedString
        ? raw
        : "    ".repeat(Math.max(0, depth - leadingClose)) + text;
      let escaped = false;
      for (const char of text) {
        if (escaped) {
          escaped = false;
          continue;
        }
        if (char === "\\") {
          escaped = true;
          continue;
        }
        if (quote) {
          if (char === quote) quote = "";
          continue;
        }
        if (char === "'" || char === '"') {
          quote = char;
          continue;
        }
        if (char === "#") break;
        if (char === "{") depth++;
        if (char === "}") depth = Math.max(0, depth - 1);
      }
      return result;
    })
    .join("\n");
}

export function escapeHtml(text: string) {
  return text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function highlightLine(text: string, language: Language) {
  if (language === "text") return escapeHtml(text);
  const tokens =
    /(#.*$|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\$[\w{}]+|\b\d+(?:\.\d+)?\b|\b(?:true|false|null|on|off|if|then|else|fi|for|do|done)\b|^[ \t]*[\w_]+(?=\s|$))/gm;
  let result = "";
  let from = 0;
  for (const match of text.matchAll(tokens)) {
    result += escapeHtml(text.slice(from, match.index));
    const value = match[0];
    const kind =
      value.startsWith("#") && language !== "json"
        ? "comment"
        : /^['"]/.test(value)
          ? "string"
          : /^\d/.test(value)
            ? "number"
            : "keyword";
    result += `<span class="tok-${kind}">${escapeHtml(value)}</span>`;
    from = match.index! + value.length;
  }
  return result + escapeHtml(text.slice(from));
}
