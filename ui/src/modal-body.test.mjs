import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import { pathToFileURL } from "node:url";

// Modal (modal.jsx) gives its content no padding of its own: a text put
// straight into it touches the dialog's border. Each use wraps its content in
// one element whose class has the padding.
const PADDED = ["modal-body", "ferry-confirm", "ferry-help-text", "ferry-devices", "ferry-telemetry", "account-password-dialog",
  "ssh-dialog-body", "remote-host-form", "favorite-form", "cookie-form", "theme-editor-body", "claude-login-terminal"];
// Components that render such an element themselves.
const WRAPPED = ["InitializationDetails"];

// The parser Vite builds the pages with.
const require = createRequire(import.meta.url);
const { parseAst } = await import(pathToFileURL(createRequire(require.resolve("vite")).resolve("rolldown/parseAst")));

const strings = (node) => {
  if (!node || typeof node !== "object") return "";
  if (typeof node.value === "string") return node.value;
  if (node.type === "TemplateElement") return node.value.cooked;
  return Object.values(node).map((value) => (Array.isArray(value) ? value.map(strings).join(" ") : strings(value))).join(" ");
};
function* elements(node) {
  if (!node || typeof node !== "object") return;
  if (node.type === "JSXElement") yield node;
  for (const value of Object.values(node)) {
    if (Array.isArray(value)) for (const item of value) yield* elements(item);
    else if (value && typeof value === "object") yield* elements(value);
  }
}
const blank = (child) => (child.type === "JSXText" && !child.value.trim()) || (child.type === "JSXExpressionContainer" && child.expression.type === "JSXEmptyExpression");

export function bareModals(source, file) {
  let found = 0;
  const bare = [];
  for (const element of elements(parseAst(source, { lang: "jsx" }))) {
    if (element.openingElement.name.name !== "Modal") continue;
    found++;
    const children = element.children.filter((child) => !blank(child));
    const [child] = children;
    const name = child?.type === "JSXElement" ? child.openingElement.name.name : "";
    const classes = name && strings(child.openingElement.attributes.find((attribute) => attribute.name?.name === "className")?.value).split(/\s+/);
    if (children.length !== 1 || !name || !(WRAPPED.includes(name) || classes.some((item) => PADDED.includes(item))))
      bare.push(`${file}:${source.slice(0, element.start).split("\n").length}`);
  }
  return { found, bare };
}

test("no dialog's text touches its border", () => {
  let found = 0;
  const bare = [];
  for (const file of readdirSync(new URL(".", import.meta.url), { recursive: true }).filter((name) => name.endsWith(".jsx"))) {
    const result = bareModals(readFileSync(new URL(file.replaceAll("\\", "/"), import.meta.url), "utf8"), file);
    found += result.found;
    bare.push(...result.bare);
  }
  assert.ok(found >= 40, `found only ${found} dialogs`);
  assert.deepEqual(bare, []);
});

test("a bare text, a fragment or a second child counts as touching", () => {
  const bare = (content) => bareModals(`const a = <Modal title="x">${content}</Modal>;`, "a").bare.length;
  assert.equal(bare("<p>text</p>"), 1);
  assert.equal(bare("{text}"), 1);
  assert.equal(bare('<><p>text</p></>'), 1);
  assert.equal(bare('<div className="modal-body"><p>text</p></div><p>note</p>'), 1);
  assert.equal(bare('\n  <div className="wide modal-body"><p>text</p></div>\n'), 0);
});
