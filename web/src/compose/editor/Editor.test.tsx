import { act, createEvent, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createRef } from "react";
import { SignatureEditor } from "@/signature/Signature";
import { Editor, type EditorHandle } from "./Editor";

// jsdom lacks isContentEditable, which Slate checks on every event target.
Object.defineProperty(HTMLElement.prototype, "isContentEditable", {
  configurable: true,
  get(this: HTMLElement) {
    return this.closest("[contenteditable]")?.getAttribute("contenteditable") === "true";
  },
});

const t = (k: string) => (k === "compose.body" ? "body" : k);
// Plate binds Mod to ⌘ on Apple platforms and Ctrl elsewhere (jsdom).
const mod = /Mac|iPhone|iPad/.test(navigator.userAgent) ? { metaKey: true } : { ctrlKey: true };

function setup(initial = "<p>hello world</p>", readOnly = false) {
  const onChange = vi.fn();
  const onComposing = vi.fn();
  const onFocusChange = vi.fn();
  const ref = createRef<EditorHandle>();
  const ui = (ro: boolean) => (
    <Editor
      ref={ref}
      initial={initial}
      readOnly={ro}
      placeholder="p"
      onChange={onChange}
      onComposing={onComposing}
      onFocusChange={onFocusChange}
      t={t}
    />
  );
  const { rerender, unmount } = render(ui(readOnly));
  const box = screen.getByLabelText("body");
  return {
    box,
    onChange,
    onComposing,
    onFocusChange,
    ref,
    unmount,
    setReadOnly: (ro: boolean) => rerender(ui(ro)),
  };
}

// Selects the first `len` characters after `from` in the first text node, as a user drag would.
async function select(box: HTMLElement, from: number, len: number) {
  const walker = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
  let node = walker.nextNode();
  while (node && !node.textContent?.trim()) node = walker.nextNode();
  if (!node) throw new Error("no text");
  await act(async () => {
    box.focus();
    const r = document.createRange();
    r.setStart(node, from);
    r.setEnd(node, from + len);
    const s = window.getSelection();
    s?.removeAllRanges();
    s?.addRange(r);
    document.dispatchEvent(new Event("selectionchange"));
    await new Promise((res) => setTimeout(res, 150)); // Slate throttles selectionchange
  });
}

const last = (f: ReturnType<typeof vi.fn>) => f.mock.calls.at(-1)?.[0] as string;

describe("Editor", () => {
  it("⌘B toggles bold on a selection", async () => {
    const { box, onChange } = setup();
    await select(box, 0, 5);
    fireEvent.keyDown(box, { key: "b", code: "KeyB", ...mod });
    await waitFor(() => expect(last(onChange)).toBe("<p><strong>hello</strong> world</p>"));
    fireEvent.keyDown(box, { key: "b", code: "KeyB", ...mod });
    await waitFor(() => expect(last(onChange)).toBe("<p>hello world</p>"));
  });

  it("the Format menu's commands act as the toolbar, and Link as ⌘K; the focus is told", async () => {
    const { box, onChange, onFocusChange, ref, setReadOnly } = setup();
    await select(box, 0, 5);
    expect(onFocusChange).toHaveBeenLastCalledWith(true);
    act(() => ref.current?.format("bold"));
    await waitFor(() => expect(last(onChange)).toBe("<p><strong>hello</strong> world</p>"));
    act(() => ref.current?.format("italic"));
    await waitFor(() => expect(last(onChange)).toMatch(/<em>hello<\/em>/));
    act(() => ref.current?.format("blockquote"));
    await waitFor(() => expect(last(onChange)).toMatch(/^<blockquote>/));
    act(() => ref.current?.format("link"));
    expect(await screen.findByPlaceholderText("https://")).toBeInTheDocument();
    setReadOnly(true);
    await waitFor(() => expect(screen.queryByPlaceholderText("https://")).toBeNull());
    const n = onChange.mock.calls.length;
    act(() => ref.current?.format("bold")); // read-only: nothing
    await act(async () => {});
    expect(onChange.mock.calls.length).toBe(n);
    act(() => box.blur());
    expect(onFocusChange).toHaveBeenLastCalledWith(false);
  });

  it("typing calls onChange with HTML", async () => {
    const { box, onChange } = setup("<p>hi</p>");
    await select(box, 2, 0);
    // jsdom has no native beforeinput, so Slate takes React's onBeforeInput, which React builds
    // from keypress's `which` (always 0 in jsdom, hence set by hand).
    const ev = new KeyboardEvent("keypress", {
      key: "!",
      charCode: 33,
      bubbles: true,
      cancelable: true,
    });
    Object.defineProperty(ev, "which", { value: 33 });
    act(() => {
      box.dispatchEvent(ev);
    });
    await waitFor(() => expect(last(onChange)).toBe("<p>hi!</p>"));
  });

  it("composition start and end call onComposing", () => {
    const { box, onComposing } = setup();
    fireEvent.compositionStart(box);
    expect(onComposing).toHaveBeenLastCalledWith(true);
    fireEvent.compositionEnd(box, { data: "" });
    expect(onComposing).toHaveBeenLastCalledWith(false);
  });

  it("readOnly refuses input", async () => {
    const { box, onChange } = setup("<p>hi</p>", true);
    expect(box).toHaveAttribute("contenteditable", "false");
    fireEvent.keyDown(box, { key: "b", code: "KeyB", ...mod });
    await userEvent.type(box, "x");
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "compose.bold" })).toBeDisabled();
  });

  it("⌘K during an IME composition opens nothing", async () => {
    const { box } = setup();
    await select(box, 0, 5);
    fireEvent.keyDown(box, { key: "k", code: "KeyK", isComposing: true, ...mod });
    await act(async () => {});
    expect(screen.queryByPlaceholderText("https://")).not.toBeInTheDocument();
  });

  it("the link popover applies a link to the selection and rejects ftp://", async () => {
    const user = userEvent.setup();
    const { box, onChange } = setup();
    await select(box, 0, 5);
    fireEvent.keyDown(box, { key: "k", code: "KeyK", ...mod });
    const url = await screen.findByPlaceholderText("https://");
    expect(screen.getByText("compose.link.url")).toBeInTheDocument();

    await user.type(url, "ftp://x");
    await user.click(screen.getByRole("button", { name: "compose.link.apply" }));
    expect(url).toHaveAttribute("aria-invalid", "true");
    expect(onChange.mock.calls.some(([h]) => h.includes("<a"))).toBe(false);

    await user.clear(url);
    await user.type(url, "https://x.com/");
    await user.click(screen.getByRole("button", { name: "compose.link.apply" }));
    await waitFor(() =>
      expect(last(onChange)).toBe('<p><a href="https://x.com/">hello</a> world</p>'),
    );
  });

  it("⌘K with Wit gives the selection in the plain text, not the link popover", async () => {
    const onCmdK = vi.fn();
    render(
      <Editor
        initial="<p>one</p><p>hello world</p>"
        readOnly={false}
        placeholder="p"
        onChange={() => {}}
        onComposing={() => {}}
        onCmdK={onCmdK}
        t={t}
      />,
    );
    const box = screen.getByLabelText("body");
    const walker = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode();
    while (node && node.textContent !== "hello world") node = walker.nextNode();
    await act(async () => {
      box.focus();
      const r = document.createRange();
      r.setStart(node as Node, 6);
      r.setEnd(node as Node, 11);
      window.getSelection()?.removeAllRanges();
      window.getSelection()?.addRange(r);
      document.dispatchEvent(new Event("selectionchange"));
      await new Promise((res) => setTimeout(res, 150));
    });
    fireEvent.keyDown(box, { key: "k", code: "KeyK", ...mod });
    expect(onCmdK).toHaveBeenCalledWith(
      expect.objectContaining({ text: "one\nhello world", start: 10, end: 15 }),
    );
    expect(screen.queryByPlaceholderText("https://")).toBeNull();
  });

  it.each([
    ["without a model", false],
    ["with a model", true],
  ])("⌘K on a collapsed cursor opens the link popover %s", async (_, wit) => {
    const onCmdK = vi.fn();
    render(
      <Editor
        initial="<p>hello world</p>"
        readOnly={false}
        placeholder="p"
        onChange={() => {}}
        onComposing={() => {}}
        onCmdK={wit ? onCmdK : undefined}
        t={t}
      />,
    );
    const box = screen.getByLabelText("body");
    await select(box, 3, 0);
    fireEvent.keyDown(box, { key: "k", code: "KeyK", ...mod });
    expect(await screen.findByPlaceholderText("https://")).toBeInTheDocument();
    expect(onCmdK).not.toHaveBeenCalled();
  });

  it("the link popover closes and applies nothing when the editor turns read-only", async () => {
    const { box, onChange, setReadOnly } = setup();
    await select(box, 0, 5);
    fireEvent.keyDown(box, { key: "k", code: "KeyK", ...mod });
    await screen.findByPlaceholderText("https://");
    setReadOnly(true);
    await waitFor(() => expect(screen.queryByPlaceholderText("https://")).toBeNull());
    expect(onChange.mock.calls.some(([h]) => h.includes("<a"))).toBe(false);
  });

  it("the quote toggle wraps and unwraps blocks", async () => {
    const user = userEvent.setup();
    const quote = () => user.click(screen.getByRole("button", { name: "compose.quote" }));
    const { box, onChange } = setup("<p>a</p>");
    await select(box, 0, 0);
    await quote();
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
    await quote();
    await waitFor(() => expect(last(onChange)).toBe("<p>a</p>"));
    await quote();
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
  });

  it("undo and redo follow the history: off with none, step back and forth, off read-only", async () => {
    const user = userEvent.setup();
    const button = (name: string) => screen.getByRole("button", { name });
    const { box, onChange, setReadOnly } = setup("<p>a</p>");
    expect(button("compose.undo")).toBeDisabled();
    expect(button("compose.redo")).toBeDisabled();
    await select(box, 0, 0);
    await user.click(button("compose.quote"));
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
    expect(button("compose.undo")).toBeEnabled();
    expect(button("compose.redo")).toBeDisabled();
    await user.click(button("compose.undo"));
    await waitFor(() => expect(last(onChange)).toBe("<p>a</p>"));
    expect(button("compose.undo")).toBeDisabled();
    expect(button("compose.redo")).toBeEnabled();
    await user.click(button("compose.redo"));
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
    expect(button("compose.redo")).toBeDisabled();
    setReadOnly(true);
    expect(button("compose.undo")).toBeDisabled();
  });

  it("⌘Z and ⌘⇧Z undo and redo in the editor", async () => {
    const user = userEvent.setup();
    const { box, onChange } = setup("<p>a</p>");
    await select(box, 0, 0);
    await user.click(screen.getByRole("button", { name: "compose.quote" }));
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
    // Slate's own history keys match `which` (unset by jsdom) and take Mod from navigator.platform (Ctrl here).
    const z = (shiftKey = false) => {
      const ev = createEvent.keyDown(box, { key: "z", shiftKey, ctrlKey: true });
      Object.defineProperty(ev, "which", { value: 90 });
      fireEvent(box, ev);
    };
    z();
    await waitFor(() => expect(last(onChange)).toBe("<p>a</p>"));
    z(true);
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
  });

  it("setValue is one undoable step each, not reported as an edit; undoing one is", async () => {
    const user = userEvent.setup();
    const { box, onChange, ref } = setup("<p>a</p>");
    act(() => ref.current?.setValue("<p>b</p>"));
    act(() => ref.current?.setValue("<p>c</p>"));
    await waitFor(() => expect(box).toHaveTextContent("c"));
    expect(onChange).not.toHaveBeenCalled();
    const undo = screen.getByRole("button", { name: "compose.undo" });
    await user.click(undo);
    await waitFor(() => expect(last(onChange)).toBe("<p>b</p>"));
    await user.click(undo);
    await waitFor(() => expect(last(onChange)).toBe("<p>a</p>"));
    await user.click(screen.getByRole("button", { name: "compose.redo" }));
    await waitFor(() => expect(last(onChange)).toBe("<p>b</p>"));
  });

  it("a setValue of the same body leaves the next edit reported", async () => {
    const user = userEvent.setup();
    const { box, onChange, ref } = setup("<p>a</p>");
    act(() => ref.current?.setValue("<p>a</p>"));
    await act(async () => {});
    expect(onChange).not.toHaveBeenCalled();
    await select(box, 0, 0);
    await user.click(screen.getByRole("button", { name: "compose.quote" }));
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
  });

  it("the font menus apply to the selection and show the choice", async () => {
    const user = userEvent.setup();
    const { box, onChange } = setup("<p>hello world</p>");
    await select(box, 0, 5);
    await user.click(screen.getByRole("button", { name: "compose.font_size" }));
    await user.click(await screen.findByRole("menuitem", { name: "24 pt" }));
    await waitFor(() =>
      expect(last(onChange)).toBe('<p><span style="font-size: 24pt">hello</span> world</p>'),
    );
    // jsdom drops the DOM selection when the menu refocuses the editor (a browser keeps it), and Slate's
    // throttled selectionchange reads that back on a slow run: select again, as a user's highlight would stay.
    await select(box, 0, 5);
    await user.click(screen.getByRole("button", { name: "compose.font_family" }));
    await user.click(await screen.findByRole("menuitem", { name: "Georgia" }));
    await waitFor(() =>
      expect(last(onChange)).toBe(
        '<p><span style="font-size: 24pt; font-family: Georgia, serif">hello</span> world</p>',
      ),
    );
    await user.click(screen.getByRole("button", { name: "compose.font_family" }));
    const georgia = await screen.findByRole("menuitem", { name: "Georgia" });
    expect(georgia.querySelector("svg")).not.toBeNull(); // the check
  });

  it("the quote toggle unwraps a list inside a quote, keeping the list", async () => {
    const user = userEvent.setup();
    const { box, onChange } = setup("<blockquote><ul><li><p>1</p></li></ul></blockquote>");
    await select(box, 0, 0);
    await user.click(screen.getByRole("button", { name: "compose.quote" }));
    await waitFor(() => expect(last(onChange)).toBe("<ul><li><p>1</p></li></ul>"));
  });

  it("the toolbar renders in the host's slot, still driving the editor", async () => {
    const user = userEvent.setup();
    const slot = document.createElement("div");
    document.body.append(slot);
    const onChange = vi.fn();
    render(
      <Editor
        initial="<p>a</p>"
        readOnly={false}
        placeholder="p"
        onChange={onChange}
        onComposing={() => {}}
        toolbarSlot={slot}
        t={t}
      />,
    );
    const quote = screen.getByRole("button", { name: "compose.quote" });
    expect(slot).toContainElement(quote);
    const box = screen.getByLabelText("body");
    await select(box, 0, 1);
    await user.click(quote);
    await waitFor(() => expect(last(onChange)).toBe("<blockquote><p>a</p></blockquote>"));
    slot.remove();
  });

  // ⌘K on [from, from + len) of the text node reading `text`; the popover shows while `pop`.
  async function cmdk(initial: string, text: string, from: number, len: number, onCmdK = () => {}) {
    const ui = (pop: boolean) => (
      <Editor
        initial={initial}
        readOnly={false}
        placeholder="p"
        onChange={() => {}}
        onComposing={() => {}}
        onCmdK={onCmdK}
        popover={pop ? <input aria-label="pop" /> : undefined}
        t={t}
      />
    );
    const { rerender } = render(ui(false));
    const box = screen.getByLabelText("body");
    const walker = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode();
    while (node && node.textContent !== text) node = walker.nextNode();
    await act(async () => {
      box.focus();
      const r = document.createRange();
      r.setStart(node as Node, from);
      r.setEnd(node as Node, from + len);
      window.getSelection()?.removeAllRanges();
      window.getSelection()?.addRange(r);
      document.dispatchEvent(new Event("selectionchange"));
      await new Promise((res) => setTimeout(res, 150));
    });
    fireEvent.keyDown(box, { key: "k", code: "KeyK", ...mod });
    rerender(ui(true));
    return { box, close: () => rerender(ui(false)) };
  }

  it("the ⌘K selection stays marked while its popover shows, the popover under its block", async () => {
    const { box, close } = await cmdk("<p>hello world</p><p>next</p>", "hello world", 6, 5);
    await waitFor(() => expect(box.querySelector(".bg-border")).toHaveTextContent(/^world$/));
    const pop = screen.getByRole("textbox", { name: "pop" });
    // right after the selected paragraph, before the next one, outside the editable text
    const slot = pop.closest("[contenteditable=false]") as HTMLElement;
    expect(slot.previousElementSibling).toHaveTextContent("hello world");
    expect(slot.nextElementSibling).toHaveTextContent("next");
    expect(box.querySelector("[data-held-block]")).toBeNull(); // part of a block: no block mark
    close();
    await waitFor(() => expect(box.querySelector(".bg-border")).toBeNull());
    expect(screen.queryByRole("textbox", { name: "pop" })).toBeNull();
  });

  it("a ⌘K on a whole paragraph marks the paragraph as one block", async () => {
    const { box } = await cmdk("<p>one</p><p>two words</p><p>three</p>", "two words", 0, 9);
    await waitFor(() =>
      expect(box.querySelector("[data-held-block]")).toHaveTextContent(/^two words$/),
    );
  });

  it("keys in the popover are not the editor's: ⌘K there is not another ⌘K", async () => {
    const onCmdK = vi.fn();
    await cmdk("<p>hello world</p>", "hello world", 0, 5, onCmdK);
    expect(onCmdK).toHaveBeenCalledTimes(1);
    const pop = await screen.findByRole("textbox", { name: "pop" });
    fireEvent.keyDown(pop, { key: "k", code: "KeyK", ...mod });
    expect(onCmdK).toHaveBeenCalledTimes(1);
  });

  it("insertReplacementText preserves fontSize marks and Enter does not split block", async () => {
    const { box, onChange } = setup('<p><span style="font-size: 36px;">Schullle</span></p>');
    await select(box, 8, 0);

    const ev = new InputEvent("beforeinput", {
      inputType: "insertReplacementText",
      data: "Schule",
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      box.dispatchEvent(ev);
    });

    await waitFor(() => {
      const html = last(onChange);
      expect(html).toContain("Schule");
      expect(html).toContain("font-size: 36px");
      expect(html).not.toContain("Schullle");
    });

    // An Enter key right after accepting autocorrect should be suppressed
    fireEvent.keyDown(box, { key: "Enter", code: "Enter" });
    const htmlAfterEnter = last(onChange);
    expect(htmlAfterEnter).toBe('<p><span style="font-size: 36px">Schule</span></p>');
  });

  // Without target ranges (jsdom has none), the replacement takes the selection, or the word before the caret.
  const replace = (box: HTMLElement, data: string) =>
    act(() => {
      box.dispatchEvent(
        new InputEvent("beforeinput", {
          inputType: "insertReplacementText",
          data,
          bubbles: true,
          cancelable: true,
        }),
      );
    });

  it("insertReplacementText replaces a whole selection", async () => {
    const { box, onChange } = setup("<p>foo bar</p>");
    await select(box, 0, 7);
    replace(box, "baz");
    await waitFor(() => expect(last(onChange)).toBe("<p>baz</p>"));
  });

  it("insertReplacementText after a space keeps the space", async () => {
    const { box, onChange } = setup("<p>wrd </p>");
    await select(box, 4, 0);
    replace(box, "word");
    await waitFor(() => expect(last(onChange)).toBe("<p>word </p>"));
  });

  // #816: a replacement meant for another word must not eat the word before the caret.
  it("insertReplacementText without a range leaves an unrelated word alone", async () => {
    const { box, onChange } = setup("<p>ciao dall'Agenzia di Matteo </p>");
    await select(box, 28, 0);
    replace(box, "dall\u2019Agenzia");
    await new Promise((res) => setTimeout(res, 50));
    expect(last(onChange) ?? "").not.toContain("di dall\u2019Agenzia");
    expect(box.textContent).toBe("ciao dall'Agenzia di Matteo ");
  });

  // A smart quote has no letters: it must not replace the word before the caret ("i'" became "’").
  it("insertReplacementText without a range ignores a punctuation-only replacement", async () => {
    const { box, onChange } = setup("<p>hello i'</p>");
    await select(box, 8, 0);
    replace(box, "\u2019");
    await new Promise((res) => setTimeout(res, 50));
    expect(last(onChange) ?? "").not.toContain("\u2019");
    expect(box.textContent).toBe("hello i'");
  });

  it("lets Enter through after ignoring a smart quote", async () => {
    const { box } = setup("<p>i'</p>");
    await select(box, 2, 0);
    const enter = createEvent.keyDown(box, { key: "Enter", code: "Enter" });
    replace(box, "’");
    fireEvent(box, enter);
    expect(enter.defaultPrevented).toBe(false);
  });

  it("ignores a rangeless word correction when the source is only punctuation", async () => {
    const { box } = setup("<p>!</p>");
    await select(box, 1, 0);
    replace(box, "a");
    await act(async () => {});
    expect(box.textContent).toBe("!");
  });

  it("insertReplacementText without a range still applies a correction of the last word", async () => {
    for (const [initial, data, want] of [
      ["<p>teh </p>", "the", "<p>the </p>"],
      ["<p>ciao dall'Agenzia </p>", "dall\u2019Agenzia", "<p>ciao dall\u2019Agenzia </p>"],
      ["<p>perche </p>", "perch\u00e9", "<p>perch\u00e9 </p>"],
    ] as const) {
      const { box, onChange, unmount } = setup(initial);
      const len = box.textContent?.length ?? 0;
      await select(box, len, 0);
      replace(box, data);
      await waitFor(() => expect(last(onChange)).toBe(want));
      unmount();
    }
  });
});

describe("draft images", () => {
  const cid = `img-${"a".repeat(32)}@godwit`;
  const url = "data:image/png;base64,iVBORw0KGgo=";

  it("shows a loaded cid: image from images, and keeps it as cid: in the HTML", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditorHandle>();
    render(
      <Editor
        ref={ref}
        initial={`<p>see</p><img src="cid:${cid}">`}
        readOnly={false}
        placeholder="p"
        onChange={onChange}
        onComposing={() => {}}
        t={t}
        images={{ [cid]: url }}
      />,
    );
    const box = screen.getByLabelText("body");
    expect(box.querySelector("img")?.getAttribute("src")).toBe(url);
    act(() => ref.current?.insertImages([cid.replace("a", "b")]));
    await waitFor(() => expect(onChange).toHaveBeenCalled());
    const html = onChange.mock.lastCall?.[0] as string;
    expect(html).toContain(`<img src="cid:${cid}">`);
    expect(html).toContain(`<img src="cid:${cid.replace("a", "b")}"><p><br></p>`);
    expect(html).not.toContain("data:");
  });

  it.each([false, true])(
    "cuts and pastes a draft image (with surrounding text: %s)",
    async (mixed) => {
      const onChange = vi.fn();
      const image = `<img src="cid:${cid}">`;
      const initial = `<p>left</p>${image}<p><strong>right</strong></p>`;
      const ui = (images: Record<string, string>) => (
        <Editor
          initial={initial}
          readOnly={false}
          placeholder="p"
          onChange={onChange}
          onComposing={() => {}}
          t={t}
          images={images}
        />
      );
      const { rerender } = render(ui({}));
      rerender(ui({ [cid]: url })); // the image was added after the editor mounted
      const box = screen.getByLabelText("body");
      const texts = box.querySelectorAll("[data-slate-string]");
      const spacer = box.querySelector("[data-slate-void] [data-slate-zero-width]")
        ?.firstChild as Node;
      await act(async () => {
        box.focus();
        const r = document.createRange();
        r.setStart(mixed ? (texts[0].firstChild as Node) : spacer, mixed ? 2 : 0);
        r.setEnd(mixed ? (texts[1].firstChild as Node) : spacer, mixed ? 2 : 0);
        window.getSelection()?.removeAllRanges();
        window.getSelection()?.addRange(r);
        document.dispatchEvent(new Event("selectionchange"));
        await new Promise((res) => setTimeout(res, 150));
      });
      const values = new Map<string, string>();
      const clipboardData = {
        files: [],
        get types() {
          return [...values.keys()];
        },
        getData: (type: string) => values.get(type) ?? "",
        setData: (type: string, value: string) => values.set(type, value),
      };
      fireEvent.cut(box, { clipboardData });
      await waitFor(() => expect(box.querySelector("img")).toBeNull());
      await select(box, 1, mixed ? 1 : 0);
      fireEvent.paste(box, { clipboardData });
      const want = mixed
        ? `<p>lft</p>${image}<p><strong>right</strong></p>`
        : `<p>l</p>${image}<p>eft</p><p><strong>right</strong></p>`;
      await waitFor(() => expect(last(onChange)).toBe(want));
    },
  );

  it("drops clipboard images in the signature editor while retaining formatted text", async () => {
    const onChange = vi.fn();
    render(
      <SignatureEditor initial="<p>sig</p>" onChange={onChange} pickImage={async () => ""} t={t} />,
    );
    const box = screen.getByLabelText("settings.account.signature.label");
    await select(box, 3, 0);
    const fragment = [
      { type: "p", children: [{ text: "!", bold: true }] },
      ...[url, `cid:${cid}`].map((url) => ({ type: "img", url, children: [{ text: "" }] })),
    ];
    const format = "application/x-slate-fragment";
    fireEvent.paste(box, {
      clipboardData: {
        files: [],
        types: [format],
        getData: (key: string) =>
          key === format ? btoa(encodeURIComponent(JSON.stringify(fragment))) : "",
      },
    });
    await waitFor(() => expect(last(onChange)).toBe("<p>sig<strong>!</strong></p>"));
  });

  it("pastes a spreadsheet as editable cells rather than its clipboard preview image", async () => {
    const onChange = vi.fn();
    const onImageFiles = vi.fn();
    render(
      <Editor
        initial="<p>beforeafter</p>"
        readOnly={false}
        placeholder="p"
        onChange={onChange}
        onComposing={() => {}}
        t={t}
        onImageFiles={onImageFiles}
      />,
    );
    const box = screen.getByLabelText("body");
    await select(box, 6, 0);
    const html = '<table><tr><th colspan="2">Header</th></tr><tr><td>A</td><td>B</td></tr></table>';
    fireEvent.paste(box, {
      clipboardData: {
        files: [new File(["preview"], "sheet.png", { type: "image/png" })],
        types: ["text/html", "Files"],
        getData: (type: string) => (type === "text/html" ? html : ""),
      },
    });
    await waitFor(() => expect(box.querySelectorAll("table tr")).toHaveLength(2));
    expect(box.querySelector("th")).toHaveAttribute("colspan", "2");
    expect(box.querySelectorAll("td [data-slate-string]")).toHaveLength(2);
    expect(onImageFiles).not.toHaveBeenCalled();
    expect(last(onChange)).toMatch(/^<p>before<\/p><table .*<\/table><p>after<\/p>$/);
  });

  it("adds a trailing paragraph and moves the caret outside a table replacing a selected paragraph", async () => {
    const { box, onChange } = setup("<p>replace me</p>");
    await select(box, 0, "replace me".length);
    const html = "<table><tr><td>A</td><td>B</td></tr></table>";
    fireEvent.paste(box, {
      clipboardData: {
        files: [],
        types: ["text/html"],
        getData: (type: string) => (type === "text/html" ? html : ""),
      },
    });
    await waitFor(() =>
      expect(last(onChange)).toMatch(/^<p><br><\/p><table .*<\/table><p><br><\/p>$/),
    );
    const sel = window.getSelection();
    expect(sel?.anchorNode?.parentElement?.closest("table")).toBeNull();
    const ev = new KeyboardEvent("keypress", {
      key: "!",
      charCode: 33,
      bubbles: true,
      cancelable: true,
    });
    Object.defineProperty(ev, "which", { value: 33 });
    act(() => {
      box.dispatchEvent(ev);
    });
    await waitFor(() =>
      expect(last(onChange)).toMatch(/^<p><br><\/p><table .*<\/table><p>!<\/p>$/),
    );
  });

  it("moves the caret outside a table pasted when the anchor block becomes the table", async () => {
    const { box, onChange } = setup("<p>first</p><p>second</p>");
    const texts = box.querySelectorAll("[data-slate-string]");
    await act(async () => {
      box.focus();
      const s = window.getSelection();
      s?.removeAllRanges();
      // Reversed selection puts anchor on the second paragraph, which becomes the table.
      s?.setBaseAndExtent(
        texts[1].firstChild as Node,
        "second".length,
        texts[0].firstChild as Node,
        0,
      );
      document.dispatchEvent(new Event("selectionchange"));
      await new Promise((res) => setTimeout(res, 150));
    });
    fireEvent.paste(box, {
      clipboardData: {
        files: [],
        types: ["text/html"],
        getData: (type: string) =>
          type === "text/html" ? "<table><tr><td>A</td><td>B</td></tr></table>" : "",
      },
    });
    await waitFor(() =>
      expect(last(onChange)).toMatch(/^<p><br><\/p><table .*<\/table><p><br><\/p>$/),
    );
    const sel = window.getSelection();
    expect(sel?.anchorNode?.parentElement?.closest("table")).toBeNull();
    const ev = new KeyboardEvent("keypress", {
      key: "!",
      charCode: 33,
      bubbles: true,
      cancelable: true,
    });
    Object.defineProperty(ev, "which", { value: 33 });
    act(() => {
      box.dispatchEvent(ev);
    });
    await waitFor(() =>
      expect(last(onChange)).toMatch(/^<p><br><\/p><table .*<\/table><p>!<\/p>$/),
    );
  });

  it("hands pasted image files to onImageFiles, not text that carries a picture", () => {
    const onImageFiles = vi.fn();
    render(
      <Editor
        initial="<p>x</p>"
        readOnly={false}
        placeholder="p"
        onChange={() => {}}
        onComposing={() => {}}
        t={t}
        onImageFiles={onImageFiles}
      />,
    );
    const box = screen.getByLabelText("body");
    const png = new File([new Uint8Array([0x89, 0x50])], "shot.png", { type: "image/png" });
    const clip = (text: string) => ({
      files: [png],
      getData: (k: string) => (k === "text/plain" ? text : ""),
      types: ["Files"],
    });
    fireEvent.paste(box, { clipboardData: clip("from Word") });
    expect(onImageFiles).not.toHaveBeenCalled();
    fireEvent.paste(box, { clipboardData: clip("") });
    expect(onImageFiles).toHaveBeenCalledWith([png]);
  });
});
