import type { DynamicToolUIPart } from "ai";
import { cn } from "cn";
import { type ReactNode, useEffect, useId, useState } from "react";
import { Badge } from "@/components/badge";
import { Button } from "@/components/button";
import { WitCheckbox } from "@/components/wit-checkbox";
import type { CleanupCard as Card, CleanupCardGroup, CleanupDone, CleanupUndo } from "@/mygo";
import type { T } from "@/shared/i18n";

/** What the card asks the host (the Wit page's CleanupList, ConfirmCleanup and UndoCleanup). */
export type CleanupApi = {
  load(id: number): Promise<Card>;
  confirm(id: number, ids: number[]): Promise<CleanupDone>;
  undo(batch: number): Promise<CleanupUndo>;
};

/** The cleanup list a propose_cleanup or delete_mail result carries (core witList), if any. */
export function cleanupListOf(p: DynamicToolUIPart): number | undefined {
  if (p.toolName !== "propose_cleanup" && p.toolName !== "delete_mail") return undefined;
  if (p.state !== "output-available") return undefined;
  const id = (p.output as { cleanup_list?: { list_id?: unknown } } | undefined)?.cleanup_list
    ?.list_id;
  return typeof id === "number" ? id : undefined;
}

/** A byte count as app/settings_accounts.go formatBytes writes it: 1024 base, one decimal. */
export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  let v = n / 1024;
  let unit = 0;
  while (v >= 1024 && unit < 3) {
    v /= 1024;
    unit++;
  }
  return `${v.toFixed(1)} ${"KMGT"[unit]}B`;
}

const KINDS = ["suggested", "maybe", "protected"] as const;

type Phase =
  | { at: "loading" }
  | { at: "failed" }
  | { at: "list"; list: Card }
  | { at: "cancelled" }
  | { at: "done"; done: CleanupDone; undo: boolean }
  | { at: "undone"; undo: CleanupUndo };

/**
 * A cleanup list Wit proposed (ADR 0071), checkable by sender: the user's 删除 deletes the checked
 * mail for good at once, with an undo for its few seconds. Until it loads, or if it cannot, the
 * call's line (fallback) shows.
 */
export function CleanupCard({
  id,
  api,
  fallback,
  t,
}: {
  id: number;
  api: CleanupApi;
  fallback: ReactNode;
  t: T;
}) {
  const [phase, setPhase] = useState<Phase>({ at: "loading" });
  const [checked, setChecked] = useState<Set<number>>(new Set());
  const [busy, setBusy] = useState(false);
  const uid = useId();
  const load = () =>
    api.load(id).then(
      (list) => {
        setChecked(
          new Set(list.groups.flatMap((g) => g.items.filter((i) => i.checked).map((i) => i.id))),
        );
        setPhase({ at: "list", list });
      },
      () => setPhase((p) => (p.at === "loading" ? { at: "failed" } : p)),
    );
  // biome-ignore lint/correctness/useExhaustiveDependencies: loads once per list
  useEffect(() => void load(), [id]);
  const due = phase.at === "done" && phase.undo ? phase.done.due : 0;
  useEffect(() => {
    if (!due) return;
    const close = () => setPhase((p) => (p.at === "done" ? { ...p, undo: false } : p));
    const timer = setTimeout(close, Math.max(0, due - Date.now()));
    return () => clearTimeout(timer);
  }, [due]);

  const count = (n: number) => t("mail.message_count", n);
  const line = (body: ReactNode) => (
    <div role="status" className="flex items-center gap-2 rounded-lg bg-sidebar px-3 py-2 text-sm">
      {body}
    </div>
  );
  if (phase.at === "loading") return null;
  if (phase.at === "failed") return fallback;
  if (phase.at === "cancelled") return line(t("cleanup.card.cancelled"));
  if (phase.at === "undone") {
    const u = phase.undo;
    return line(
      [
        t("cleanup.undone", count(u.restored)),
        u.gone > 0 && t("cleanup.undo.gone", count(u.gone)),
        u.changed > 0 && t("cleanup.undo.changed", count(u.changed)),
      ]
        .filter(Boolean)
        .join(" · "),
    );
  }
  if (phase.at === "done") {
    const d = phase.done;
    return line(
      <>
        <span>{t("cleanup.done", count(d.messages), formatBytes(d.bytes))}</span>
        {phase.undo && (
          <Button
            variant="outline"
            size="xs"
            className="ml-auto"
            disabled={busy}
            onClick={() => {
              setBusy(true);
              api
                .undo(d.batch)
                .then((undo) => setPhase({ at: "undone", undo }))
                .catch(() => {})
                .finally(() => setBusy(false));
            }}
          >
            {t("compose.undo")}
          </Button>
        )}
      </>,
    );
  }
  const l = phase.list;
  if (l.state === "expired") return line(t("cleanup.expired"));
  if (l.state === "confirmed") return line(t("cleanup.confirmed"));
  if (l.groups.length === 0) return line(t("cleanup.empty"));

  const items = l.groups.flatMap((g) => g.items);
  const picked = items.filter((i) => checked.has(i.id));
  const pickedBytes = picked.reduce((s, i) => s + i.bytes, 0);
  const allLabel = t("cleanup.select_all", count(picked.length), formatBytes(pickedBytes));
  const idsOf = (gs: CleanupCardGroup[]) => gs.flatMap((g) => g.items.map((i) => i.id));
  // checked: all of ids, indeterminate: some of them
  const box = (key: string, ids: number[], label: string, className?: string) => {
    const n = ids.filter((i) => checked.has(i)).length;
    const all = n > 0 && n === ids.length;
    return (
      <WitCheckbox
        id={`${uid}-${key}`}
        aria-label={label}
        checked={all}
        indeterminate={n > 0 && !all}
        disabled={busy}
        className={className}
        onCheckedChange={() =>
          setChecked((prev) => {
            const next = new Set(prev);
            for (const i of ids) {
              if (all) next.delete(i);
              else next.add(i);
            }
            return next;
          })
        }
      />
    );
  };
  const confirm = () => {
    setBusy(true);
    api
      .confirm(
        l.id,
        picked.map((i) => i.id),
      )
      .then((done) => setPhase({ at: "done", done, undo: done.due > Date.now() }))
      // the host says why; the list as it is now (expired, confirmed elsewhere) says the rest
      .catch(() => load())
      .finally(() => setBusy(false));
  };

  return (
    <div className="overflow-hidden rounded-xl border-[0.5px] bg-background shadow-(--shadow-xs)">
      <div className="flex items-center gap-2 border-b-[0.5px] bg-sidebar px-3.5 py-2.5 leading-5">
        <span className="font-medium">{t("cleanup.card.title")}</span>
        <Badge tone="warning" className="ml-auto">
          {t("cleanup.card.pending")}
        </Badge>
      </div>
      <div className="flex flex-col gap-3 px-3.5 py-3 text-sm">
        <label
          htmlFor={`${uid}-all`}
          className="flex cursor-pointer select-none items-center gap-2 border-b-[0.5px] pb-2.5 text-muted-foreground text-xs"
        >
          {box(
            "all",
            items.map((i) => i.id),
            allLabel,
          )}
          <span>{allLabel}</span>
        </label>
        {l.reason && (
          <div className="flex flex-col gap-1">
            <span className="text-muted-foreground text-xs">{t("cleanup.reason")}</span>
            {/* the AI's words: plain text, never markup */}
            <p className="whitespace-pre-wrap break-words border-l-2 pl-2.5">{l.reason}</p>
          </div>
        )}
        {KINDS.map((kind) => {
          const gs = l.groups.filter((g) => g.kind === kind);
          if (gs.length === 0) return null;
          const protectedKind = kind === "protected";
          const messages = gs.reduce((s, g) => s + g.messages, 0);
          const size = formatBytes(gs.reduce((s, g) => s + g.bytes, 0));
          const title = t(`cleanup.group.${kind}`);
          return (
            <section key={kind} aria-label={title} className="flex flex-col gap-1.5">
              <div className="flex items-center gap-2 py-1">
                <label
                  htmlFor={`${uid}-${kind}`}
                  className="flex cursor-pointer select-none items-center gap-2 font-medium"
                >
                  {box(kind, idsOf(gs), title)}
                  <span>{title}</span>
                </label>
                <span className="ml-auto text-muted-foreground text-xs">
                  {protectedKind
                    ? `${count(messages)} · ${size}`
                    : `${t("cleanup.senders", gs.length)} · ${count(messages)} · ${size}`}
                </span>
              </div>
              {gs.map((g, n) => {
                const ids = idsOf([g]);
                const on = ids.some((i) => checked.has(i));
                const name = protectedKind
                  ? t(`cleanup.protect.${g.protected}`)
                  : g.name || g.sender;
                const meta = [count(g.messages), formatBytes(g.bytes)];
                if (!protectedKind && g.name) meta.push(g.sender);
                return (
                  <label
                    key={`${g.sender}\u0000${g.protected}`}
                    htmlFor={`${uid}-${kind}-${n}`}
                    className={cn(
                      "flex cursor-pointer select-none items-start gap-2.5 rounded-lg border-[0.5px] px-2.5 py-2 transition-colors",
                      on ? "bg-(--hover-tint)" : "text-muted-foreground",
                    )}
                  >
                    {box(`${kind}-${n}`, ids, name, "mt-0.5")}
                    <span className="flex min-w-0 flex-col">
                      <span className={cn("truncate", on && "text-foreground")}>{name}</span>
                      <span className="truncate text-muted-foreground text-xs">
                        {meta.join(" · ")}
                      </span>
                    </span>
                  </label>
                );
              })}
              {protectedKind && (
                <span className="px-1 text-muted-foreground text-xs">
                  {t("cleanup.group.protected.note")}
                </span>
              )}
            </section>
          );
        })}
      </div>
      <div className="flex flex-wrap items-center gap-2 border-muted border-t-[0.5px] px-3.5 py-2.5">
        <span className="text-muted-foreground text-xs">{t("cleanup.irreversible")}</span>
        <span className="ml-auto flex gap-2">
          <Button variant="outline" disabled={busy} onClick={() => setPhase({ at: "cancelled" })}>
            {t("common.cancel")}
          </Button>
          <Button
            variant="ghost"
            tone="danger"
            disabled={busy || picked.length === 0}
            onClick={confirm}
          >
            {t("cleanup.delete_n", count(picked.length))}
          </Button>
        </span>
      </div>
    </div>
  );
}
