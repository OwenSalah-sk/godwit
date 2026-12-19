import {
  BlockquotePlugin,
  BoldPlugin,
  ItalicPlugin,
  StrikethroughPlugin,
  UnderlinePlugin,
} from "@platejs/basic-nodes/react";
import { LinkPlugin } from "@platejs/link/react";
import { ListPlugin, TaskListPlugin } from "@platejs/list-classic/react";
import {
  TableCellHeaderPlugin,
  TableCellPlugin,
  TablePlugin,
  TableRowPlugin,
} from "@platejs/table/react";
import { type AnyPluginConfig, createSlatePlugin, NodeApi } from "platejs";
import { createPlatePlugin, PlateElement, type PlateElementProps } from "platejs/react";
import React, { createContext, useContext } from "react";
import { CID_SRC, deserialize, safeHref, spreadsheet, toHTML } from "./html";

/**
 * Owns paste and drop: nothing reaches Plate's parsers or Slate's fragment insert. A Slate
 * fragment goes through toHTML with only images already owned by this draft.
 * HTML takes fromHTML's path (inert parse, loaders stripped); when that yields nothing, the plain
 * text goes in as paragraphs. Files are not taken.
 */
export const SafePastePlugin = createSlatePlugin({
  key: "safePaste",
  options: { images: {} as Record<string, string> },
}).overrideEditor(({ editor, getOption }) => ({
  transforms: {
    insertData(data: DataTransfer) {
      let html = data.getData("text/html");
      let hasImage = false;
      // Slate also writes its fragment into HTML for clipboards that omit custom MIME types.
      const fragment =
        data.getData("application/x-slate-fragment") ||
        html.match(/\sdata-slate-fragment="([A-Za-z0-9+/=]+)"/)?.[1];
      if (fragment) {
        try {
          const value = JSON.parse(decodeURIComponent(atob(fragment)));
          const images = getOption("images");
          for (const [node] of NodeApi.elements({ type: "fragment", children: value })) {
            if (node.type !== "img") continue;
            const src = String(node.url ?? "");
            if (!CID_SRC.test(src) || !Object.hasOwn(images, src.slice(4))) delete node.url;
          }
          html = toHTML(value);
          hasImage = html.includes("<img "); // only toHTML can emit this tag
        } catch {}
      }
      const text = data.getData("text/plain");
      if (editor.plugins.table && !fragment && !/<table\b/i.test(html)) {
        const tsv = data.getData("text/tab-separated-values");
        const grid = spreadsheet(tsv || text, !!tsv);
        if (grid) html = grid;
      }
      const nodes = html ? deserialize(editor, html, hasImage) : [];
      if (hasImage || nodes.some((n) => n.type === "table" || NodeApi.string(n) !== "")) {
        // Leave the caret outside the last cell. Reuse an empty paragraph
        // at the insertion point instead of leaving a blank line above it.
        const at = editor.selection?.anchor.path[0];
        const inTable = at !== undefined && editor.children[at]?.type === "table";
        if (
          nodes.at(-1)?.type === "table" &&
          at !== undefined &&
          editor.children[at]?.type === "p" &&
          editor.api.isCollapsed() &&
          NodeApi.string(editor.children[at]) === ""
        ) {
          editor.tf.insertNodes(nodes, { at: [at] });
          const next = at + nodes.length;
          if (next < editor.children.length) {
            editor.tf.select(editor.api.start([next]));
          } else if (editor.children.length > 0) {
            const end = editor.children.length - 1;
            if (editor.children[end]?.type === "table") {
              editor.tf.insertNodes({ type: "p", children: [{ text: "" }] }, { at: [end + 1] });
              editor.tf.select(editor.api.start([end + 1]));
            } else {
              editor.tf.select(editor.api.start([end]));
            }
          }
          return;
        }
        editor.tf.insertFragment(nodes);
        const end = editor.selection?.focus.path[0];
        if (
          nodes.at(-1)?.type === "table" &&
          end !== undefined &&
          editor.children[end]?.type === "table" &&
          !inTable
        ) {
          if (!editor.children[end + 1])
            editor.tf.insertNodes({ type: "p", children: [{ text: "" }] }, { at: [end + 1] });
          editor.tf.select(editor.api.start([end + 1]));
        }
        return;
      }
      if (!text) return;
      // The caret's marks (the leaf's, or what the user toggled, {} included) for every line:
      // insertBreak clears them, and the new line would take the split leaf's instead.
      const marks = editor.api.marks() ?? {};
      text.split(/\r\n|\r|\n/).forEach((line, i) => {
        if (i) editor.tf.insertBreak();
        if (line) {
          editor.marks = { ...marks };
          editor.tf.insertText(line);
        }
      });
    },
  },
}));

/** Links of the forms safeHref accepts only. */
export const linkPlugin = LinkPlugin.configure({
  render: { as: "a" },
  options: { allowedSchemes: ["http", "https", "mailto"], isUrl: (u: string) => !!safeHref(u) },
});

/** ⌘K's selection marked while its popover has focus (Editor's `held` decoration); never saved. */
export const HeldPlugin = createPlatePlugin({
  key: "held",
  node: { isLeaf: true, props: { className: "bg-border" } },
});

export const FontSizePlugin = createPlatePlugin({
  key: "fontSize",
  node: { isLeaf: true },
  render: {
    node: ({ children, leaf }) =>
      React.createElement(
        "span",
        { style: { fontSize: (leaf as Record<string, unknown>).fontSize as string } },
        children,
      ),
  },
  parsers: {
    html: {
      deserializer: {
        rules: [{ validStyle: { fontSize: "*" } }],
        parse: ({ element }) => ({ fontSize: element.style.fontSize }),
      },
    },
  },
});

export const FontFamilyPlugin = createPlatePlugin({
  key: "fontFamily",
  node: { isLeaf: true },
  render: {
    node: ({ children, leaf }) =>
      React.createElement(
        "span",
        { style: { fontFamily: (leaf as Record<string, unknown>).fontFamily as string } },
        children,
      ),
  },
  parsers: {
    html: {
      deserializer: {
        rules: [{ validStyle: { fontFamily: "*" } }],
        parse: ({ element }) => ({ fontFamily: element.style.fontFamily }),
      },
    },
  },
});

/** The draft's images as data: URLs by Content-ID (Go's ComposeState.Images), for DraftImagePlugin. */
export const DraftImages = createContext<Record<string, string>>({});

/** A draft image (`url` its cid:): shown from DraftImages; one not there yet shows as an empty box. */
function DraftImageElement(props: PlateElementProps) {
  const url = useContext(DraftImages)[String(props.element.url).slice("cid:".length)];
  return React.createElement(
    PlateElement,
    props,
    url
      ? React.createElement("img", {
          src: url,
          alt: "",
          contentEditable: false,
          className: "max-w-full select-none",
        })
      : React.createElement("span", {
          contentEditable: false,
          className: "block h-16 w-24 rounded-md bg-muted",
        }),
    props.children,
  );
}

/** An image in the body: an <img> whose src is CID_SRC, a void block. */
export const DraftImagePlugin = createPlatePlugin({
  key: "img",
  node: { isElement: true, isVoid: true, component: DraftImageElement },
  parsers: {
    html: {
      deserializer: {
        rules: [{ validNodeName: "IMG" }],
        parse: ({ element }) => {
          const url = element.getAttribute("src") ?? "";
          return CID_SRC.test(url) ? { type: "img", url } : undefined;
        },
      },
    },
  },
});

/**
 * The compose page formats: paragraph (core), bold, italic, underline, strikethrough,
 * font size, font family, link, bulleted and numbered list (list-classic ul/ol/li/lic),
 * block quote, the draft's images.
 */
export const plugins: AnyPluginConfig[] = [
  BoldPlugin,
  ItalicPlugin,
  UnderlinePlugin,
  StrikethroughPlugin,
  FontSizePlugin,
  FontFamilyPlugin,
  linkPlugin,
  ListPlugin.configurePlugin(TaskListPlugin, { enabled: false }),
  BlockquotePlugin,
  TablePlugin.withComponent((props) =>
    React.createElement(
      PlateElement,
      {
        ...props,
        as: "table",
        className:
          "my-2 border-collapse [&_td]:border [&_th]:border [&_td]:border-current/40 [&_th]:border-current/40 [&_td]:px-2 [&_th]:px-2 [&_td]:py-1 [&_th]:py-1 [&_th]:font-bold [&_th]:align-top [&_td]:align-top [&_p]:m-0",
      },
      React.createElement("tbody", null, props.children),
    ),
  )
    .configurePlugin(TableRowPlugin, { render: { as: "tr" } })
    .configurePlugin(TableCellPlugin, {
      render: { as: "td" },
      node: { dangerouslyAllowAttributes: [] },
    })
    .configurePlugin(TableCellHeaderPlugin, {
      render: { as: "th" },
      node: { dangerouslyAllowAttributes: [] },
    }),
  DraftImagePlugin,
  SafePastePlugin,
  HeldPlugin,
];
