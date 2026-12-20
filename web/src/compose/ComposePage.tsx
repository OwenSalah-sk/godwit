import {
  RiArrowRightSLine,
  RiAttachment2,
  RiFileTextLine,
  RiImageLine,
  RiRefreshLine,
} from "@remixicon/react";
import { cn } from "cn";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { useDefaultLayout } from "react-resizable-panels";
import { Alert } from "@/components/alert";
import { Button } from "@/components/button";
import { NativeToasts, toast } from "@/components/toast";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { Textarea } from "@/components/ui/textarea";
import {
  type Approval,
  type Attachment,
  ComposePage as api,
  type BodyChange,
  type ComposeEdit,
  type ComposeState,
  events,
  type Review as ReviewT,
  type RunStart,
  type SendWarning,
  type WitEvent,
  type WitHistory,
} from "@/mygo";
import { type T, timeZone, useT } from "@/shared/i18n";
import { material } from "@/shared/material";
import { applyTheme, type Theme } from "@/shared/theme";
import { witError } from "@/wit/errors";
import type { Kept } from "@/wit/Panel";
import { formRound } from "@/wit/questions";
import { useResume } from "@/wit/resume";
import { approvalsOf, WitTransport } from "@/wit/transport";
import { AliasDialog, AliasPicker, type NewAlias } from "./AliasDialog";
import { Attachments } from "./Attachments";
import { ProgramBanner, WitBanner } from "./Banner";
import { type CmdKSelection, Editor, type EditorHandle } from "./editor/Editor";
import { PlainEditor } from "./editor/PlainEditor";
import { IdleToolbar } from "./editor/Toolbar";
import {
  aliasAccount,
  allAliases,
  Fields,
  type FieldsEdit,
  type FieldsHandle,
  fromAddress,
} from "./fields/Fields";
import { useFileDrop } from "./fileDrop";
import { Notices } from "./Notices";
import { OpenPGP } from "./OpenPGP";
import { CmdK } from "./review/CmdK";
import { BODY, Review, reviewSummary, Static } from "./review/Review";
import { SendBar } from "./SendBar";
import { createSaver, type Saver } from "./saver";

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

// The Wit panel and what it needs (the AI SDK, Markdown, the trace and question cards) load on
// demand: the editor does not wait for them. A draft with Wit enabled starts the import as soon as
// the draft is loaded, while the editor renders. Not React.lazy: React holds a resolved Suspense
// boundary back up to 300 ms (its reveal throttle), which showed in the panel's arrival.
type WitPanelType = typeof import("@/wit/Panel").Panel;
let witPanel: WitPanelType | undefined;
let witPanelLoading: Promise<WitPanelType> | undefined;
function loadWitPanel(): Promise<WitPanelType> {
  witPanelLoading ??= import("@/wit/Panel").then(
    (m) => {
      witPanel = m.Panel;
      return m.Panel;
    },
    (e) => {
      witPanelLoading = undefined; // a later call imports again
      throw e;
    },
  );
  return witPanelLoading;
}

/** What the toasts rise above and line up with: the bottom bar, and the send button in it. */
/** What a closing needs of the editor: whether input is frozen, the IME composition in progress, and where the settling's blur took focus from. */
interface CloseGate {
  frozen: boolean;
  closings: number;
  ime?: { ended: Promise<void>; end: () => void };
  blurred?: HTMLElement | null;
}

/** The settle hook: a composition in progress commits (blur, up to 1 s); false if it did not. */
async function settle(g: CloseGate): Promise<boolean> {
  const ime = g.ime; // blur may end the composition, clearing g.ime, synchronously
  g.blurred = null;
  if (!ime) return true;
  g.blurred = document.activeElement as HTMLElement | null;
  g.blurred?.blur(); // commits the composition
  const ok = await Promise.race([ime.ended.then(() => true), wait(1000).then(() => false)]);
  await wait(0); // WebKit sends the committed text's input after compositionend
  return ok;
}

/**
 * The compose page: loads the window's draft, autosaves it, flushes when the window closes; the
 * header fields, the body, attachments, send, and the conflict's resolution.
 *
 * A closing freezes input until its answer, so nothing typed after the flush is lost to the
 * window's Destroy. A composition in progress commits first (blur, up to 1 s) so its text is
 * flushed; one still open after that is not saved and is answered saved=false. The page cannot see whether the user kept the window, so: saved=false (the user is
 * asked and may keep it) thaws at once; saved=true thaws only if the window is still alive 2 s
 * later (the answer came too late to count). A newer closing keeps an older one from thawing.
 */
export function ComposePage() {
  const [state, setState] = useState<ComposeState>();
  const [failed, setFailed] = useState<string>();
  const [frozen, setFrozen] = useState(false);
  const saver = useRef<Saver>(undefined);
  const gate = useRef<CloseGate>({ frozen: false, closings: 0 });
  const load = useRef<() => void>(() => {});

  useEffect(() => {
    const g = gate.current;
    const freeze = (on: boolean) => {
      g.frozen = on;
      setFrozen(on);
    };
    let thawTimer: ReturnType<typeof setTimeout> | undefined;
    const off = events.closing.on(async (gen) => {
      const n = ++g.closings;
      const sv = saver.current; // cleanup may clear the ref while the flush runs
      let focused: HTMLElement | null | undefined;
      // The answer runs in the saver's queue, after the flush: no operation overlaps it.
      const answer = async (saved: boolean) => {
        focused = g.blurred;
        freeze(true);
        await api.closed(gen, saved);
      };
      // An uncommitted composition is not saved and is answered unsaved, so the user is asked.
      let saved = false;
      try {
        if (sv) saved = await sv.flush(answer);
        else {
          await answer(true); // closing before the draft loaded has nothing to flush
          saved = true;
        }
      } catch {
        // the answer did not go out: the window stays, so the page must not stay frozen
      }
      const thaw = () => {
        if (n !== g.closings) return;
        freeze(false);
        focused?.focus(); // back where the blur took it
      };
      if (saved) thawTimer = setTimeout(thaw, 2000);
      else thaw();
    });
    return () => {
      off();
      clearTimeout(thawTimer); // a thaw after unmount would set state on a torn-down page
    };
  }, []);

  useEffect(() => {
    let req = 0; // only the latest load applies (StrictMode loads twice)
    load.current = () => {
      const n = ++req;
      setFailed(undefined);
      api.load().then(
        (st) => {
          if (n !== req) return;
          if (st.wit.enabled) void loadWitPanel().catch(() => {}); // the Compose's effect reports a failure
          setState(st);
        },
        (e) => {
          if (n === req) setFailed(message(e));
        },
      );
    };
    load.current();
    return () => {
      req++;
    };
  }, []);

  useEffect(() => {
    if (!state) return;
    let stop = applyTheme(state.theme as Theme);
    const off = events.theme.on((t) => {
      stop();
      stop = applyTheme(t as Theme);
    });
    return () => {
      off();
      stop();
    };
  }, [state]);

  if (failed !== undefined) return <Failed error={failed} retry={() => load.current()} />;
  if (!state) return <main />;
  return <Compose state={state} saver={saver} gate={gate.current} frozen={frozen} />;
}

/** The Wit panel's card while its code loads: the same place, empty, so nothing moves when it comes. */
function WitPanelLoading() {
  return (
    <div className="h-full w-full rounded-xl border-[0.5px] bg-background shadow-(--shadow-xs)" />
  );
}

function Failed({ error, retry }: { error: string; retry: () => void }) {
  const t = useT();
  return (
    <main className={cn("flex h-screen flex-col", material ? "bg-window-material" : "bg-window")}>
      <div className="flex items-center gap-2 px-5 py-3 text-muted-foreground text-xs">
        <span>{errorText(error, t)}</span>
        <Button variant="ghost" size="icon-sm" aria-label={t("common.retry")} onClick={retry}>
          <RiRefreshLine />
        </Button>
      </div>
    </main>
  );
}

// ponytail: matches core's error texts (the bridge passes only err.Error()); typed error codes
// over the bridge would make this exact.
const errorKeys: [string, string][] = [
  ["draft changed since it was loaded", "error.stale_draft"],
  ["attachment exceeds the size limit", "error.too_large"],
  ["link reference that could not be restored", "error.link_ref"],
  ["placeholder that could not be restored", "error.placeholder"],
];

/** What a rejected call means to the user, in the page's copy. */
export function errorText(e: unknown, t: T): string {
  const msg = e instanceof Error ? e.message : String(e);
  const k = errorKeys.find(([text]) => msg.includes(text));
  return k ? t(k[1]) : t("error.unknown", msg);
}

/** A draft edit waiting for a decision: the page reviews it in place of the body. */
const pendingEdit = (a: Approval) =>
  a.state === "pending" && (a.tool === "update_draft" || a.tool === "update_selection");

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** A file the body can show, by its name (Go sniffs its content again). */
const IMAGE_PATH = /\.(png|jpe?g|gif|webp)$/i;

/** A file's bytes in base64, as ComposePage.AddImage takes them. */
const base64 = (f: Blob) =>
  new Promise<string>((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => {
      const url = String(r.result);
      resolve(url.slice(url.indexOf(",") + 1));
    };
    r.onerror = () => reject(r.error);
    r.readAsDataURL(f);
  });

/** update_draft's HTML from its call's JSON arguments; "" for none. */
function draftHTML(args: string): string {
  try {
    const h = JSON.parse(args)?.html;
    return typeof h === "string" ? h : "";
  } catch {
    return "";
  }
}

const fmt = (d: Date) =>
  `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;

/** The read-only signature: Go's sanitized HTML (core.SignatureShown), "" for none. */
const sigOf = (s: { signatureHtml: string }) => s.signatureHtml;
function senderOf(draft: ComposeState | BodyChange) {
  const { from, identity, alias = 0 } = draft;
  const relay = draft.appleRelay ? (draft.appleRelayAlias ?? "") : undefined;
  const address =
    draft.fromAddress ?? relay ?? fromAddress(draft.accounts, from, identity, alias).email ?? "";
  return { from, identity, alias, relay, address };
}

function senderAccounts(accounts: ComposeState["accounts"], sender: ReturnType<typeof senderOf>) {
  const { from, identity, alias, address, relay } = sender;
  if (
    relay !== undefined ||
    !address ||
    fromAddress(accounts, from, identity, alias).email === address
  )
    return accounts;
  return accounts.map((account) => {
    if (alias) {
      const aliases = account.aliases?.map((item) =>
        item.id === alias ? { ...item, email: address } : item,
      );
      return { ...account, aliases };
    }
    if (account.id !== from) return account;
    if (!identity) return { ...account, email: address };
    const identities = account.identities.map((item) =>
      item.id === identity ? { ...item, email: address } : item,
    );
    return { ...account, identities };
  });
}

const editOf = (s: ComposeEdit): ComposeEdit => ({
  to: s.to,
  cc: s.cc,
  bcc: s.bcc,
  replyTo: s.replyTo,
  subject: s.subject,
  body: s.body,
  revision: s.revision,
});

/** The review card's adjustment input (调整): what should change in the proposal, sent with Enter. */
function AdjustInput({
  busy,
  onSend,
  onCancel,
  t,
}: {
  busy: boolean;
  onSend(text: string): void;
  onCancel(): void;
  t: T;
}) {
  const [text, setText] = useState("");
  const send = () => text.trim() && onSend(text.trim());
  return (
    <div className="flex flex-col gap-2 border-muted border-t-[0.5px] px-3 py-2">
      <Textarea
        autoFocus
        rows={2}
        value={text}
        placeholder={t("wit.compose.adjust_placeholder")}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            send();
          } else if (e.key === "Escape") onCancel();
        }}
      />
      <div className="flex justify-end gap-1.5">
        <Button size="xs" variant="outline" onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <Button size="xs" disabled={busy || !text.trim()} onClick={send}>
          {t("wit.compose.adjust")}
        </Button>
      </div>
    </div>
  );
}

/**
 * The page's colour scheme and text colour as applyTheme set them, following them: the quote's
 * iframe inherits neither, so its srcdoc gets them (a value goes in only if it can't leave its
 * declaration).
 */
const pageColors = () => {
  const root = document.documentElement;
  const fg = getComputedStyle(root).getPropertyValue("--foreground").trim();
  return {
    scheme: root.classList.contains("dark") ? ("dark" as const) : ("light" as const),
    fg: /^[#\w\s(),.%/+-]+$/.test(fg) ? fg : "CanvasText",
  };
};

/**
 * Whether the sanitized quote sets its own text or background colours. A dark page's light text
 * would meet those unadapted (white on a receipt's white table), and the sandboxed frame can't be
 * adapted like the reader's, so such a quote is shown on a light canvas instead.
 */
const authoredColors = (html: string) =>
  /\bbgcolor\s*=|\b(?:color|background(?:-color|-image)?)\s*:/i.test(html);

function usePageColors(): { scheme: "light" | "dark"; fg: string } {
  const [colors, setColors] = useState(pageColors);
  useEffect(() => {
    const mo = new MutationObserver(() =>
      setColors((c) => {
        const n = pageColors();
        return n.scheme === c.scheme && n.fg === c.fg ? c : n;
      }),
    );
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "style"] });
    return () => mo.disconnect();
  }, []);
  return colors;
}

function Compose({
  state,
  saver,
  gate,
  frozen,
}: {
  state: ComposeState;
  saver: { current: Saver | undefined };
  gate: CloseGate;
  frozen: boolean;
}) {
  const t = useT(state.locale);
  const currentT = useRef(t);
  currentT.current = t;
  const fieldsRef = useRef<FieldsHandle>(null);
  const editorRef = useRef<EditorHandle>(null);
  // The edit as it stands, read synchronously: commitPending's edits arrive within the settling.
  const cur = useRef(editOf(state));
  const [f, setF] = useState(cur.current);
  const [initial, setInitial] = useState({ body: state.body, n: 0 }); // n remounts the editor
  // The draft's format: "plain" edits the body as text (PlainEditor), anything else as HTML.
  const [format, setFormat] = useState(state.format);
  const formatRef = useRef(state.format);
  const [fieldsKey, setFieldsKey] = useState(0); // remounts the fields
  const [sender, setSender] = useState(() => senderOf(state));
  const [accounts, setAccounts] = useState(() => senderAccounts(state.accounts, sender));
  const { from, identity, alias, relay, address } = sender;
  const [fromCheck, setFromCheck] = useState({ pending: false, error: state.fromError ?? "" });
  const currentCheck = useRef(fromCheck);
  const checkFrom = (error: string, pending = false) => {
    currentCheck.current = { error, pending };
    setFromCheck(currentCheck.current);
  };
  const adoptSender = (draft: ComposeState | BodyChange) => {
    const next = senderOf(draft);
    const error = currentCheck.current.error || ("fromError" in draft && draft.fromError) || "";
    setSender(next);
    setAccounts(senderAccounts(draft.accounts, next));
    checkFrom(error && next.address !== address ? "error.stale_draft" : error);
  };
  const [aliasFor, setAliasFor] = useState(0); // the account a new alias is asked for, 0 while closed
  const [pickAlias, setPickAlias] = useState(false); // "Other alias…" open
  const [signatures, setSignatures] = useState(state.signatures);
  const [fromProgram, setFromProgram] = useState(state.fromProgram); // ADR 0043: check before sending
  const [pgp, setPgp] = useState(state.openpgp); // ADR 0046: signed, encrypted
  const [pgpLookup, setPgpLookup] = useState<{
    key: string;
    missing: string[];
    failed: boolean;
  } | null>(null); // recipient key lookup result for the matching recipientsKey
  const [signature, setSignature] = useState(sigOf(state));
  const [quote, setQuote] = useState(state.quote);
  const [quoteHtml, setQuoteHtml] = useState(state.quoteHtml ?? "");
  const [showQuote, setShowQuote] = useState(false);
  const quoteColors = usePageColors();
  const quoteCanvas =
    quoteColors.scheme === "dark" && authoredColors(quoteHtml)
      ? { scheme: "light", fg: "#000", bg: "#fff" }
      : { ...quoteColors, bg: "transparent" };
  const [attachments, setAttachments] = useState<Attachment[]>(state.attachments);
  const [tooLarge, setTooLarge] = useState<string[]>([]);
  const [failed, setFailed] = useState<string[]>([]);
  const [notImage, setNotImage] = useState<string[]>([]);
  // The draft's images by Content-ID, as data: URLs: the body shows them. A draft only gains images.
  const [images, setImages] = useState<Record<string, string>>(state.images);
  const addImages = (more: Record<string, string>) => setImages((m) => ({ ...m, ...more }));
  // at: the Send later time (unix ms) the warnings were for; 0 for a send of now.
  const [warnings, setWarnings] = useState<{ list: SendWarning[]; digest: string; at: number }>({
    list: [],
    digest: "",
    at: 0,
  });
  const [blocked, setBlocked] = useState<SendWarning | null>(null);
  const [latestFailed, setLatestFailed] = useState(false);
  const retry = useRef<() => void>(() => {});
  const [sending, setSending] = useState(false);
  const [done, setDone] = useState(false); // sent: Go closes the window
  const doneRef = useRef(false);
  const [resolving, setResolving] = useState(false); // a conflict resolution runs
  const busy = useRef(false);
  const [savedAt, setSavedAt] = useState(() => fmt(new Date(state.updatedAt)));
  const [, rerender] = useState(0);
  // a reload skipped while the saver was busy, retried once idle: elsewhere is its own (reload)
  const refresh = useRef<{ elsewhere: boolean }>(undefined);
  const reloadRef = useRef(async (_elsewhere?: boolean) => {});

  // Created in an effect so StrictMode's discarded mount is disposed, not left with a live timer; a
  // layout one, re-rendered at once, so no input reaches the editor before the saver (an edit then is lost).
  useLayoutEffect(() => {
    const n = createSaver(api.save, { revision: state.revision, snapshot: editOf(state) });
    // The composition's final input lands first: committing before it would keep the half-composed text.
    n.setSettle(async () => {
      const ok = await settle(gate);
      if (ok) fieldsRef.current?.commitPending(); // a composition still open keeps its text pending
      return ok;
    });
    n.onRefused(() => lockToast.current("compose.sending.locked"));
    let last = n.status;
    const off = n.onChange(() => {
      if (n.status === "saved" && last === "saving") setSavedAt(fmt(new Date()));
      last = n.status;
      const r = refresh.current;
      if (!n.busy && r) {
        refresh.current = undefined;
        void reloadRef.current(r.elsewhere); // a reload skipped while busy: read again, checked again
      }
      rerender((i) => i + 1);
    });
    saver.current = n;
    rerender((i) => i + 1); // the handlers read the saver from the render
    return () => {
      off();
      n.dispose();
      if (saver.current === n) saver.current = undefined;
    };
  }, [state, saver, gate]);

  // Wit, when a model is configured. The page tracks what locks the body: a run streaming in the
  // panel or a ⌘K run, an edit waiting (reviewed in place of the body), a reload in flight.
  const [wit, setWit] = useState<{ tr: WitTransport; history: WitHistory; n: number }>();
  // what the panel's input and queue hold, kept across its remount after ⌘K
  const kept = useRef<Kept>({ draft: "", quoted: [], queue: [] });
  const [WitPanel, setWitPanel] = useState(() => witPanel); // its code, once loaded
  // The conversation's model and reasoning effort, as the next question asks on them (the Wit
  // page's chip): the history's, until one is picked.
  const pick = useRef({ model: "", effort: "" });
  const [modelRef, setModelRef] = useState("");
  const [effort, setEffort] = useState("");
  const history = wit?.history;
  useEffect(() => {
    if (!history) return;
    pick.current = { model: history.model, effort: history.effort };
    setModelRef(history.model);
    setEffort(history.effort);
  }, [history]);
  const [panelRunning, setPanelRunning] = useState(false);
  const [cmdkRun, setCmdkRun] = useState(0); // -1 while it starts
  const [pendings, setPendings] = useState<Approval[]>([]);
  const [review, setReview] = useState<ReviewT>();
  const [deciding, setDeciding] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [reloadErr, setReloadErr] = useState(""); // a failed reload's error, in the page's copy
  const [applied, setApplied] = useState(false);
  const [adjusting, setAdjusting] = useState(false); // the review card's adjustment input is open
  const [handed, setHanded] = useState<{ text: string }>(); // what to change, for the panel to ask
  const [cmdk, setCmdk] = useState<CmdKSelection | null>(null);
  const [streamed, setStreamed] = useState(""); // update_draft's HTML, shown while Wit writes a blank body
  const edits = useRef(0); // local body edits taken
  const runEdits = useRef(0); // body edits when the last run or decision started
  const reloads = useRef(0);
  const cmdkRef = useRef(0);
  const cmdkStop = useRef(false); // Stop asked for while the ⌘K run starts
  const ended = useRef(new Set<number>()); // runs seen ending
  const trRef = useRef<WitTransport>(undefined);
  const witResume = useResume(wit?.tr);
  // The Wit panel's width as last dragged, kept per layout (with and without the panel).
  const layout = useDefaultLayout({
    id: "compose",
    panelIds: wit ? ["editor", "wit"] : ["editor"],
  });
  const toasted = useRef(false); // the lock's toast, once per lock
  const bodyRef = useRef<HTMLDivElement>(null);
  const [toolbarSlot, setToolbarSlot] = useState<HTMLDivElement | null>(null);
  // The one way a locked page says so: once until it unlocks.
  const lockToast = useRef<(key: string) => void>(() => {});
  lockToast.current = (key) => {
    if (toasted.current) return;
    toasted.current = true;
    (key === "wit.compose.locked" ? toast.warning : toast)(t(key)); // native's toast ID is its text: one at a time
  };

  // The whole draft as stored, as a reload or a decision returns it: a send passes its revision, so
  // the recipients, account, attachments and quote shown must be its too. They commit before the
  // saver takes the revision, so no send or blur in between pairs it with what was shown before. An
  // address still being typed is kept, and the clash shown.
  const take = (l: BodyChange | ComposeState) => {
    const recipients = (e: ComposeEdit) => JSON.stringify([e.to, e.cc, e.bcc, e.replyTo]);
    if (recipients(l) !== recipients(cur.current)) fieldsRef.current?.replaced();
    cur.current = editOf(l);
    // Another format is another editor: remounted on the body, which it reads at mount.
    const reformat = (l.format === "plain") !== (formatRef.current === "plain");
    formatRef.current = l.format;
    flushSync(() => {
      setF(cur.current);
      setFormat(l.format);
      if (reformat) setInitial((i) => ({ body: l.body, n: i.n + 1 }));
      setSignatures(l.signatures);
      adoptSender(l);
      setFromProgram(l.fromProgram);
      setPgp(l.openpgp);
      setSignature(sigOf(l));
      setQuote(l.quote);
      setQuoteHtml(l.quoteHtml ?? "");
      setAttachments(l.attachments);
      if ("images" in l) addImages(l.images);
      setSavedAt(fmt(new Date(l.updatedAt)));
    });
    if (!reformat) editorRef.current?.setValue(l.body);
    // biome-ignore lint/correctness/useHookAtTopLevel: the saver's method, not a hook
    saver.current?.useLatest(l.revision, cur.current);
  };

  // Reads the draft after a run or a decision; the newest read wins. Skipped in conflict, when the
  // stored revision is not newer, or with a local edit since the run; while the saver is busy,
  // read again once it is idle. elsewhere: the draft changed outside this window (Wit's edit_draft,
  // bound to the revision the window saved): no run of its own, so only unsaved input keeps it.
  const reload = async (elsewhere = false) => {
    const n = ++reloads.current;
    setReloading(true);
    setReloadErr("");
    try {
      const l = await api.latest();
      const s = saver.current;
      if (n !== reloads.current || !s) return;
      if (s.busy) {
        refresh.current = { elsewhere: elsewhere || !!refresh.current?.elsewhere };
        return;
      }
      if (s.status === "conflict" || s.dirty || l.revision <= s.revision) return;
      if (elsewhere) {
        setApplied(false); // an undo of an earlier run would be stale now
        return take(l);
      }
      if (edits.current !== runEdits.current) return;
      take(l);
      setApplied(true);
    } catch (e) {
      if (n === reloads.current) setReloadErr(witError(message(e), t));
    } finally {
      // A run's end reloads: its streamed text goes (adopted or not), so no later run shows it.
      if (n === reloads.current) {
        setReloading(false);
        setStreamed("");
      }
    }
  };

  reloadRef.current = reload;
  useEffect(() => events.draftChanged.on(() => void reloadRef.current(true)), []);
  // The Format menu's commands, sent only while the body has the focus (onFocusChange).
  useEffect(() => events.format.on((key) => editorRef.current?.format(key)), []);

  // The panel follows the draft's conversation again (after ⌘K: the one its edit waits in).
  const refollow = () => {
    const tr = trRef.current;
    if (!tr) return;
    tr.follow().then(
      (history) => {
        if (!history) return; // a newer follow's
        setPendings(approvalsOf(history).filter(pendingEdit));
        witResume.reset(); // the remounted panel must not resume an old run
        setWit((w) => w && { tr, history, n: w.n + 1 });
      },
      (e) => toast.error(witError(message(e), t)),
    );
  };

  const onWit = useRef<(ev: WitEvent) => void>(() => {});
  onWit.current = (ev) => {
    if (ev.kind === "tool_call" && ev.call?.name === "update_draft")
      setStreamed(draftHTML(ev.call.args));
    if (ev.kind === "interrupted") setPendings(ev.approvals.filter(pendingEdit));
    if (!ev.ends) return;
    // Over: none of its body edits waits any more (an interrupt's are set above).
    if (ev.kind !== "interrupted") setPendings((p) => p.filter((x) => x.run !== ev.run));
    ended.current.add(ev.run);
    if (ev.run === cmdkRef.current) {
      cmdkRef.current = 0;
      setCmdkRun(0);
      refollow();
    }
    void reload();
  };

  // A run starts only once the edit is saved (the saver's queue); nothing runs if that fails.
  const startRun = useRef(async (start: () => Promise<RunStart>) => {
    const s = saver.current;
    setApplied(false);
    setStreamed("");
    const r = await s?.run(async (rev) => {
      runEdits.current = edits.current;
      const rs = await start();
      return { revision: rev, conflict: false, run: rs.run, turn: rs.turn };
    });
    if (!r) throw new Error(""); // not saved: the status says why; the panel shows no error
    return { run: r.run, turn: r.turn };
  });

  // The page listens, then the transport, before follow reads.
  useEffect(() => {
    if (!state.wit.enabled) return;
    const off = events.wit.on((ev) => onWit.current(ev));
    const tr = new WitTransport({
      ask: (text, quoted = []) =>
        startRun.current(() =>
          api.ask(text, quoted, pick.current.model, pick.current.effort, timeZone()),
        ),
      skill: (id, lang) => startRun.current(() => api.skill(id, lang, timeZone())),
      follow: () => api.follow(),
      stop: (run) => api.stop(run),
    });
    trRef.current = tr;
    let live = true;
    // The panel's code and the conversation, side by side (ComposePage started the import).
    loadWitPanel().then(
      (P) => live && setWitPanel(() => P),
      (e) => live && toast.error(witError(message(e), currentT.current)),
    );
    tr.follow().then(
      (history) => {
        if (!live || !history) return;
        setPendings(approvalsOf(history).filter(pendingEdit));
        setWit({ tr, history, n: 0 });
      },
      (e) => live && toast.error(witError(message(e), currentT.current)),
    );
    return () => {
      live = false;
      off();
      tr.close();
    };
  }, [state]);

  const current = pendings[0];
  const currentId = current?.id;
  useEffect(() => {
    setReview(undefined);
    setAdjusting(false); // a new edit under review: its card opens without the input
    if (!currentId) return;
    let live = true;
    api.review(currentId).then(
      (r) => live && setReview(r),
      (e) => live && toast.error(witError(message(e), currentT.current)),
    );
    return () => {
      live = false;
    };
  }, [currentId]);

  const reviewing = review && review.approval === currentId ? review : undefined;

  const sv = saver.current;
  const locked = frozen || done || resolving || !!sv?.frozen;
  // the panel reports its run once its code is there; until then a run the history has locks the page
  const running = (WitPanel ? panelRunning : !!wit?.history.running) || cmdkRun !== 0;
  const witLocked = running || !!current || reloading || sending;
  const anyLocked = witLocked || resolving || !!sv?.frozen;
  useEffect(() => {
    if (!anyLocked) toasted.current = false;
  }, [anyLocked]);
  const finish = () => {
    doneRef.current = true;
    setDone(true);
  };

  const edit = (e: Partial<ComposeEdit>) => {
    // A closing's answer is out (the window may be gone), the draft is sent, or a
    // conflict resolution is replacing it.
    if (gate.frozen || doneRef.current || busy.current) return;
    const n = { ...cur.current, ...e };
    if (sv?.edit(n) === false) return; // refused while an operation runs
    cur.current = n;
    setF(n);
    // Only the body counts for Wit: a reload skips a body edited since the run; fields don't block it.
    if (e.body !== undefined) {
      edits.current++;
      setApplied(false);
    }
    setWarnings({ list: [], digest: "", at: 0 });
    setBlocked(null);
  };
  const failure = (e: unknown) => toast.error(errorText(e, t));
  // The recipients without a valid OpenPGP key, read from the local keyring while encryption is asked for.
  const recipientsKey = JSON.stringify([...f.to, ...f.cc, ...f.bcc]);
  const recipientCount = f.to.length + f.cc.length + f.bcc.length;
  const needPgpCheck = pgp.available && pgp.encrypt !== "off" && recipientCount > 0;
  const curPgpLookup = pgpLookup && pgpLookup.key === recipientsKey ? pgpLookup : null;
  const pgpMissing = curPgpLookup?.missing ?? [];
  const pgpCheckFailed = curPgpLookup?.failed ?? false;
  const pgpChecking = needPgpCheck && !curPgpLookup;
  useEffect(() => {
    const addrs = JSON.parse(recipientsKey) as string[];
    if (!pgp.available || pgp.encrypt === "off" || addrs.length === 0) {
      setPgpLookup(null);
      return;
    }
    let live = true;
    const id = setTimeout(() => {
      api.openPGPMissing(addrs).then(
        (m) => {
          if (live) setPgpLookup({ key: recipientsKey, missing: m ?? [], failed: false });
        },
        () => {
          if (live) setPgpLookup({ key: recipientsKey, missing: [], failed: true });
        },
      );
    }, 300);
    return () => {
      live = false;
      clearTimeout(id);
    };
  }, [recipientsKey, pgp.available, pgp.encrypt]);
  // Plugins warned and none blocked: Send reads 仍然发送 and goes ahead despite the warnings.
  const warned = warnings.list.length > 0 && !blocked;

  /** Sends now, or at at (unix ms) for Send later; digest goes ahead despite its warnings. */
  const send = async (digest = "", at = 0) => {
    const allowed = () =>
      currentCheck.current === fromCheck && !fromCheck.pending && !fromCheck.error;
    if (!sv || locked || sending || !allowed()) return;
    setSending(true);
    try {
      const sent = await sv.run(async (revision) => {
        const result = allowed() ? await api.send(revision, digest, at) : undefined;
        return { revision, conflict: !!result?.conflict, result };
      });
      const result = sent?.result;
      if (!result) return;
      if (result.sent) finish();
      if (result.fromError) checkFrom(result.fromError);
      setWarnings({ list: result.warnings ?? [], digest: result.digest, at });
      setBlocked(result.blocked);
    } catch (e) {
      failure(e);
    } finally {
      setSending(false);
    }
  };
  const chooseSender = async (choice?: { account: number; identity: number; alias: number }) => {
    if (!sv || gate.frozen || busy.current || doneRef.current || currentCheck.current.pending)
      return;
    if (currentCheck.current !== fromCheck || (!choice && !fromCheck.error)) return;
    checkFrom(currentCheck.current.error, true);
    setWarnings({ list: [], digest: "", at: 0 });
    setBlocked(null);
    try {
      const result = await sv.run(async (revision) => {
        if (!choice) return api.confirmFrom(revision, address);
        const { account, identity, alias } = choice;
        const change = alias
          ? await api.setAlias(account, alias, revision)
          : await api.setFrom(account, identity, revision);
        if (change.conflict) return change;
        const snapshot = {
          ...cur.current,
          revision: change.revision,
          cc: change.cc ?? [],
          replyTo: change.replyTo,
        };
        cur.current = snapshot;
        const next = {
          from: account,
          identity,
          alias,
          relay: undefined,
          address:
            change.fromAddress ?? fromAddress(accounts, account, identity, alias).email ?? "",
        };
        flushSync(() => {
          setF(snapshot);
          setSender(next);
          setAccounts((previous) => senderAccounts(previous, next));
          setPgp(change.openpgp); // the new account's key, or none
          setSignature(sigOf(change));
          setSavedAt(fmt(new Date(change.updatedAt)));
        });
        return { ...change, snapshot };
      });
      if (result && !result.conflict) checkFrom("");
      else if (sv.status === "conflict") checkFrom("error.stale_draft");
      else checkFrom("compose.status.unsaved");
    } catch (e) {
      checkFrom(message(e) || "error.generic");
    }
  };
  const onFrom = (account: number, identity: number) =>
    chooseSender({ account, identity, alias: 0 });
  const onAlias = (account: number, alias: number) =>
    account === from && alias === sender.alias
      ? chooseSender()
      : chooseSender({ account, identity: 0, alias });
  const createAlias = async (a: NewAlias) =>
    api.newAlias(aliasFor, a.random, a.prefix, a.signedSuffix, a.note);
  const onSignature = async (id: number) => {
    if (!sv) return;
    try {
      const r = await sv.run((rev) => api.setSignature(id, rev));
      if (!r || r.conflict) return;
      setSignature(sigOf(r));
      setSavedAt(fmt(new Date(r.updatedAt)));
    } catch (e) {
      failure(e);
    }
  };
  // Sign and Encrypt (ADR 0046), saved against the revision as an account switch is.
  const onOpenPGP = async (sign: boolean, encrypt: string) => {
    if (!sv) return;
    try {
      const r = await sv.run((rev) => api.setOpenPGP(sign, encrypt, rev));
      if (r && !r.conflict) {
        setPgp(r.openpgp);
        setSavedAt(fmt(new Date(r.updatedAt)));
      }
    } catch (e) {
      failure(e);
    }
  };
  const change = async (op: (rev: number) => ReturnType<typeof api.addAttachments>) => {
    if (!sv) return;
    try {
      const r = await sv.run(op);
      if (!r) return;
      // A conflict that stopped the adding part way still lists the files added (with a revision).
      if (!r.conflict || r.revision) {
        setAttachments(r.attachments);
        setSavedAt(fmt(new Date(r.updatedAt)));
      }
      setTooLarge(r.tooLarge ?? []);
      setFailed(r.failed ?? []);
      setNotImage(r.notImage ?? []);
      if (r.images?.length) {
        flushSync(() => addImages(Object.fromEntries(r.images.map((i) => [i.cid, i.url]))));
        editorRef.current?.insertImages(r.images.map((i) => i.cid)); // the body's save follows
      }
    } catch (e) {
      failure(e);
    }
  };
  // Image files pasted or dropped on the body, added one after the other.
  const onImageFiles = async (files: File[]) => {
    for (const file of files) {
      await change((rev) => base64(file).then((data) => api.addImage(rev, file.name, data)));
    }
  };
  // Files dropped on the window are attached as the attach button's are, and only when it is enabled.
  // Image files dropped on the body go in it (#812), as a pasted one does; the rest are attached.
  // A plain body shows no images, so there every file is attached.
  const dragging = useFileDrop(!locked && !witLocked, ({ paths, x, y }) => {
    const onBody =
      format !== "plain" && !!document.elementFromPoint?.(x, y)?.closest("[data-body]");
    const images = onBody ? paths.filter((p) => IMAGE_PATH.test(p)) : [];
    const rest = paths.filter((p) => !images.includes(p));
    void (async () => {
      if (images.length) await change((rev) => api.attachDropped(rev, images, true));
      if (rest.length) await change((rev) => api.attachDropped(rev, rest, false));
    })();
  });
  // A body operation (a decision, undo) in the saver's queue; its BodyChange is adopted at once.
  const bodyOp = async (op: () => Promise<BodyChange>) => {
    if (!sv) return null;
    setDeciding(true);
    try {
      const r = await sv.run(op);
      if (r && !r.conflict) {
        take(r);
      }
      return r;
    } catch (e) {
      toast.error(witError(message(e), t));
      return null;
    } finally {
      setDeciding(false);
    }
  };
  // Decides the edit reviewed; the run it resumes streams in the panel, and the draft is read again.
  const decide = async (op: (id: number) => Promise<BodyChange>, accepts: boolean) => {
    const a = current;
    if (!a || deciding) return false;
    runEdits.current = edits.current;
    const r = await bodyOp(() => witResume.decide(a.run, () => op(a.id)));
    if (r) setPendings((p) => p.filter((x) => x.id !== a.id));
    if (r && !r.conflict && accepts) setApplied(true); // the body took Wit's edit: undo offers it back
    void reload();
    return !!r;
  };
  // 调整: the proposal is set aside unapplied (the body stays as it was), and what should change in it
  // goes to Wit as the next question, which revises it.
  const adjust = async (text: string) => {
    setAdjusting(false);
    if (await decide((id) => api.decide(id, false), false)) setHanded({ text });
  };
  // Decides a tool's call (its card in the panel), or every one of its run waiting; the run it
  // resumes streams in the panel.
  const decideTool = async (a: Approval, accept: boolean, all: boolean) => {
    if (deciding) return false;
    runEdits.current = edits.current;
    const r = await bodyOp(() =>
      witResume.decide(a.run, () =>
        all ? api.decideAll(a.run, accept) : api.decide(a.id, accept),
      ),
    );
    if (r && all) {
      // The run's body edits were decided with it: no longer reviewed; an accepted one applied.
      const edited = pendings.some((x) => x.run === a.run);
      setPendings((p) => p.filter((x) => x.run !== a.run));
      if (edited && accept && !r.conflict) setApplied(true);
    }
    return !!r;
  };
  const answerTool = async (a: Approval, answers: string[][]) => {
    if (deciding) return false;
    runEdits.current = edits.current;
    return !!(await bodyOp(() =>
      witResume.decide(a.run, () => api.answer(a.id, formRound(a), answers)),
    ));
  };
  const undo = async () => {
    setApplied(false);
    await bodyOp(() => api.undo());
  };
  // Plain text or HTML: the draft is saved in the other format, its body turned into it (Go's
  // core.Draft.Format), and adopted as stored.
  const toggleFormat = async () => {
    if (!sv || locked || witLocked) return;
    const next = format === "plain" ? "html" : "plain";
    setApplied(false);
    try {
      const r = await sv.run((rev) => api.setFormat(next, rev));
      if (r && !r.conflict) take(r);
    } catch (e) {
      failure(e);
    }
  };
  const closeCmdK = useCallback(() => setCmdk(null), []);
  const openCmdK = (sel: CmdKSelection) => {
    setApplied(false); // ⌘K clears it, as a run or an edit does
    setCmdk(sel);
  };
  // A ⌘K run still starting is stopped as soon as Rewrite returns its ID.
  const stopRun = (run: number) =>
    void api.stop(run).catch((e) => toast.error(witError(message(e), t)));
  const stop = () => {
    if (cmdkRun === -1) cmdkStop.current = true;
    else if (cmdkRun > 0) stopRun(cmdkRun);
    else wit?.tr.stop().catch((e) => toast.error(witError(message(e), t)));
  };
  // ⌘K: saved first, then the selection of the text as saved is rewritten (a run of its own).
  const rewrite = async (sel: CmdKSelection, instruction: string) => {
    setCmdk(null);
    setApplied(false);
    if (!sv) return;
    cmdkRef.current = -1;
    cmdkStop.current = false;
    setCmdkRun(-1);
    try {
      const r = await sv.run((rev) => {
        runEdits.current = edits.current;
        return api.rewrite(rev, sel.text, sel.start, sel.end, instruction);
      });
      if (r && !r.conflict && !ended.current.has(r.run)) {
        cmdkRef.current = r.run;
        setCmdkRun(r.run);
        if (cmdkStop.current) stopRun(r.run);
        return;
      }
      if (r && !r.conflict) refollow(); // over already
    } catch (e) {
      toast.error(witError(message(e), t));
    } finally {
      cmdkStop.current = false;
    }
    cmdkRef.current = 0;
    setCmdkRun(0);
  };

  // The conflict: read the draft as stored; keep mine saves the local edit over it, use latest
  // takes it. Either way its account, signature, quote and attachments (not edited here) are adopted.
  // One at a time, the form frozen throughout; a reply for a saver since replaced is dropped.
  const resolve = async (mine: boolean) => {
    if (!sv || busy.current) return;
    busy.current = true;
    setResolving(true);
    retry.current = () => resolve(mine);
    try {
      let l: ComposeState;
      try {
        l = await api.latest();
      } catch {
        setLatestFailed(true);
        return;
      }
      if (saver.current !== sv) return;
      setLatestFailed(false);
      flushSync(() => {
        setSignatures(l.signatures);
        adoptSender(l);
        setFromProgram(l.fromProgram);
        setPgp(l.openpgp);
        setSignature(sigOf(l));
        setQuote(l.quote);
        setQuoteHtml(l.quoteHtml ?? "");
        setAttachments(l.attachments);
        addImages(l.images);
      });
      if (mine) {
        await sv.keepMine(l.revision);
        return;
      }
      cur.current = editOf(l);
      formatRef.current = l.format;
      flushSync(() => {
        setF(cur.current);
        setFormat(l.format);
        setInitial((i) => ({ body: l.body, n: i.n + 1 })); // remounts the editor
        setFieldsKey((k) => k + 1);
        setSavedAt(fmt(new Date(l.updatedAt)));
      });
      // biome-ignore lint/correctness/useHookAtTopLevel: the saver's method, not a hook
      sv.useLatest(l.revision, cur.current);
    } finally {
      busy.current = false;
      setResolving(false);
    }
  };

  const status = sv?.status === "saving" || sv?.status === "saved" ? sv.status : "unsaved";
  // Wit writes a blank body: its text shows read-only until the draft is read again.
  const writing = (running || reloading) && !f.body.replace(/<[^>]*>|&nbsp;/g, "").trim();
  const showEditor = !reviewing && !writing;
  const attach = (
    <Button
      variant="ghost"
      size="icon-sm"
      className="size-7 rounded-md text-foreground/80 disabled:opacity-100"
      aria-label={t("compose.attach")}
      disabled={locked || witLocked} // an attachment bumps the revision: a waiting edit would go stale
      onClick={() => change((rev) => api.addAttachments(rev, false))}
    >
      <RiAttachment2 className="size-3.75" />
    </Button>
  );
  const insertImage = (
    <Button
      variant="ghost"
      size="icon-sm"
      className="size-7 rounded-md text-foreground/80 disabled:opacity-100"
      aria-label={t("compose.image")}
      disabled={locked || witLocked}
      onClick={() => change((rev) => api.addAttachments(rev, true))}
    >
      <RiImageLine className="size-3.75" />
    </Button>
  );
  const plain = format === "plain";
  // The format switch, then attach: what every toolbar ends in.
  const tools = (
    <>
      <Button
        variant="ghost"
        size="icon-sm"
        className="size-7 rounded-md text-foreground/80 aria-pressed:bg-accent disabled:opacity-100"
        aria-label={t("compose.format.plain")}
        title={t("compose.format.plain")}
        aria-pressed={plain}
        disabled={locked || witLocked}
        onClick={() => void toggleFormat()}
      >
        <RiFileTextLine className="size-3.75" />
      </Button>
      {!plain && insertImage}
      {attach}
    </>
  );
  const title = f.subject.trim() || t("compose.new");
  const statusText =
    status === "saved" ? t("compose.status.saved", savedAt) : t(`compose.status.${status}`);
  // The title bar is native's (it also names the window): the subject and the save status.
  useEffect(() => {
    void api.titleBar(title, statusText).catch(() => {});
  }, [title, statusText]);
  // After the body's text: the signature, then the quoted mail behind its toggle.
  const tail = (
    <>
      {signature && (
        <div
          data-slot="signature-preview"
          className={cn(
            "text-xs text-muted-foreground [&_a]:underline [&_img]:max-w-full",
            plain && "whitespace-pre-wrap font-mono", // the escaped text it is sent as
          )}
          // biome-ignore lint/security/noDangerouslySetInnerHtml: Go sanitized it (SanitizeDraft) before inlining its images
          dangerouslySetInnerHTML={{ __html: signature }}
        />
      )}
      {quote && (
        <div className="mt-2 text-xs text-muted-foreground">
          <Button
            variant="ghost"
            size="sm"
            className="-ml-2 gap-1.5 px-2 font-normal text-muted-foreground text-xs"
            aria-expanded={showQuote}
            onClick={() => setShowQuote(!showQuote)}
          >
            <RiArrowRightSLine
              className={`size-3.5 transition-transform ${showQuote ? "rotate-90" : ""}`}
            />
            {t("compose.quote.show")}
          </Button>
          {showQuote &&
            (quoteHtml ? (
              <iframe
                title={t("compose.quote.show")}
                sandbox=""
                className="mt-2 h-80 w-full border-l-2 pl-3"
                style={{ colorScheme: quoteCanvas.scheme }} // as the srcdoc's, else the canvas is opaque
                srcDoc={`<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'"><meta name="referrer" content="no-referrer"><style>html{color-scheme:${quoteCanvas.scheme};color:${quoteCanvas.fg};background:${quoteCanvas.bg}}</style></head><body>${quoteHtml}</body></html>`}
              />
            ) : (
              <div className={cn("mt-2 whitespace-pre-wrap border-l-2 pl-3", plain && "font-mono")}>
                {quote}
              </div>
            ))}
        </div>
      )}
    </>
  );

  return (
    <main
      aria-label={title}
      className={cn("flex h-screen flex-col", material ? "bg-window-material" : "bg-window")}
      onCompositionStart={() => {
        let end = () => {};
        const ended = new Promise<void>((r) => (end = r));
        gate.ime = { ended, end };
        sv?.setComposing(true);
      }}
      onCompositionEnd={() => {
        gate.ime?.end();
        gate.ime = undefined;
        sv?.setComposing(false);
      }}
      onKeyDown={(e) => {
        // Typing into a locked page says why, once: an operation (sending) anywhere; Wit's lock in
        // the body (not on the review's own buttons). Read-only inputs never reach the saver.
        const target = e.target as HTMLElement;
        if (e.key.length === 1 && !e.metaKey && !e.ctrlKey && !gate.frozen && !done) {
          if (sv?.frozen || resolving || sending) lockToast.current("compose.sending.locked");
          else if (witLocked && bodyRef.current?.contains(target) && !target.closest("button"))
            lockToast.current("wit.compose.locked");
        }
        if (e.key !== "Enter" || !(e.metaKey || e.ctrlKey) || e.nativeEvent.isComposing) return;
        e.preventDefault();
        void send();
      }}
    >
      {/* A row of cards on the window's material: the compose column, the Wit panel beside it,
          the gap between them a grip that sets the panel's width. */}
      <ResizablePanelGroup
        orientation="horizontal"
        className="min-h-0 flex-1 px-2 pb-2"
        defaultLayout={layout.defaultLayout}
        onLayoutChanged={layout.onLayoutChanged}
      >
        <ResizablePanel id="editor" minSize={320}>
          <section className="flex h-full min-w-0 flex-col overflow-hidden rounded-xl border-[0.5px] bg-background shadow-(--shadow-xs)">
            <div data-scroll className="flex min-h-0 flex-1 flex-col overflow-auto">
              {fromProgram && (
                <ProgramBanner
                  title={t("mail.draft.from_program")}
                  help={t("mail.draft.from_program_detail")}
                />
              )}
              <Fields
                key={fieldsKey}
                ref={fieldsRef}
                frozen={locked}
                accounts={accounts}
                menu={api.popupMenu}
                from={from}
                identity={identity}
                address={address}
                onKeepFrom={fromCheck.error ? () => void chooseSender() : undefined}
                onFrom={onFrom}
                signatures={signatures}
                onSignature={onSignature}
                alias={alias}
                relay={relay}
                onAlias={onAlias}
                onNewAlias={setAliasFor}
                onPickAlias={() => setPickAlias(true)}
                to={f.to}
                cc={f.cc}
                bcc={f.bcc}
                replyTo={f.replyTo}
                subject={f.subject}
                onChange={(e: FieldsEdit) => edit(e)}
                onSearch={api.searchContacts}
                t={t}
              />
              {fromCheck.error && (
                <Alert tone="warning" className="mx-4 mt-2">
                  <p className="font-medium [overflow-wrap:anywhere]">
                    {fromCheck.error === "error.stale_draft"
                      ? `${t("compose.from")} ${address || t("compose.from.apple_relay")}`
                      : t("compose.from.failed", address || t("compose.from.apple_relay"))}
                  </p>
                  <p className="[overflow-wrap:anywhere]">{witError(fromCheck.error, t)}</p>
                  <Button
                    className="mt-1 self-start"
                    size="sm"
                    variant="outline"
                    disabled={locked || fromCheck.pending}
                    onClick={() => void chooseSender()}
                  >
                    {t(
                      fromCheck.error === "error.stale_draft"
                        ? "common.confirm"
                        : "compose.from.keep",
                    )}
                  </Button>
                </Alert>
              )}
              <AliasPicker
                open={pickAlias}
                aliases={allAliases(accounts)}
                onPick={(x) => {
                  setPickAlias(false);
                  onAlias(aliasAccount(accounts, x.alias.id, from), x.alias.id);
                }}
                onClose={() => setPickAlias(false)}
                t={t}
              />
              <AliasDialog
                open={aliasFor !== 0}
                options={api.aliasOptions}
                create={createAlias}
                onCreated={(a) => {
                  const account = aliasFor;
                  setAliasFor(0);
                  setAccounts((l) =>
                    l.map((x) =>
                      x.id === account ? { ...x, aliases: [...(x.aliases ?? []), a] } : x,
                    ),
                  );
                  onAlias(account, a.id);
                }}
                onClose={() => setAliasFor(0)}
                t={t}
              />
              {/* The body: locked while Wit writes or an edit waits (typing there toasts why, once). */}
              <div ref={bodyRef} className="flex flex-col">
                {reloadErr && (
                  <Alert
                    tone="danger"
                    className="mx-4 mt-2"
                    action={
                      <Button
                        variant="outline"
                        tone="danger"
                        size="sm"
                        onClick={() => void reload()}
                      >
                        {t("common.retry")}
                      </Button>
                    }
                  >
                    <p>{reloadErr}</p>
                  </Alert>
                )}
                {running && (
                  <WitBanner text={t("wit.compose.writing_banner")}>
                    <Button variant="outline" size="sm" onClick={stop}>
                      {t("wit.stop")}
                    </Button>
                  </WitBanner>
                )}
                {applied && !witLocked && !locked && (
                  <div className="mx-4 mt-2 flex items-center gap-2 text-muted-foreground text-xs">
                    <span>{t("wit.compose.applied")}</span>
                    <Button variant="link" size="sm" onClick={undo}>
                      {t("wit.compose.undo")}
                    </Button>
                  </div>
                )}
                {reviewing && (
                  <Review
                    key={reviewing.approval}
                    review={reviewing}
                    images={images}
                    busy={deciding}
                    onDecide={(accept) => decide((id) => api.decide(id, accept), accept)}
                    onFinish={(ds) => decide((id) => api.finish(id, ds), ds.includes(1))}
                    after={tail}
                    t={t}
                  />
                )}
                {/* The editor stays mounted, hidden, while a review or Wit's writing shows: its undo history lives in it. */}
                {/* biome-ignore lint/a11y/noStaticElementInteractions: a click below the text only moves focus into it */}
                <div
                  data-locked={running || undefined}
                  hidden={!!reviewing}
                  data-body
                  className={`${BODY} data-locked:bg-sidebar`}
                  onMouseDown={(e) => {
                    if (e.target !== e.currentTarget) return;
                    e.preventDefault();
                    e.currentTarget
                      .querySelector<HTMLElement>("[contenteditable=true], textarea")
                      ?.focus();
                  }}
                >
                  {writing && <Static html={streamed} label={t("compose.body")} caret />}
                  <div hidden={writing} className="contents">
                    {plain ? (
                      <PlainEditor
                        ref={editorRef}
                        key={`${state.draftId}:${initial.n}`}
                        initial={initial.body}
                        readOnly={locked || witLocked || !showEditor}
                        placeholder={wit && !state.wit.translateOnly ? t("wit.compose.empty") : ""}
                        onChange={(body) => edit({ body })}
                        t={t}
                        toolbarSlot={showEditor ? toolbarSlot : null}
                        attach={tools}
                      />
                    ) : (
                      <Editor
                        ref={editorRef}
                        key={`${state.draftId}:${initial.n}`}
                        initial={initial.body}
                        readOnly={locked || witLocked || !showEditor}
                        placeholder={wit && !state.wit.translateOnly ? t("wit.compose.empty") : ""}
                        onChange={(body) => edit({ body })}
                        onComposing={() => {}} // <main> tracks compositions, the fields' too
                        t={t}
                        onCmdK={
                          wit && !locked && !witLocked && !state.wit.translateOnly
                            ? openCmdK
                            : undefined
                        }
                        toolbarSlot={showEditor ? toolbarSlot : null}
                        attach={tools}
                        images={images}
                        onImageFiles={
                          locked || witLocked ? undefined : (fs) => void onImageFiles(fs)
                        }
                        onFocusChange={(on) => void api.editing(on).catch(() => {})}
                        popover={
                          cmdk &&
                          !locked &&
                          !witLocked && (
                            <CmdK
                              onSubmit={(instruction) => void rewrite(cmdk, instruction)}
                              onClose={closeCmdK}
                              t={t}
                            />
                          )
                        }
                      />
                    )}
                  </div>
                  {!reviewing && tail /* the review shows it after its own text */}
                </div>
              </div>
              <div className="mx-4 mb-4 flex flex-col gap-4 *:empty:hidden">
                <Attachments
                  items={attachments}
                  tooLarge={tooLarge}
                  failed={failed}
                  notImage={notImage}
                  frozen={locked}
                  onOpen={(id) => void api.openAttachment(id).catch(failure)}
                  onRemove={(id) =>
                    change((rev) =>
                      api.removeAttachment(id, rev).then((c) => ({
                        ...c,
                        tooLarge: [],
                        failed: [],
                        images: [],
                        notImage: [],
                      })),
                    )
                  }
                  t={t}
                />
                <Notices
                  warnings={warnings.list}
                  blocked={blocked}
                  conflict={sv?.status === "conflict"}
                  latestFailed={latestFailed}
                  frozen={locked}
                  onKeepMine={() => resolve(true)}
                  onUseLatest={() => resolve(false)}
                  onRetry={() => retry.current()}
                  t={t}
                />
              </div>
            </div>
            {/* The toolbar (rendered by the editor into the slot, or idle while none shows), then Send. */}
            <div data-bar className="mx-4 flex shrink-0 flex-wrap items-center gap-2 py-3">
              <div ref={setToolbarSlot} data-toolbar className="contents">
                {!showEditor && <IdleToolbar t={t} attach={tools} />}
              </div>
              <OpenPGP
                state={pgp}
                missing={pgpMissing}
                recipients={recipientCount}
                checking={pgpChecking}
                checkFailed={pgpCheckFailed}
                frozen={locked}
                onChange={onOpenPGP}
                menu={api.popupMenu}
                t={t}
              />
              <SendBar
                sending={sending}
                frozen={locked || fromCheck.pending || !!fromCheck.error}
                anyway={warned}
                scheduledFor={state.scheduledFor}
                onSend={() => (warned ? send(warnings.digest, warnings.at) : send())}
                onSendNow={() => send()}
                onSendLater={(at) => send("", at)}
                menu={api.popupMenu}
                later={api.sendLater}
                t={t}
              />
            </div>
          </section>
        </ResizablePanel>
        {wit && <ResizableHandle label={t("shell.resize")} />}
        {wit && (
          <ResizablePanel id="wit" defaultSize={320} minSize={280} maxSize="50%">
            {!WitPanel ? (
              <WitPanelLoading />
            ) : (
              <WitPanel
                info={state.wit}
                history={wit.history}
                key={wit.n}
                // its own run and a ⌘K one do not lock it: a question sent meanwhile waits for them
                locked={locked || !!current || reloading || sending}
                busy={cmdkRun !== 0}
                kept={kept}
                review={
                  reviewing
                    ? {
                        approval: reviewing.approval,
                        summary: reviewSummary(reviewing, t),
                        // only Wit's own update_draft is in the history the follow-up runs on: a
                        // skill's proposal is not, and a ⌘K one is in a conversation of its own
                        onAdjust:
                          current?.tool === "update_draft" && current.callId !== "skill"
                            ? () => setAdjusting((v) => !v)
                            : undefined,
                        adjusting: adjusting && (
                          <AdjustInput
                            busy={deciding}
                            onSend={adjust}
                            onCancel={() => setAdjusting(false)}
                            t={t}
                          />
                        ),
                        actions: (
                          <>
                            <Button
                              size="sm"
                              disabled={deciding}
                              onClick={() => decide((id) => api.decide(id, true), true)}
                            >
                              {t("wit.compose.accept_all")}
                            </Button>
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={deciding}
                              onClick={() => decide((id) => api.decide(id, false), false)}
                            >
                              {t("wit.compose.reject_all")}
                            </Button>
                          </>
                        ),
                      }
                    : undefined
                }
                ask={handed}
                onAsked={() => setHanded(undefined)}
                resume={witResume.resume}
                onLink={(url) => api.openLink(url)}
                onCite={(id) =>
                  api.openCited(id).catch((e) => {
                    toast.error(witError(message(e), t));
                    throw e;
                  })
                }
                onCheckCited={(id) =>
                  api.checkCited(id).catch((e) => {
                    toast.error(witError(message(e), t));
                    throw e;
                  })
                }
                models={{
                  ref: modelRef,
                  list: () => api.models(),
                  pick: (r) => {
                    pick.current.model = r;
                    setModelRef(r);
                    void api.setModel(r).catch((e) => toast.error(witError(message(e), t)));
                  },
                }}
                effort={{
                  value: effort,
                  pick: (e) => {
                    pick.current.effort = e;
                    setEffort(e);
                  },
                }}
                onRunning={setPanelRunning}
                onDecide={decideTool}
                onAnswer={answerTool}
                onSearch={(q) => api.searchMail(q)}
                model={state.wit.model}
                onModels={() =>
                  void api.openModels().catch((e) => toast.error(witError(message(e), t)))
                }
                transport={wit.tr}
                t={t}
              />
            )}
          </ResizablePanel>
        )}
      </ResizablePanelGroup>
      {dragging && (
        // Shows where files go without taking the drop: the editor's own drop still reaches it.
        <div
          role="status"
          className="pointer-events-none fixed inset-2 z-50 flex items-center justify-center gap-2 rounded-xl border-2 border-primary border-dashed bg-background/85 text-primary text-sm"
        >
          <RiAttachment2 className="size-4" aria-hidden />
          {t("compose.attach.drop")}
        </div>
      )}
      <NativeToasts api={api} />
    </main>
  );
}
