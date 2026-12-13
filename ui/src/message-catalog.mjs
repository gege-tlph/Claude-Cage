let messages = {};

export function setMessages(catalog) {
  messages = catalog;
}

// The current catalog object; it changes identity whenever the language does.
export function catalog() {
  return messages;
}

export function formatMessage(message, ...values) {
  return values.length ? message.replace(/\{(\d+)\}/g, (match, index) =>
    Number(index) < values.length ? String(values[index]) : match,
  ) : message;
}

// One Chinese text with two meanings in another language takes a second key:
// the text, U+0004 and a context, as gettext's msgctxt (下载 the verb, and
// "下载\u0004列表" the list the browser's ⋯ menu opens: Downloads). The
// context never shows; without a translation the text reads alone.
const CONTEXT = "\u0004";

export function translate(source, ...values) {
  const text = Object.hasOwn(messages, source) ? messages[source]
    : typeof source === "string" && source.includes(CONTEXT) ? source.slice(0, source.indexOf(CONTEXT)) : source;
  return formatMessage(text, ...values);
}
