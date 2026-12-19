import { isMyGo } from "mygo-runtime";
import { isHotkey, RangeApi, type TRange } from "platejs";
import { createPlatePlugin, Plate, PlateContent, usePlateEditor } from "platejs/react";
import {
  createContext,
  type ReactNode,
  type Ref,
  useCallback,
  useContext,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import type { T } from "@/shared/i18n";
import { deserialize, fromHTML, offsetOf, toHTML, toText } from "./html";
import { DraftImages, plugins, SafePastePlugin } from "./plugins";
import { runFormat, Toolbar } from "./Toolbar";

/** A ⌘K on a selection: the body's plain text (toText) and the selection's [start, end) in it. */
export type CmdKSelection = {
  text: string;
  start: number;
  end: number;
};

// ⌘K's block while its popover shows: the top-level block the selection ends in, whether ⌘K took
// all of it, and the popover's slot.
type Held = { block: number; whole: boolean; slot(el: HTMLDivElement | null): void };
const HeldContext = createContext<Held | null>(null);

/** ⌘K's block: marked as one when ⌘K took all of it; the popover's slot right after it, in the text's flow. */
const HeldBlockPlugin = createPlatePlugin({
  key: "heldBlock",
  render: {
    aboveNodes: ({ path }) => {
      const h = useContext(HeldContext); // aboveNodes may run hooks (Plate's contract)
      if (!h || path.length !== 1 || path[0] !== h.block) return;
      return ({ children }) => (
        <>
          {h.whole ? (
            <div data-held-block className="rounded-sm bg-border ring-4 ring-border">
              {children}
            </div>
          ) : (
            children
          )}
          <div contentEditable={false} ref={h.slot} />
        </>
      );
    },
  },
});

// Letters and digits only, lowercase, without accents or marks: "dall'Agenzia" and
// "dall’Agenzia" fold to the same string.
const fold = (s: string) =>
  s
    .normalize("NFD")
    .replace(/[^\p{L}\p{N}]/gu, "")
    .toLowerCase();

/** Whether `text` reads as a correction of `word` (a typo, an accent, an apostrophe, a capital). */
function resembles(word: string, text: string): boolean {
  const a = [...fold(word)];
  const b = [...fold(text)];
  if (a.length === 0 || b.length === 0) return false;
  // Levenshtein distance, one row at a time.
  let row = Array.from({ length: b.length + 1 }, (_, j) => j);
  for (let i = 1; i <= a.length; i++) {
    const next = [i];
    for (let j = 1; j <= b.length; j++) {
      next[j] = Math.min(row[j] + 1, next[j - 1] + 1, row[j - 1] + (a[i - 1] === b[j - 1] ? 0 : 1));
    }
    row = next;
  }
  return row[b.length] <= Math.max(2, Math.floor(Math.max(a.length, b.length) / 3));
}

/**
 * The page's hold on a mounted editor: `setValue` replaces the body as one undoable step, unreported;
 * `insertImages` puts the draft's images (by Content-ID) at the selection, or at the end.
 */
export type EditorHandle = {
  setValue(html: string): void;
  insertImages(cids: string[]): void;
  /** Runs a Format menu command: a toolbar format, or `link` as ⌘K. */
  format(key: string): void;
};

// The image files of a paste or drop, the ones the page may put in the body (Go sniffs them again).
const imageFiles = (d: DataTransfer | null) =>
  [...(d?.files ?? [])].filter((f) => /^image\/(png|jpeg|gif|webp)$/.test(f.type));

/**
 * The compose body: a Plate editor over the native page's formats, loaded from `initial` (read at
 * mount only) and reporting every content change as HTML. The toolbar, ending in the `attach`
 * slot, renders into `toolbarSlot` (the page's bottom bar; still in the editor's Plate context), else
 * above it. IME compositions are reported so saving can wait for them. ⌘K on a selection goes
 * to `onCmdK` when set (Wit), else opens the link popover. While a `popover` is given (⌘K's), it
 * shows right under the block the selection ends in, and the selection ⌘K took stays marked. The
 * draft's images show from `images` (cid → data: URL); image files pasted (without text) or dropped
 * go to `onImageFiles`, which adds them and calls `insertImages`.
 */
export function Editor(props: {
  initial: string;
  readOnly: boolean;
  placeholder: string;
  onChange(html: string): void;
  onComposing(on: boolean): void;
  t: T;
  attach?: ReactNode;
  onCmdK?(s: CmdKSelection): void;
  toolbarSlot?: HTMLElement | null;
  popover?: ReactNode;
  ref?: Ref<EditorHandle>;
  images?: Record<string, string>;
  onImageFiles?(files: File[]): void;
  /** Told whether the body has the focus (the Format menu acts only then). */
  onFocusChange?(on: boolean): void;
}) {
  const { initial, readOnly, placeholder, onChange, onComposing, t, attach, onCmdK } = props;
  const { toolbarSlot, popover, ref, images, onImageFiles, onFocusChange } = props;
  const held = !!popover;
  const editor = usePlateEditor({
    plugins: [...plugins, HeldBlockPlugin],
    value: (e) => fromHTML(e, initial, true),
  });
  useLayoutEffect(() => {
    editor.setOption(SafePastePlugin, "images", images ?? {});
  }, [editor, images]);
  // The body setValue made, the page's own and no edit. Slate reports changes a microtask later, so the
  // next report is matched against it, never assumed to be it.
  const set = useRef<string | null>(null);
  const cmdKRef = useRef(() => {}); // ⌘K's handler (cmdK), for the Format menu's Link
  const readOnlyRef = useRef(readOnly);
  useImperativeHandle(
    ref,
    () => ({
      setValue(html) {
        editor.tf.withNewBatch(() => editor.tf.setValue(deserialize(editor, html, true)));
        set.current = toHTML(editor.children);
      },
      insertImages(cids) {
        if (cids.length === 0) return;
        const nodes = cids.map((c) => ({ type: "img", url: `cid:${c}`, children: [{ text: "" }] }));
        editor.tf.insertNodes(nodes, { select: true });
        // A line after an image that ends the body, to type on.
        if (editor.children.at(-1)?.type === "img") {
          editor.tf.insertNodes(
            { type: "p", children: [{ text: "" }] },
            { at: [editor.children.length], select: true },
          );
        }
      },
      format(key) {
        if (key === "link") cmdKRef.current();
        else if (!readOnlyRef.current) runFormat(editor, key);
      },
    }),
    [editor],
  );
  const [linkOpen, setLinkOpen] = useState(false);
  const taken = useRef<TRange | null>(null); // the selection ⌘K took
  const [mark, setMark] = useState({ block: -1, whole: false });
  const [slot, setSlot] = useState<HTMLDivElement | null>(null);
  // A decoration on the editor root: Slate hands its intersection to every text below.
  const decorate = useCallback(
    ({ entry: [, path] }: { entry: [unknown, number[]] }) =>
      held && taken.current && path.length === 0 ? [{ ...taken.current, held: true }] : [],
    [held],
  );
  const toolbar = (
    <Toolbar t={t} linkOpen={linkOpen} onLinkOpenChange={setLinkOpen} attach={attach} />
  );

  // ⌘K, from the key or the Format menu's Link: Wit's rewrite of a non-empty selection when offered,
  // anything else the link popover.
  const cmdK = () => {
    if (readOnly) return;
    if (!onCmdK || !editor.selection || !editor.api.isExpanded()) return setLinkOpen(true);
    taken.current = editor.selection;
    const [a, b] = RangeApi.edges(editor.selection);
    const top = b.path[0];
    setMark({
      block: top,
      whole: a.path[0] === top && editor.api.isStart(a, [top]) && editor.api.isEnd(b, [top]),
    });
    const v = editor.children;
    onCmdK({ text: toText(v), start: offsetOf(v, a), end: offsetOf(v, b) });
  };
  cmdKRef.current = cmdK;
  readOnlyRef.current = readOnly;

  const editableRef = useRef<HTMLDivElement | null>(null);
  const lastReplacementTime = useRef(0);

  const handleReplacementText = useCallback(
    (inputEvent: InputEvent) => {
      if (inputEvent.inputType !== "insertReplacementText") return false;
      const text = inputEvent.data || inputEvent.dataTransfer?.getData("text/plain");
      if (!text) return false;

      inputEvent.preventDefault();
      if ("stopImmediatePropagation" in inputEvent) {
        inputEvent.stopImmediatePropagation();
      }
      if (readOnly) return true;

      let targetRange: TRange | null = null;
      const ranges = inputEvent.getTargetRanges?.();
      if (ranges && ranges.length > 0) {
        try {
          const sr = ranges[0];
          const domRange = document.createRange();
          domRange.setStart(sr.startContainer, sr.startOffset);
          domRange.setEnd(sr.endContainer, sr.endOffset);
          targetRange = editor.api.toSlateRange(domRange);
        } catch {}
      }
      if (!targetRange || RangeApi.isCollapsed(targetRange)) {
        const sel = editor.selection;
        if (sel && !RangeApi.isCollapsed(sel)) {
          targetRange = sel;
        } else if (sel) {
          // The word before the caret, without the space typed after it.
          const head = sel.anchor;
          const before = editor.api.before(head, { unit: "word" }) ?? editor.api.start(head.path);
          const word = editor.api.string({ anchor: before, focus: head });
          const trail = word.length - word.trimEnd().length;
          const end = trail ? (editor.api.before(head, { distance: trail }) ?? head) : head;
          // Only a correction of that word may replace it: anything else would delete text
          // the replacement was never meant for (#816). Dropping it loses nothing.
          targetRange = resembles(word.trimEnd(), text) ? { anchor: before, focus: end } : null;
        }
      }
      if (targetRange) {
        const [start] = RangeApi.edges(targetRange);
        const [leaf] = editor.api.leaf(start) ?? [];
        let marks: Record<string, unknown> = {};
        if (leaf) {
          for (const [k, v] of Object.entries(leaf)) {
            if (k !== "text") marks[k] = v;
          }
        }
        const activeMarks = editor.api.marks();
        if (activeMarks) {
          marks = { ...marks, ...activeMarks };
        }
        editor.tf.select(targetRange);
        editor.tf.delete();
        for (const [k, v] of Object.entries(marks)) {
          editor.tf.addMark(k, v);
        }
        editor.tf.insertText(text);
        lastReplacementTime.current = Date.now();
      }
      return true;
    },
    [editor, readOnly],
  );

  useEffect(() => {
    const el = editableRef.current;
    if (!el) return;
    const onBeforeInput = (e: Event) => {
      handleReplacementText(e as InputEvent);
    };
    el.addEventListener("beforeinput", onBeforeInput, { capture: true });
    return () => {
      el.removeEventListener("beforeinput", onBeforeInput, { capture: true });
    };
  }, [handleReplacementText]);

  return (
    <DraftImages.Provider value={images ?? {}}>
      <HeldContext.Provider value={held ? { ...mark, slot: setSlot } : null}>
        <Plate
          editor={editor}
          readOnly={readOnly}
          onValueChange={({ value }) => {
            const html = toHTML(value);
            const own = html === set.current;
            set.current = null;
            if (!own) onChange(html);
          }}
        >
          <div className="flex flex-col">
            {toolbarSlot ? createPortal(toolbar, toolbarSlot) : toolbar}
            {/* No overflow on the editable itself: WebKit (WKWebView) stops repainting a contenteditable
            that is also a scroll container — typed text appeared only after a relayout. The page's
            wrapper around the fields and the body scrolls instead. */}
            <PlateContent
              ref={editableRef}
              aria-label={t("compose.body")}
              placeholder={placeholder}
              decorate={decorate}
              onPaste={(e) => {
                // A copied text (from Word, say) may carry a picture of itself: text wins.
                const files = imageFiles(e.clipboardData);
                if (readOnly || !onImageFiles || !files.length) return;
                if (
                  e.clipboardData.getData("text/plain") ||
                  /<table\b/i.test(e.clipboardData.getData("text/html"))
                )
                  return;
                e.preventDefault();
                onImageFiles(files);
              }}
              onDrop={(e) => {
                // In Godwit's window the file manager's drops come by path (the page's useFileDrop).
                const files = isMyGo() ? [] : imageFiles(e.dataTransfer);
                if (readOnly || !onImageFiles || !files.length) return;
                e.preventDefault();
                const at = editor.api.findEventRange(e);
                if (at) editor.tf.select(at);
                onImageFiles(files);
              }}
              onCompositionStart={() => onComposing(true)}
              onCompositionEnd={() => onComposing(false)}
              onKeyDown={(e) => {
                if (
                  e.key === "Enter" &&
                  !e.shiftKey &&
                  !e.nativeEvent.isComposing &&
                  Date.now() - lastReplacementTime.current < 250
                ) {
                  lastReplacementTime.current = 0; // swallow the one Enter that accepted it, no more
                  e.preventDefault();
                  e.stopPropagation();
                  return;
                }
                if (
                  e.key === "Enter" &&
                  e.shiftKey &&
                  !e.nativeEvent.isComposing &&
                  e.target === e.currentTarget
                ) {
                  e.preventDefault();
                  if (readOnly) return;
                  editor.tf.insertText("\n");
                  return;
                }
                // ⌘K on a selection: Wit's rewrite when offered, else the link popover. Not from
                // inside the popover, which sits in the editable's DOM.
                if (
                  e.target !== e.currentTarget ||
                  e.nativeEvent.isComposing ||
                  !isHotkey("mod+k", { byKey: true }, e.nativeEvent)
                )
                  return;
                e.preventDefault();
                cmdK();
              }}
              onFocus={(e) => {
                if (e.target === e.currentTarget) onFocusChange?.(true);
              }}
              onBlur={(e) => {
                if (e.target === e.currentTarget) onFocusChange?.(false);
              }}
              className="text-sm leading-[1.75] outline-none [&>*+*]:mt-3 [&_a]:text-primary [&_a]:underline [&_blockquote]:border-l-2 [&_blockquote]:pl-3 [&_blockquote]:text-muted-foreground [&_ol]:list-decimal [&_ol]:pl-6 [&_ul]:list-disc [&_ul]:pl-6"
            />
          </div>
          {popover && slot && createPortal(popover, slot)}
        </Plate>
      </HeldContext.Provider>
    </DraftImages.Provider>
  );
}
