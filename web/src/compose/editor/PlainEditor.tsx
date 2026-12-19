import {
  type ReactNode,
  type Ref,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import type { T } from "@/shared/i18n";
import type { EditorHandle } from "./Editor";
import { plainHTML, plainText } from "./plain";

/** fitHeight makes the text area as tall as its text, which it then never scrolls itself. */
function fitHeight(el: HTMLTextAreaElement | null) {
  if (!el) return;
  el.style.height = "auto";
  el.style.height = `${el.scrollHeight}px`;
}

/**
 * A plain draft's body: a text area in a fixed-width font, loaded from `initial` (plainHTML's form,
 * read at mount only) and reporting every change as plainHTML. No formats: its toolbar is the
 * `attach` slot only, rendered into `toolbarSlot` as Editor's is. It grows with its text; the
 * page's wrapper scrolls.
 */
export function PlainEditor(props: {
  initial: string;
  readOnly: boolean;
  placeholder: string;
  onChange(html: string): void;
  t: T;
  attach?: ReactNode;
  toolbarSlot?: HTMLElement | null;
  ref?: Ref<EditorHandle>;
}) {
  const { readOnly, placeholder, onChange, t, attach, toolbarSlot, ref } = props;
  const [text, setText] = useState(() => plainText(props.initial));
  const area = useRef<HTMLTextAreaElement>(null);
  // No images or formats in a plain body: images go as files (the core attaches an inline one as a
  // file), and the Format menu never acts here (no onFocusChange, so native keeps it off).
  useImperativeHandle(
    ref,
    () => ({
      setValue: (html) => setText(plainText(html)),
      insertImages: () => {},
      format: () => {},
    }),
    [],
  );
  // biome-ignore lint/correctness/useExhaustiveDependencies: the height follows the text
  useLayoutEffect(() => fitHeight(area.current), [text]);
  // The lines also wrap anew when the width changes (the window resized, the Wit panel opened) or
  // the font loads late. The area hides its own overflow, so a height left from before would clip
  // the end of the text, and the wheel would have nothing to scroll: only the caret's keys reached it.
  useLayoutEffect(() => {
    const el = area.current;
    if (!el) return;
    let width = el.clientWidth;
    const ro = new ResizeObserver(() => {
      if (el.clientWidth === width) return; // fitHeight's own height change
      width = el.clientWidth;
      fitHeight(el);
    });
    ro.observe(el);
    let live = true;
    document.fonts?.ready.then(() => live && fitHeight(el));
    return () => {
      live = false;
      ro.disconnect();
    };
  }, []);
  const toolbar = <div className="-ml-1.5 flex flex-wrap items-center gap-0.5">{attach}</div>;
  return (
    <div className="flex flex-col">
      {toolbarSlot ? createPortal(toolbar, toolbarSlot) : toolbar}
      <textarea
        ref={area}
        aria-label={t("compose.body")}
        value={text}
        readOnly={readOnly}
        placeholder={placeholder}
        rows={8}
        spellCheck
        className="min-h-60 w-full resize-none overflow-hidden bg-transparent font-mono text-sm leading-[1.6] outline-none placeholder:text-muted-foreground"
        onChange={(e) => {
          if (readOnly) return;
          setText(e.target.value);
          onChange(plainHTML(e.target.value));
        }}
      />
    </div>
  );
}
