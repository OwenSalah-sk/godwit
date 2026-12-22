import { type Result, text } from "./bridge";
import { el } from "./draft";
import { type Field, parse } from "./marked";

/** A message of the card's catalog by key, with its arguments. */
export type T = (key: string, ...args: (string | number)[]) => string;

/** Opens the list in Godwit's window with ids checked (open_cleanup through the host). */
export type Open = (listID: number, ids: number[]) => Promise<Result>;

// propose_cleanup's lines (mcpserver/cleanup.go).
const head = /^cleanup list (\d+) · /;
const groupLine =
  /^group (\d+) · (suggested|maybe|protected)(?: · (\w+))? · (checked|unchecked) · (\d+) messages · (.+)$/;

const protectedKeys = new Set([
  "starred",
  "answered",
  "replied",
  "deadline",
  "draft",
  "contact",
  "recent",
]);

const value = (fields: Field[], id: string, field: string) =>
  fields.find((f) => f.id === id && f.field === field)?.value ?? "";

type Group = {
  n: string;
  kind: string;
  why: string;
  checked: boolean;
  count: number;
  size: string;
  ids: number[];
  examples: string[];
};

function groups(lines: string[]): Group[] {
  const out: Group[] = [];
  for (const line of lines) {
    const g = line.match(groupLine);
    const last = out.at(-1);
    if (g) {
      const [, n, kind, why = "", checked, count, size] = g;
      out.push({
        n,
        kind,
        why,
        checked: checked === "checked",
        count: Number(count),
        size,
        ids: [],
        examples: [],
      });
    } else if (last && line.startsWith("ids ")) {
      last.ids = line.slice(4).split(" ").map(Number);
    } else if (last) {
      const id = line.match(/^message (\d+) · /)?.[1];
      if (id) last.examples.push(id);
    }
  }
  return out;
}

/**
 * Renders propose_cleanup's result in root: its groups, each checkable (as the list suggests),
 * and one button that opens the list in Godwit with the checked mail. The card never deletes:
 * only the user's confirmation in Godwit does (ADR 0071).
 */
export function render(root: HTMLElement, r: Result, t: T, open?: Open) {
  const shown = text(r);
  const { lines, fields } = parse(shown);
  const list = !r.isError && lines[0]?.match(head)?.[1];
  if (!list) {
    root.replaceChildren(el("p", r.isError ? "error" : "status", shown));
    return;
  }
  const card = document.createElement("article");
  card.append(el("h1", "subject", t("mcp_cleanup_title")));
  const reason = value(fields, `list-${list}`, "reason");
  if (reason) card.append(el("p", "reason", t("mcp_cleanup_reason", reason)));
  const boxes: [HTMLInputElement, number[]][] = [];
  for (const g of groups(lines)) {
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = g.checked;
    boxes.push([box, g.ids]);
    const name =
      g.kind === "protected"
        ? t(protectedKeys.has(g.why) ? `mcp_cleanup_protected_${g.why}` : "mcp_cleanup_protected")
        : value(fields, `group-${g.n}`, "from");
    const label = document.createElement("label");
    label.append(
      box,
      el("span", "from", name),
      el("span", "date", t("mcp_cleanup_messages", g.count, g.size)),
    );
    if (g.kind === "maybe") label.append(el("span", "tag", t("mcp_cleanup_maybe")));
    const subjects = g.examples
      .map((id) => value(fields, `message-${id}`, "subject"))
      .filter(Boolean);
    if (subjects.length) label.append(el("span", "snippet", subjects.join(" · ")));
    const item = document.createElement("section");
    item.append(label);
    card.append(item);
  }
  const bar = document.createElement("footer");
  const button = el("button", "", t("mcp_cleanup_confirm")) as HTMLButtonElement;
  button.type = "button";
  const status = el("p", "status", t("mcp_cleanup_note"));
  const checked = () => boxes.flatMap(([box, ids]) => (box.checked ? ids : []));
  const sync = () => {
    button.disabled = !open || checked().length === 0;
  };
  for (const [box] of boxes) box.onchange = sync;
  sync();
  button.onclick = async () => {
    if (!open) return;
    button.disabled = true;
    const got = await open(Number(list), checked()).catch(
      (e: Error): Result => ({ content: [{ type: "text", text: e.message }], isError: true }),
    );
    status.className = got.isError ? "status error" : "status";
    status.textContent = got.isError ? text(got) : t("mcp_cleanup_opened");
    sync();
  };
  bar.append(button, status);
  card.append(bar);
  root.replaceChildren(card);
}
