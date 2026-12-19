import type { Descendant, SlateEditor, TElement, TText, Value } from "platejs";

// Removed with their content: anything that can load a resource or run, and form controls.
const LOADERS =
  "img,picture,source,video,audio,iframe,frame,frameset,object,embed,link,style,script,svg,math,template,noscript,title,meta,base,textarea,select";
// Only the compose editor supports tables. Keep the signature editor's existing fallback.
const TABLE_TAGS = new Set(["TABLE", "TBODY", "THEAD", "TFOOT", "TR", "TD", "TH"]);
const validSpan = (value: unknown) => /^[1-9]\d{0,2}$/.test(String(value ?? ""));
// Blocks outside the format set: a leaf becomes a paragraph, a container is unwrapped.
const BLOCKISH = new Set(
  "DIV CENTER SECTION ARTICLE HEADER FOOTER MAIN NAV ASIDE ADDRESS FIGURE FIGCAPTION DL DT DD FORM FIELDSET DETAILS SUMMARY CAPTION TABLE TBODY THEAD TFOOT TR TD TH H1 H2 H3 H4 H5 H6 PRE".split(
    " ",
  ),
);
const BLOCK = new Set([...BLOCKISH, "P", "UL", "OL", "LI", "BLOCKQUOTE"]);

/** A signature image's source: the data: URL Go's SignaturePage gives (sniffed png, jpeg, gif, webp). */
export const IMAGE_SRC = /^data:image\/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+$/;

/** A draft image's source: cid: of an image added to the draft (Go's core inlineImage names it). */
export const CID_SRC = /^cid:img-[0-9a-f]{32}@godwit$/;

const keptImage = (el: Element) => {
  const src = el.getAttribute("src") ?? "";
  return el.tagName === "IMG" && (IMAGE_SRC.test(src) || CID_SRC.test(src));
};

const SAFE_CSS_VALUE = /^([a-z0-9#%.,/\s'"\-+_]|rgba?\([0-9.,\s%]*\))+$/i;

// A size in the toolbar's range (9–36 pt); a pasted font-size:0 (hidden text) or 200px is dropped.
function inSizeRange(v: string): boolean {
  const m = /^(\d+(?:\.\d+)?)(px|pt)$/.exec(v);
  if (!m) return false;
  const pt = m[2] === "px" ? Number(m[1]) * 0.75 : Number(m[1]);
  return pt >= 9 && pt <= 36;
}

/**
 * Parses html on an inert DOMParser document (no script runs, nothing loads) and returns its body
 * with every loader element removed and every attribute dropped but <a href> and safe font styles.
 * With images (an editor's load), an <img> whose src is IMAGE_SRC or CID_SRC stays, with its src only.
 */
export function sanitize(html: string, images = false, tables = true): HTMLElement {
  const body = new DOMParser().parseFromString(html, "text/html").body;
  for (const el of body.querySelectorAll(LOADERS)) if (!(images && keptImage(el))) el.remove();
  for (const el of [...body.querySelectorAll("*")].reverse()) {
    for (const a of [...el.attributes]) {
      if (
        tables &&
        (el.tagName === "TD" || el.tagName === "TH") &&
        (a.name === "rowspan" || a.name === "colspan") &&
        validSpan(a.value)
      )
        continue;
      if (a.name === "style" && el instanceof HTMLElement) {
        const fs = el.style.fontSize;
        const ff = el.style.fontFamily;
        el.removeAttribute("style");
        if (inSizeRange(fs)) el.style.fontSize = fs;
        if (ff && SAFE_CSS_VALUE.test(ff)) el.style.fontFamily = ff;
        if (!el.getAttribute("style")) el.removeAttribute("style");
      } else if (
        !((el.tagName === "A" && a.name === "href") || (el.tagName === "IMG" && a.name === "src"))
      ) {
        el.removeAttribute(a.name);
      }
    }
    if (tables && TABLE_TAGS.has(el.tagName)) {
      if (
        (el.tagName === "TD" || el.tagName === "TH") &&
        ![...el.children].some((c) => BLOCK.has(c.tagName))
      ) {
        const p = el.ownerDocument.createElement("p");
        p.append(...el.childNodes);
        if (!p.hasChildNodes()) p.append(el.ownerDocument.createElement("br"));
        el.append(p);
      }
      continue;
    }
    if (!BLOCKISH.has(el.tagName)) continue;
    if ([...el.children].some((c) => BLOCK.has(c.tagName))) {
      el.replaceWith(...el.childNodes);
    } else {
      const p = el.ownerDocument.createElement("p");
      p.append(...el.childNodes);
      el.replaceWith(p);
    }
  }
  return body;
}

const isText = (n: Descendant): n is TText => "text" in n;

function lastText(n: TElement): TText | undefined {
  const last = n.children.at(-1);
  if (!last) return undefined;
  return isText(last) ? last : last.type === "a" ? lastText(last) : undefined;
}

// A block's last <br> alone does not render a line (richtext.FromComposeHTML drops it too).
function dropTrailingBreak(nodes: Descendant[]) {
  for (const n of nodes) {
    if (isText(n)) continue;
    if (n.children.some((c) => isText(c) || c.type === "a")) {
      const t = lastText(n);
      if (t?.text.endsWith("\n")) t.text = t.text.slice(0, -1);
    } else {
      dropTrailingBreak(n.children);
    }
  }
}

/** Plate's HTML deserializer on sanitize(html, images); also the paste path. Not normalized. */
export function deserialize(editor: SlateEditor, html: string, images = false): Descendant[] {
  const nodes = editor.api.html.deserialize({
    element: sanitize(html, images, !!editor.plugins.table),
  }) as Descendant[];
  dropTrailingBreak(nodes);
  return nodes;
}

/**
 * Loads html into editor (normalized, outside undo history) and returns the editor's value; with
 * images, its IMAGE_SRC or CID_SRC images too (the editor's "img" plugin takes the ones it shows).
 */
export function fromHTML(editor: SlateEditor, html: string, images = false): Value {
  const nodes = deserialize(editor, html, images);
  editor.children = (nodes.length ? nodes : [{ type: "p", children: [{ text: "" }] }]) as Value;
  editor.tf.withoutSaving(() => editor.tf.normalize({ force: true }));
  return editor.children;
}

/**
 * The normalised URL if it is http(s)://host… or mailto:target, else null — the forms the native
 * editor.SetLink accepts.
 */
export function safeHref(url: string): string | null {
  const s = url.trim();
  if (!/^(https?:\/\/|mailto:)/i.test(s)) return null;
  try {
    const u = new URL(s);
    if (u.protocol === "mailto:" ? u.pathname.trim() !== "" : u.hostname !== "") return u.href;
  } catch {}
  return null;
}

const esc = (s: string) =>
  s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

// Spreadsheet programs may supply only TSV. Do not treat a single tab in
// prose as a table. Quoted cells may contain line breaks, tabs or doubled quotes.
export function spreadsheet(text: string, explicit: boolean): string | undefined {
  if (!text.includes("\t")) return;
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  const input = text.replace(/\r\n?/g, "\n").replace(/\n$/, "");
  for (let i = 0; i <= input.length; i++) {
    const ch = input[i] ?? "\n";
    if (quoted) {
      if (ch !== '"') field += ch;
      else if (input[i + 1] === '"') {
        field += '"';
        i++;
      } else quoted = false;
    } else if (ch === '"' && !field) quoted = true;
    else if (ch === "\t" || ch === "\n") {
      row.push(field);
      field = "";
      if (ch === "\n") {
        if (row.length < 2 || (rows.length && row.length !== rows[0].length)) return;
        rows.push(row);
        row = [];
      }
    } else field += ch;
  }
  if (quoted || rows.length < (explicit ? 1 : 2)) return;
  return `<table>${rows.map((r) => `<tr>${r.map((v) => `<td>${esc(v).replace(/\n/g, "<br>")}</td>`).join("")}</tr>`).join("")}</table>`;
}

const isInline = (n: Descendant) => isText(n) || n.type === "a";
const textOf = (n: Descendant): string => (isText(n) ? n.text : n.children.map(textOf).join(""));

function inline(n: Descendant): string {
  if (isText(n)) {
    let s = esc(n.text).replace(/\n/g, "<br>");
    if (n.strikethrough) s = `<s>${s}</s>`;
    if (n.underline) s = `<u>${s}</u>`;
    if (n.italic) s = `<em>${s}</em>`;
    if (n.bold) s = `<strong>${s}</strong>`;
    const style: string[] = [];
    if (typeof n.fontSize === "string" && SAFE_CSS_VALUE.test(n.fontSize)) {
      style.push(`font-size: ${esc(n.fontSize)}`);
    }
    if (typeof n.fontFamily === "string" && SAFE_CSS_VALUE.test(n.fontFamily)) {
      style.push(`font-family: ${esc(n.fontFamily)}`);
    }
    if (style.length > 0) {
      s = `<span style="${style.join("; ")}">${s}</span>`;
    }
    return s;
  }
  const kids = n.children.map(inline).join("");
  const href = n.type === "a" ? safeHref(String(n.url ?? "")) : null;
  return href ? `<a href="${esc(href)}">${kids}</a>` : kids;
}

// A paragraph of inline nodes. As richtext.ToHTML: an empty one holds a <br>, and a trailing
// break needs a second one.
function para(children: Descendant[]): string {
  let body = children.map(inline).join("");
  if (body === "" || lastText({ type: "p", children })?.text.endsWith("\n")) body += "<br>";
  return `<p>${body}</p>`;
}

const blocks = (children: Descendant[]) => children.map(block).join("");

function item(n: Descendant): string {
  if (isText(n) || n.type !== "li") return `<li>${block(n)}</li>`;
  return `<li>${n.children.every(isInline) ? para(n.children) : blocks(n.children)}</li>`;
}

// Writes only the format set (and the signature's or the draft's images); any other node (or one out of place)
// becomes a paragraph of its text, or nothing when it has none (a rule).
function block(n: Descendant): string {
  if (isText(n)) return para([n]);
  const inlineOnly = n.children.every(isInline);
  switch (n.type) {
    case "table":
      return `<table border="1" cellpadding="4" cellspacing="0" style="border-collapse: collapse"><tbody>${blocks(n.children)}</tbody></table>`;
    case "tr":
      return `<tr>${blocks(n.children)}</tr>`;
    case "td":
    case "th": {
      const attrs = n.attributes as Record<string, unknown> | undefined;
      const span = (key: string) => {
        const v = attrs?.[key];
        return validSpan(v) && Number(v) > 1 ? ` ${key}="${Number(v)}"` : "";
      };
      const body = inlineOnly ? para(n.children) : blocks(n.children);
      return `<${n.type}${span("colspan")}${span("rowspan")} style="border: 1px solid #999; padding: 4px 8px; vertical-align: top">${body}</${n.type}>`;
    }
    case "img": {
      const src = String(n.url ?? "");
      return IMAGE_SRC.test(src) || CID_SRC.test(src) ? `<img src="${src}">` : "";
    }
    case "p":
    case "lic":
      if (inlineOnly) return para(n.children);
      break;
    case "blockquote":
      return `<blockquote>${inlineOnly ? para(n.children) : blocks(n.children)}</blockquote>`;
    case "ul":
    case "ol":
      return `<${n.type}>${n.children.map(item).join("")}</${n.type}>`;
  }
  const text = textOf(n);
  return text ? para([{ text }]) : "";
}

/** Serializes the editor's value to the format set's HTML; text escaped, soft breaks as <br>. */
export function toHTML(value: Value): string {
  return blocks(value);
}

// A line of the plain text: a block of inline nodes (a paragraph, a list item's text).
const isLine = (n: Descendant) => isText(n) || n.children.every(isInline);
// An image block is no line: webui's plainText reads no text in an <img>.
const isImage = (n: Descendant) => !isText(n) && n.type === "img";

/**
 * The value's plain text, the ⌘K contract webui's plainText keeps: blocks joined by "\n", a soft
 * break "\n" (the trailing one fromHTML already dropped), entities decoded; UTF-16 like JS strings.
 */
export function toText(value: Value): string {
  const lines = (ns: Descendant[]): string[] =>
    ns.flatMap((n) =>
      isImage(n) ? [] : isLine(n) ? [textOf(n)] : lines((n as TElement).children),
    );
  return lines(value).join("\n");
}

/** Where point (a text node's path and offset) falls in toText(value), in UTF-16 code units. */
export function offsetOf(value: Value, point: { path: number[]; offset: number }): number {
  let pos = 0;
  let lines = 0;
  const same = (p: number[]) =>
    p.length === point.path.length && p.every((x, i) => x === point.path[i]);
  const walk = (ns: Descendant[], path: number[], line: boolean): number | undefined => {
    for (const [i, n] of ns.entries()) {
      const at = [...path, i];
      if (isImage(n)) {
        // A point on the image (its void text) falls where the text is: before the next line.
        if (at.every((x, j) => x === point.path[j])) return pos;
        continue;
      }
      if (!line && isLine(n) && lines++ > 0) pos++; // the "\n" before a line
      if (isText(n)) {
        if (same(at)) return pos + point.offset;
        pos += n.text.length;
        continue;
      }
      const r = walk(n.children, at, line || isLine(n));
      if (r !== undefined) return r;
    }
    return undefined;
  };
  return walk(value, [], false) ?? pos;
}
