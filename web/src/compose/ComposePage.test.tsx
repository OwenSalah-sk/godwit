import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StrictMode } from "react";
import { ComposePage } from "./ComposePage";

const h = vi.hoisted(() => ({
  closing: undefined as undefined | ((gen: number) => void),
  theme: undefined as undefined | ((t: unknown) => void),
  draftChanged: undefined as undefined | (() => void),
  format: undefined as undefined | ((key: string) => void),
  formatted: [] as string[],
}));
vi.mock("@/mygo", () => ({
  ComposePage: {
    load: vi.fn(),
    save: vi.fn(),
    closed: vi.fn(),
    latest: vi.fn(),
    setAccount: vi.fn(),
    setSignature: vi.fn(),
    setOpenPGP: vi.fn(),
    openPGPMissing: vi.fn(),
    setFrom: vi.fn(),
    setAlias: vi.fn(),
    confirmFrom: vi.fn(),
    aliasOptions: vi.fn(),
    newAlias: vi.fn(),
    setFormat: vi.fn(),
    addAttachments: vi.fn(),
    addImage: vi.fn(),
    attachDropped: vi.fn(),
    removeAttachment: vi.fn(),
    openAttachment: vi.fn(),
    send: vi.fn(),
    popupMenu: vi.fn(),
    sendLater: vi.fn(),
    setModel: vi.fn(),
    titleBar: vi.fn(),
    toast: vi.fn(),
    editing: vi.fn(),
  },
  events: {
    closing: {
      on: (f: (gen: number) => void) => {
        h.closing = f;
        return () => {};
      },
    },
    theme: {
      on: (f: (t: unknown) => void) => {
        h.theme = f;
        return () => {};
      },
    },
    draftChanged: {
      on: (f: () => void) => {
        h.draftChanged = f;
        return () => {};
      },
    },
    format: {
      on: (f: (key: string) => void) => {
        h.format = f;
        return () => {};
      },
    },
  },
}));
// Plate has its own tests; here the body is a textarea that, like Plate, reads `initial` at mount
// and takes no input while read-only.
vi.mock("./editor/Editor", async () => {
  const { useImperativeHandle, useRef, useState } = await import("react");
  return {
    Editor(p: {
      initial: string;
      readOnly: boolean;
      onChange(html: string): void;
      t(k: string): string;
      attach?: React.ReactNode;
      ref?: React.Ref<{
        setValue(html: string): void;
        insertImages(cids: string[]): void;
        format(key: string): void;
      }>;
      onFocusChange?(on: boolean): void;
    }) {
      const [v, setV] = useState(p.initial);
      const now = useRef(v);
      now.current = v;
      const on = useRef(p.onChange);
      on.current = p.onChange;
      useImperativeHandle(
        p.ref,
        () => ({
          setValue: setV,
          insertImages(cids: string[]) {
            const next = now.current + cids.map((c) => `<img src="cid:${c}">`).join("");
            setV(next);
            on.current(next);
          },
          format(key: string) {
            h.formatted.push(key);
          },
        }),
        [],
      );
      return (
        <div>
          {p.attach}
          <textarea
            aria-label={p.t("compose.body")}
            value={v}
            readOnly={p.readOnly}
            onChange={(e) => {
              if (p.readOnly) return;
              setV(e.target.value);
              p.onChange(e.target.value);
            }}
            onFocus={() => p.onFocusChange?.(true)}
            onBlur={() => p.onFocusChange?.(false)}
          />
        </div>
      );
    },
  };
});

import { ComposePage as api, type ComposeState as ComposeStateT } from "@/mygo";
import { installFake } from "@/preview/fake";

const theme = { mode: "light", light: {}, dark: {}, fontSize: 14, bodyFontSize: 14 };
const state = {
  draftId: 1,
  accounts: [
    { id: 1, email: "me@x.com", identities: [{ id: 5, name: "Acme", email: "contact@x.com" }] },
    { id: 2, email: "work@x.com", identities: [] },
  ],
  signatures: [],
  from: 1,
  identity: 0,
  to: ["a@x.com"],
  cc: [],
  bcc: [],
  replyTo: "",
  subject: "你好",
  body: "正文",
  quote: "> 原文",
  signatureHtml: "<p>-- me</p>",
  attachments: [],
  images: {},
  revision: 7,
  updatedAt: new Date(2026, 9, 10, 9, 5).getTime(),
  openpgp: { available: false, sign: false, encrypt: "off" },
  scheduledFor: 0,
  theme,
  locale: "zh-Hans",
  fromProgram: false,
  format: "html",
  wit: { enabled: false, translateOnly: false, skills: [], languages: [], chips: [], model: "" },
};
const noWarnings = { sent: false, conflict: false, warnings: [], digest: "", blocked: null };

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(api.load).mockResolvedValue(state);
  vi.mocked(api.save).mockResolvedValue({ revision: 8, conflict: false });
  vi.mocked(api.confirmFrom).mockImplementation(async (revision) => ({
    revision,
    conflict: false,
  }));
  vi.mocked(api.closed).mockResolvedValue();
  vi.mocked(api.send).mockResolvedValue({ ...noWarnings, sent: true });
  for (const f of [api.titleBar, api.toast, api.editing]) vi.mocked(f).mockResolvedValue();
  h.formatted = [];
});

const body = () => screen.findByRole("textbox", { name: "正文" });

/** Picks a sending account through the menu the From pill opens. */
async function pickAccount(email: string) {
  vi.mocked(api.popupMenu).mockImplementationOnce(
    async (entries) => entries.find((e) => e.label === email)?.id ?? "",
  );
  await userEvent.click(screen.getByRole("button", { name: "发件账户" }));
}

test("shows the sanitized quoted HTML and embedded images in an isolated preview", async () => {
  const quoteHtml = '<p style="color:red">Receipt</p><img src="data:image/png;base64,AAAA">';
  vi.mocked(api.load).mockResolvedValue({ ...state, quoteHtml });
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "显示引用的原邮件（助手只读）" }));
  const preview = screen.getByTitle("显示引用的原邮件（助手只读）");
  expect(preview.tagName).toBe("IFRAME");
  expect(preview).toHaveAttribute("sandbox", "");
  expect(preview.getAttribute("srcdoc")).toContain(quoteHtml);
  expect(preview.getAttribute("srcdoc")).toContain(
    "default-src 'none'; img-src data:; style-src 'unsafe-inline'",
  );
  expect(document.querySelector('img[src^="data:"]')).toBeNull();
});

test("the quote preview follows the page's appearance", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, quoteHtml: "<p>Receipt</p>" });
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "显示引用的原邮件（助手只读）" }));
  const preview = screen.getByTitle("显示引用的原邮件（助手只读）");
  expect(preview.getAttribute("srcdoc")).toContain("color-scheme:light");
  act(() => h.theme?.({ ...theme, mode: "dark", dark: { "--foreground": "oklch(0.985 0 0)" } }));
  await waitFor(() =>
    expect(preview.getAttribute("srcdoc")).toContain(
      "color-scheme:dark;color:oklch(0.985 0 0);background:transparent",
    ),
  );
  expect(preview.style.colorScheme).toBe("dark");
});

test("a dark page shows a quote with its own colours on a light canvas", async () => {
  vi.mocked(api.load).mockResolvedValue({
    ...state,
    quoteHtml: '<table style="background:#ffffff"><tr><td><p>Total</p></td></tr></table>',
  });
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "显示引用的原邮件（助手只读）" }));
  const preview = screen.getByTitle("显示引用的原邮件（助手只读）");
  act(() => h.theme?.({ ...theme, mode: "dark", dark: { "--foreground": "oklch(0.985 0 0)" } }));
  await waitFor(() =>
    expect(preview.getAttribute("srcdoc")).toContain(
      "color-scheme:light;color:#000;background:#fff",
    ),
  );
  expect(preview.style.colorScheme).toBe("light");
});

test("the Format menu acts on the body, which tells native when it has the focus", async () => {
  render(<ComposePage />);
  const b = await body();
  act(() => b.focus());
  expect(api.editing).toHaveBeenLastCalledWith(true);
  act(() => h.format?.("bold"));
  act(() => h.format?.("link"));
  expect(h.formatted).toEqual(["bold", "link"]);
  act(() => screen.getByRole("textbox", { name: "主题" }).focus());
  expect(api.editing).toHaveBeenLastCalledWith(false);
});

test("loads the draft", async () => {
  render(<ComposePage />);
  expect(await body()).toHaveValue("正文");
  expect(screen.getByRole("textbox", { name: "主题" })).toHaveValue("你好");
  expect(screen.getByRole("button", { name: "移除 a@x.com" })).toBeInTheDocument();
  expect(screen.getByText("-- me")).toBeInTheDocument();
  expect(screen.queryByText("> 原文")).not.toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "显示引用的原邮件（助手只读）" }));
  expect(screen.getByText("> 原文")).toBeInTheDocument();
  expect(api.titleBar).toHaveBeenLastCalledWith("你好", expect.any(String)); // native's title bar names the window
});

test("a program's draft asks for a check before sending (ADR 0043)", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, fromProgram: true });
  render(<ComposePage />);
  await body();
  expect(screen.getByText("来自程序的草稿")).toBeInTheDocument();
  expect(
    screen.getByText(
      "这封草稿由程序（AI 工具、脚本、插件或 Wit）写入或修改过。发送前请核对收件人和内容。",
    ),
  ).toBeInTheDocument();
});

test("the user's own draft has no program notice", async () => {
  render(<ComposePage />);
  await body();
  expect(screen.queryByText("来自程序的草稿")).not.toBeInTheDocument();
});

test("the editor is a card on the window's material, under native's title bar", async () => {
  render(<ComposePage />);
  const section = (await body()).closest("section");
  const main = screen.getByRole("main");
  expect(main).toHaveClass("bg-window");
  expect(section).toHaveClass("overflow-hidden", "rounded-xl", "border-[0.5px]", "bg-background");
  // in a resizable panel of the row inset on the material; the grip is the 8 px gap
  expect(section?.closest("[data-group]")).toHaveClass("px-2", "pb-2");
});

test("flushes on closing", async () => {
  render(<ComposePage />);
  await userEvent.type(await body(), "!");
  await act(async () => h.closing?.(3));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ body: "正文!" }));
  expect(api.closed).toHaveBeenCalledWith(3, true);
});

test("closed(gen, false) when the save fails or conflicts", async () => {
  vi.mocked(api.save).mockRejectedValueOnce(new Error("x"));
  render(<ComposePage />);
  await userEvent.type(await body(), "!");
  await act(async () => h.closing?.(4));
  expect(api.closed).toHaveBeenLastCalledWith(4, false);

  vi.mocked(api.save).mockResolvedValue({ revision: 7, conflict: true });
  await userEvent.type(await body(), "!");
  await act(async () => h.closing?.(5));
  expect(api.closed).toHaveBeenLastCalledWith(5, false);
});

test("a second closing answers with its own gen", async () => {
  let release!: (r: { revision: number; conflict: boolean }) => void;
  vi.mocked(api.save).mockImplementationOnce(() => new Promise((r) => (release = r)));
  render(<ComposePage />);
  await userEvent.type(await body(), "!");
  await act(async () => {
    h.closing?.(1);
    h.closing?.(2);
  });
  await act(async () => release({ revision: 8, conflict: false }));
  expect(api.closed).toHaveBeenCalledWith(1, true);
  expect(api.closed).toHaveBeenCalledWith(2, true);
});

test("after a saved=false answer the fields take input again", async () => {
  vi.mocked(api.save).mockRejectedValueOnce(new Error("x"));
  render(<ComposePage />);
  const el = await body();
  await userEvent.type(el, "!");
  await act(async () => h.closing?.(4));
  expect(api.closed).toHaveBeenLastCalledWith(4, false);
  await userEvent.type(el, "?");
  expect(el).toHaveValue("正文!?");
});

test("a composition in progress at closing is committed, then flushed", async () => {
  render(<ComposePage />);
  const el = await body();
  el.focus();
  act(() => {
    el.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
  });
  fireEvent.change(el, { target: { value: "正文ni" } });
  let done!: Promise<void>;
  act(() => {
    done = h.closing?.(5) as unknown as Promise<void>;
  });
  await act(async () => {}); // closing waits for the composition
  expect(api.closed).not.toHaveBeenCalled();
  act(() => {
    // WebKit's order: compositionend, then the committed text's input
    el.dispatchEvent(new CompositionEvent("compositionend", { bubbles: true }));
    fireEvent.change(el, { target: { value: "正文你" } });
  });
  await act(() => done);
  expect(api.save).toHaveBeenLastCalledWith(expect.objectContaining({ body: "正文你" }));
  expect(api.closed).toHaveBeenCalledWith(5, true);
});

test("an edit as soon as the body shows reaches the saver", async () => {
  // A slow first render: React yields between the commit that shows the body and its passive
  // effects, and a timer task (here the poll) runs in between.
  let now = performance.now();
  const clock = vi.spyOn(performance, "now").mockImplementation(() => (now += 10));
  render(<ComposePage />);
  const el = await new Promise<HTMLElement>(function poll(done) {
    const found = screen.queryByRole("textbox", { name: "正文" });
    if (found) done(found);
    else setTimeout(() => poll(done), 0);
  });
  clock.mockRestore();
  fireEvent.change(el, { target: { value: "正文!" } });
  await act(async () => h.closing?.(3));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ body: "正文!" }));
  expect(api.closed).toHaveBeenCalledWith(3, true);
});

test("a compositionend fired synchronously by the blur still flushes and answers", async () => {
  render(<ComposePage />);
  const el = await body();
  el.focus();
  act(() => {
    el.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
  });
  fireEvent.change(el, { target: { value: "正文你" } });
  el.blur = () => el.dispatchEvent(new CompositionEvent("compositionend", { bubbles: true }));
  await act(async () => h.closing?.(7));
  expect(api.save).toHaveBeenLastCalledWith(expect.objectContaining({ body: "正文你" }));
  expect(api.closed).toHaveBeenCalledWith(7, true);
});

// An address being composed when the settling starts: its final input lands, then it is committed.
const composeAddress = async () => {
  render(<ComposePage />);
  await body();
  const to = screen.getByRole("combobox", { name: "收件人" });
  to.focus();
  act(() => {
    to.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
  });
  fireEvent.change(to, { target: { value: "ni@example.com" } });
  return () =>
    act(() => {
      // WebKit's order: compositionend, then the committed text's input
      to.dispatchEvent(new CompositionEvent("compositionend", { bubbles: true }));
      fireEvent.change(to, { target: { value: "你@example.com" } });
    });
};

test("an address composition in progress at closing saves the final address", async () => {
  const end = await composeAddress();
  let done!: Promise<void>;
  act(() => {
    done = h.closing?.(5) as unknown as Promise<void>;
  });
  await act(async () => {});
  expect(api.closed).not.toHaveBeenCalled();
  end();
  await act(() => done);
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ to: ["a@x.com", "你@example.com"] }),
  );
  expect(api.closed).toHaveBeenCalledWith(5, true);
});

test("an address composition in progress at send sends the final address", async () => {
  const end = await composeAddress();
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await act(async () => {});
  expect(api.send).not.toHaveBeenCalled();
  end();
  await waitFor(() => expect(api.send).toHaveBeenCalled());
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ to: ["a@x.com", "你@example.com"] }),
  );
});

describe("autosave", () => {
  beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }));
  // Base UI shares one rAF scheduler across tests: a frame left queued on the fake clock would
  // block every later menu from opening, so run it before restoring real timers.
  afterEach(() => {
    cleanup(); // a dialog left open (the conflict's) closes on this clock, not the real one
    act(() => vi.runOnlyPendingTimers());
    vi.useRealTimers();
  });
  const setup = () => userEvent.setup({ advanceTimers: vi.advanceTimersByTime });

  test("shows conflict", async () => {
    vi.mocked(api.save).mockResolvedValue({ revision: 7, conflict: true });
    const u = setup();
    render(<ComposePage />);
    await u.type(await body(), "!");
    await act(() => vi.advanceTimersByTimeAsync(1000));
    expect(screen.getByRole("alertdialog")).toHaveTextContent("草稿在别处被修改");
  });

  test("first save carries the loaded revision, later ones the previous result's", async () => {
    const u = setup();
    render(<ComposePage />);
    await u.type(await body(), "!");
    await act(() => vi.advanceTimersByTimeAsync(1000));
    await u.type(screen.getByRole("textbox", { name: "正文" }), "?");
    await act(() => vi.advanceTimersByTimeAsync(1000));
    expect(vi.mocked(api.save).mock.calls.map((c) => c[0].revision)).toEqual([7, 8]);
    expect(api.titleBar).toHaveBeenLastCalledWith(
      "你好",
      expect.stringMatching(/^草稿已保存 · \d\d:\d\d$/),
    );
  });

  test("input after a saved closing answer is rejected until the window outlives it 2 s", async () => {
    const u = setup();
    render(<ComposePage />);
    const el = await body();
    await u.type(el, "!");
    await act(async () => h.closing?.(3));
    expect(api.closed).toHaveBeenCalledWith(3, true);
    await u.type(el, "?");
    fireEvent.change(el, { target: { value: "x" } });
    expect(el).toHaveValue("正文!");
    await act(() => vi.advanceTimersByTimeAsync(5000));
    expect(api.save).toHaveBeenCalledTimes(1);
    await u.type(el, "?");
    expect(el).toHaveValue("正文!?");
  });

  test("a composition still open after 1 s: not saved, answered unsaved, editable and focused again", async () => {
    const u = setup();
    render(<ComposePage />);
    const el = await body();
    await u.click(el);
    act(() => {
      el.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
    });
    fireEvent.change(el, { target: { value: "正文ni" } });
    let done!: Promise<void>;
    act(() => {
      done = h.closing?.(6) as unknown as Promise<void>;
    });
    await act(() => vi.advanceTimersByTimeAsync(1000));
    await act(() => done);
    expect(api.save).not.toHaveBeenCalled();
    expect(api.closed).toHaveBeenCalledWith(6, false);
    expect(el).toHaveFocus();
    fireEvent.change(el, { target: { value: "正文你" } });
    expect(el).toHaveValue("正文你");
  });

  test("an address composition still open after 1 s: answered unsaved, its text kept pending", async () => {
    await composeAddress(); // never ended
    let done!: Promise<void>;
    act(() => {
      done = h.closing?.(6) as unknown as Promise<void>;
    });
    await act(() => vi.advanceTimersByTimeAsync(1000));
    await act(() => done);
    expect(api.save).not.toHaveBeenCalled();
    expect(api.closed).toHaveBeenCalledWith(6, false);
    expect(screen.getByRole("combobox", { name: "收件人" })).toHaveValue("ni@example.com");
    expect(screen.queryByRole("button", { name: "移除 ni@example.com" })).not.toBeInTheDocument();
  });

  test("IME: no save until compositionend", async () => {
    const u = setup();
    render(<ComposePage />);
    const el = await body();
    await u.click(el);
    el.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
    await u.keyboard("x");
    await act(() => vi.advanceTimersByTimeAsync(5000));
    expect(api.save).not.toHaveBeenCalled();
    el.dispatchEvent(new CompositionEvent("compositionend", { bubbles: true }));
    await act(() => vi.advanceTimersByTimeAsync(1000));
    expect(api.save).toHaveBeenCalledTimes(1);
  });
});

test("only the latest load applies", async () => {
  const rs: Array<(s: typeof state) => void> = [];
  vi.mocked(api.load).mockImplementation(() => new Promise((r) => rs.push(r)));
  render(
    <StrictMode>
      <ComposePage />
    </StrictMode>,
  );
  expect(rs).toHaveLength(2);
  await act(async () => rs[1]({ ...state, body: "新", revision: 20 }));
  await act(async () => rs[0]({ ...state, body: "旧", revision: 10 }));
  const el = await body();
  expect(el).toHaveValue("新");
  await userEvent.type(el, "!");
  await act(async () => h.closing?.(1));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ body: "新!", revision: 20 }));
});

test("an untouched draft reads as saved; unmount disposes the saver", async () => {
  const { unmount } = render(<ComposePage />);
  await body();
  // the stored draft's time, in native's title bar
  expect(api.titleBar).toHaveBeenLastCalledWith("你好", "草稿已保存 · 09:05");
  vi.useFakeTimers();
  fireEvent.change(screen.getByRole("textbox", { name: "正文" }), { target: { value: "x" } });
  unmount();
  await vi.advanceTimersByTimeAsync(5000);
  vi.useRealTimers();
  expect(api.save).not.toHaveBeenCalled();
});

test("unmount during a failing flush still answers closed(gen, false)", async () => {
  let fail!: (e: Error) => void;
  vi.mocked(api.save).mockImplementationOnce(() => new Promise((_, rej) => (fail = rej)));
  const { unmount } = render(<ComposePage />);
  await userEvent.type(await body(), "!");
  await act(async () => {
    h.closing?.(9);
  });
  unmount();
  await act(async () => fail(new Error("x")));
  expect(api.closed).toHaveBeenCalledWith(9, false);
});

test("a failing closed answer thaws the page", async () => {
  vi.mocked(api.closed).mockRejectedValueOnce(new Error("x"));
  render(<ComposePage />);
  const el = await body();
  await userEvent.type(el, "!");
  await act(async () => h.closing?.(3));
  expect(api.closed).toHaveBeenCalledWith(3, true);
  await userEvent.type(el, "?");
  expect(el).toHaveValue("正文!?");
});

const order = (f: ReturnType<typeof vi.fn>) => f.mock.invocationCallOrder[0];

test("an empty subject titles the window 新邮件", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, subject: "" });
  render(<ComposePage />);
  await body();
  expect(api.titleBar).toHaveBeenLastCalledWith("新邮件", expect.any(String));
});

test("send flushes first and freezes", async () => {
  let sent!: (r: typeof noWarnings) => void;
  vi.mocked(api.send).mockImplementation(() => new Promise((r) => (sent = r)));
  render(<ComposePage />);
  const el = await body();
  fireEvent.change(el, { target: { value: "正文!" } });
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ body: "正文!", revision: 7 }));
  expect(api.send).toHaveBeenCalledWith(8, "", 0);
  expect(order(vi.mocked(api.save))).toBeLessThan(order(vi.mocked(api.send)));
  // typing while it sends is refused, and says so
  await userEvent.type(el, "y");
  expect(el).toHaveValue("正文!");
  await waitFor(() => expect(api.toast).toHaveBeenCalledWith("", "正在发送，暂时不能修改草稿"));
  fireEvent.change(screen.getByRole("textbox", { name: "主题" }), { target: { value: "x" } });
  expect(screen.getByRole("textbox", { name: "主题" })).toHaveValue("你好");
  expect(api.toast).toHaveBeenCalledTimes(1); // once per lock
  expect(el).toHaveAttribute("readonly");
  expect(screen.getByRole("textbox", { name: "主题" })).toHaveAttribute("readonly");
  expect(screen.getByRole("button", { name: "发件账户" })).toBeDisabled();
  await act(async () => sent({ ...noWarnings, sent: true }));
  expect(screen.getByRole("textbox", { name: "主题" })).toHaveAttribute("readonly");
  // sent: Go closes the window, the form stays frozen
  expect(el).toHaveAttribute("readonly");
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
});

test("send aborts on failed save", async () => {
  vi.mocked(api.save).mockRejectedValueOnce(new Error("x"));
  render(<ComposePage />);
  const el = await body();
  fireEvent.change(el, { target: { value: "正文!" } });
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  expect(api.save).toHaveBeenCalled();
  expect(api.send).not.toHaveBeenCalled();
  await userEvent.type(el, "?");
  expect(el).toHaveValue("正文!?");
  await waitFor(() => expect(api.titleBar).toHaveBeenLastCalledWith("你好", "未保存"));
});

test("clicking 发送 commits a typed address", async () => {
  render(<ComposePage />);
  await body();
  fireEvent.change(screen.getByRole("combobox", { name: "收件人" }), {
    target: { value: "x@y.z" },
  });
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.send).toHaveBeenCalledWith(8, "", 0));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ to: ["a@x.com", "x@y.z"] }));
});

test("cmd-enter commits pending address", async () => {
  render(<ComposePage />);
  const el = await body();
  fireEvent.change(screen.getByRole("combobox", { name: "收件人" }), {
    target: { value: "x@y.z" },
  });
  await act(async () => {
    fireEvent.keyDown(el, { key: "Enter", metaKey: true });
  });
  await waitFor(() => expect(api.send).toHaveBeenCalledWith(8, "", 0));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ to: ["a@x.com", "x@y.z"] }));
});

test("有原定时间的草稿点发送，确认警告后仍然立即发送", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, scheduledFor: Date.now() + 3_600_000 });
  const w = { plugin: "p", message: "没有附件" };
  vi.mocked(api.send).mockResolvedValueOnce({ ...noWarnings, warnings: [w], digest: "d" });
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  expect(api.send).toHaveBeenCalledWith(7, "", 0);
  expect(screen.getByText("发送前检查：没有附件")).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "仍然发送" }));
  expect(api.send).toHaveBeenLastCalledWith(7, "d", 0);
});

test("按原定时间发送经过发送前检查，确认警告后仍使用同一时间", async () => {
  const at = Date.now() + 3_600_000;
  vi.mocked(api.load).mockResolvedValue({ ...state, scheduledFor: at });
  const w = { plugin: "p", message: "没有附件" };
  vi.mocked(api.send).mockResolvedValueOnce({ ...noWarnings, warnings: [w], digest: "d" });
  render(<ComposePage />);
  await body();
  expect(api.send).not.toHaveBeenCalled();
  vi.mocked(api.popupMenu).mockImplementationOnce(
    async (entries) => entries.find((e) => e.label.startsWith("按原定时间发送"))?.id ?? "",
  );
  await userEvent.click(screen.getByRole("button", { name: "发送选项" }));
  expect(api.send).toHaveBeenCalledWith(7, "", at);
  await userEvent.click(screen.getByRole("button", { name: "仍然发送" }));
  expect(api.send).toHaveBeenLastCalledWith(7, "d", at);
});

test("send now from the menu after a warned send later sends now, not at its time", async () => {
  const w = { plugin: "p", message: "没有附件" };
  vi.mocked(api.send).mockResolvedValueOnce({ ...noWarnings, warnings: [w], digest: "d" });
  render(<ComposePage />);
  await body();
  vi.mocked(api.popupMenu).mockImplementationOnce(
    async (entries) => entries.find((e) => e.label.startsWith("明天"))?.id ?? "",
  );
  await userEvent.click(screen.getByRole("button", { name: "发送选项" }));
  expect(screen.getByRole("button", { name: "仍然发送" })).toBeInTheDocument();
  vi.mocked(api.popupMenu).mockImplementationOnce(async () => "now"); // 立即发送
  await userEvent.click(screen.getByRole("button", { name: "发送选项" }));
  expect(api.send).toHaveBeenLastCalledWith(7, "", 0);
});

test("send later…: native's dialog picks the time, the draft is sent at it", async () => {
  const at = Date.now() + 86_400_000;
  vi.mocked(api.popupMenu).mockImplementationOnce(async () => "later");
  vi.mocked(api.sendLater).mockResolvedValueOnce(at);
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "发送选项" }));
  expect(api.sendLater).toHaveBeenCalledTimes(1);
  expect(api.send).toHaveBeenCalledExactlyOnceWith(7, "", at);
});
test("an edit clears the warnings", async () => {
  const w = { plugin: "p", message: "没有附件" };
  vi.mocked(api.send).mockResolvedValueOnce({ ...noWarnings, warnings: [w], digest: "d" });
  render(<ComposePage />);
  const el = await body();
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  expect(screen.getByText("发送前检查：没有附件")).toBeInTheDocument();
  await userEvent.type(el, "!");
  expect(screen.queryByText("发送前检查：没有附件")).not.toBeInTheDocument();
});

test("account switch keeps body", async () => {
  vi.mocked(api.setFrom).mockResolvedValue({
    revision: 9,
    attachments: [],
    conflict: false,
    signatureHtml: '<p>-- work</p><img src="data:image/png;base64,AAAA">',
    updatedAt: new Date(2026, 9, 10, 11, 42).getTime(),
    replyTo: "",
    cc: [],
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  render(<ComposePage />);
  const el = await body();
  fireEvent.change(el, { target: { value: "正文!" } });
  await pickAccount("work@x.com");
  await waitFor(() => expect(api.setFrom).toHaveBeenCalledWith(2, 0, 8));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ body: "正文!" }));
  expect(order(vi.mocked(api.save))).toBeLessThan(order(vi.mocked(api.setFrom)));
  const sig = (await screen.findByText("-- work")).closest('[data-slot="signature-preview"]');
  expect(sig?.querySelector("img")?.getAttribute("src")).toBe("data:image/png;base64,AAAA");
  expect(el).toHaveValue("正文!");
  await waitFor(() => expect(api.titleBar).toHaveBeenLastCalledWith("你好", "草稿已保存 · 11:42"));
});

const shop = { id: 41, email: "shop@sl.example", name: "Shop", lastSent: 1000 };
const shopLabel = `Shop <${shop.email}>`;
const withShop = {
  ...state,
  accounts: [state.accounts[0], { ...state.accounts[1], aliases: [shop] }],
};
const asShop = {
  revision: 8,
  attachments: [],
  conflict: false,
  fromAddress: shop.email,
  signatureHtml: "<p>Work signature</p>",
  openpgp: { available: false, sign: false, encrypt: "off" },
  updatedAt: state.updatedAt,
  replyTo: "",
  cc: ["manual@x.com"],
};
const sendButton = () => screen.getByRole("button", { name: "发送" });
const optionsButton = () => screen.getByRole("button", { name: "发送选项" });
const keepAddress = () => screen.getByRole("button", { name: "继续使用原地址" });

test("a cancelled alias creation cannot replace a later failed choice", async () => {
  vi.mocked(api.load).mockResolvedValue({
    ...withShop,
    accounts: [{ ...withShop.accounts[0], simpleLogin: true }, withShop.accounts[1]],
  });
  vi.mocked(api.aliasOptions).mockResolvedValue({ canCreate: false, suffixes: [] });
  let created!: (alias: typeof shop) => void;
  vi.mocked(api.newAlias).mockImplementationOnce(
    () => new Promise((resolve) => (created = resolve)),
  );
  vi.mocked(api.setAlias)
    .mockRejectedValueOnce(new Error("error.simplelogin_off"))
    .mockResolvedValue({ ...asShop, fromAddress: "cancelled@sl.example" });
  render(<ComposePage />);
  const editor = await body();
  await pickAccount("新建 SimpleLogin 别名…");
  await userEvent.click(await screen.findByRole("button", { name: "创建" }));
  expect(api.newAlias).toHaveBeenCalledOnce();
  await userEvent.click(screen.getByRole("button", { name: "取消" }));
  await pickAccount(shopLabel);
  expect(await screen.findByRole("alert")).toHaveTextContent("me@x.com");
  await act(async () => created({ ...shop, id: 99, email: "cancelled@sl.example" }));
  expect(api.setAlias).toHaveBeenCalledExactlyOnceWith(2, shop.id, 7);
  expect(sendButton()).toBeDisabled();
  fireEvent.keyDown(editor, { key: "Enter", metaKey: true });
  expect(api.send).not.toHaveBeenCalled();
});

test("the menu confirms the identity address actually returned by the server", async () => {
  vi.mocked(api.load).mockResolvedValue(withShop);
  vi.mocked(api.setFrom).mockResolvedValue({ ...asShop, fromAddress: "updated@x.com" });
  vi.mocked(api.setAlias).mockRejectedValueOnce(new Error("error.simplelogin_off"));
  render(<ComposePage />);
  await body();
  await pickAccount("Acme <contact@x.com>");
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("updated@x.com");
  await pickAccount(shopLabel);
  expect(await screen.findByRole("alert")).toHaveTextContent("updated@x.com");
  await pickAccount("Acme <contact@x.com>");
  expect(api.confirmFrom).not.toHaveBeenCalled();
  expect(sendButton()).toBeDisabled();
  await pickAccount("Acme <updated@x.com>");
  expect(api.confirmFrom).toHaveBeenCalledExactlyOnceWith(8, "updated@x.com");
  expect(sendButton()).toBeEnabled();
});

test("a failed save on retry replaces the previous sender error", async () => {
  vi.mocked(api.load).mockResolvedValue(withShop);
  vi.mocked(api.setAlias).mockRejectedValueOnce(new Error("error.simplelogin_off"));
  vi.mocked(api.save).mockRejectedValueOnce(new Error("disk full"));
  render(<ComposePage />);
  const editor = await body();
  await pickAccount(shopLabel);
  expect(await screen.findByRole("alert")).toHaveTextContent("尚未设置 SimpleLogin");
  await userEvent.type(editor, "!");
  await pickAccount(shopLabel);
  expect(screen.getByRole("alert")).toHaveTextContent("未保存");
  expect(screen.getByRole("alert")).not.toHaveTextContent("尚未设置 SimpleLogin");
  expect(api.setAlias).toHaveBeenCalledOnce();
  expect(editor).toHaveValue("正文!");
  expect(sendButton()).toBeDisabled();
});

test("a failed alias switch keeps the sender and edits, then requires a separate send", async () => {
  vi.mocked(api.load).mockResolvedValue(withShop);
  vi.mocked(api.setAlias).mockRejectedValue(new Error("error.simplelogin_off"));
  vi.mocked(api.save).mockImplementation(async (edit) => ({
    conflict: false,
    revision: edit.revision + 1,
  }));
  render(<ComposePage />);
  const editor = await body();
  await userEvent.type(editor, "!");
  await pickAccount(shopLabel);
  const notice = await screen.findByRole("alert");
  expect(api.setAlias).toHaveBeenCalledExactlyOnceWith(2, shop.id, 8);
  expect(api.setFrom).not.toHaveBeenCalled();
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ body: "正文!", revision: 7 }));
  expect(notice).toHaveTextContent("me@x.com");
  expect(notice).toHaveTextContent("尚未设置 SimpleLogin");
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("me@x.com");
  expect(screen.getByText("-- me")).toBeInTheDocument();
  expect(sendButton()).toBeDisabled();
  expect(optionsButton()).toBeDisabled();
  await userEvent.type(editor, "?");
  expect(editor).toHaveValue("正文!?");
  expect(notice).toBeInTheDocument();
  await userEvent.click(sendButton());
  await userEvent.click(optionsButton());
  fireEvent.keyDown(editor, { key: "Enter", metaKey: true });
  fireEvent.keyDown(editor, { key: "Enter", ctrlKey: true });
  await userEvent.click(keepAddress());
  expect(api.popupMenu).toHaveBeenCalledTimes(1);
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ body: "正文!?", revision: 8 }),
  );
  expect(api.confirmFrom).toHaveBeenCalledExactlyOnceWith(9, "me@x.com");
  expect(api.send).not.toHaveBeenCalled();
  expect(notice).not.toBeInTheDocument();
  expect(optionsButton()).toBeEnabled();
  await userEvent.click(sendButton());
  expect(api.send).toHaveBeenCalledExactlyOnceWith(9, "", 0);
});

test("a successful alias retry adopts the stored headers, signature and one revision", async () => {
  vi.mocked(api.load).mockResolvedValue({
    ...withShop,
    identity: 5,
    cc: ["contact@x.com", "manual@x.com"],
    replyTo: "team@x.com",
  });
  vi.mocked(api.setAlias)
    .mockRejectedValueOnce(new Error("error.simplelogin_mailbox"))
    .mockResolvedValueOnce(asShop);
  render(<ComposePage />);
  const editor = await body();
  await pickAccount(shopLabel);
  expect(await screen.findByRole("alert")).toHaveTextContent("contact@x.com");
  expect(sendButton()).toBeDisabled();
  await pickAccount(shopLabel);
  expect(api.setAlias).toHaveBeenLastCalledWith(2, shop.id, 7);
  expect(api.setFrom).not.toHaveBeenCalled();
  expect(api.confirmFrom).not.toHaveBeenCalled();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent(shop.email);
  expect(screen.getByText("Work signature")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "移除 team@x.com" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "移除 contact@x.com" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "移除 manual@x.com" })).toBeInTheDocument();
  expect(api.save).not.toHaveBeenCalled();
  expect(sendButton()).toBeEnabled();
  expect(api.send).not.toHaveBeenCalled();
  await userEvent.type(editor, "!");
  await userEvent.click(sendButton());
  expect(api.save).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({ body: "正文!", cc: ["manual@x.com"], replyTo: "", revision: 8 }),
  );
});

test("a sender failure invalidates open send menus and a previous plugin override", async () => {
  vi.mocked(api.send).mockResolvedValueOnce({
    ...noWarnings,
    warnings: [{ plugin: "plugin", message: "check" }],
    digest: "approval",
  });
  vi.mocked(api.setFrom).mockRejectedValueOnce(new Error("error.identity_not_found"));
  let choose!: (id: string) => void;
  vi.mocked(api.popupMenu).mockImplementationOnce(
    () => new Promise((resolve) => (choose = resolve)),
  );
  render(<ComposePage />);
  await body();
  await userEvent.click(sendButton());
  expect(screen.getByRole("button", { name: "仍然发送" })).toBeEnabled();
  await userEvent.click(optionsButton());
  await pickAccount("Acme <contact@x.com>");
  expect(await screen.findByRole("alert")).toHaveTextContent("这个地址不属于该账户");
  expect(screen.queryByRole("button", { name: "仍然发送" })).not.toBeInTheDocument();
  expect(sendButton()).toBeDisabled();
  await pickAccount("me@x.com");
  expect(api.confirmFrom).toHaveBeenCalledExactlyOnceWith(7, "me@x.com");
  await act(async () => choose("preset:0"));
  expect(api.send).toHaveBeenCalledTimes(1);
  await userEvent.click(sendButton());
  expect(api.send).toHaveBeenLastCalledWith(7, "", 0);
});

test("a late send-later dialog and shortcuts cannot send through an alias failure", async () => {
  vi.mocked(api.load).mockResolvedValue(withShop);
  let fail!: (err: Error) => void;
  vi.mocked(api.setAlias).mockImplementationOnce(() => new Promise((_, reject) => (fail = reject)));
  vi.mocked(api.popupMenu).mockResolvedValueOnce("later");
  let schedule!: (at: number) => void;
  vi.mocked(api.sendLater).mockImplementationOnce(() => new Promise((done) => (schedule = done)));
  render(<ComposePage />);
  const editor = await body();
  await userEvent.click(optionsButton());
  await pickAccount(shopLabel);
  expect(sendButton()).toBeDisabled();
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("me@x.com");
  fireEvent.keyDown(editor, { key: "Enter", metaKey: true });
  await act(async () => fail(new Error("error.simplelogin_alias_not_found")));
  await act(async () => schedule(Date.now() + 86_400_000));
  expect(await screen.findByRole("alert")).toHaveTextContent("这个 SimpleLogin 别名");
  expect(api.send).not.toHaveBeenCalled();
  expect(sendButton()).toBeDisabled();
  expect(editor).not.toHaveAttribute("readonly");
});

test("a failed flush before switching keeps input and still requires confirmation", async () => {
  vi.mocked(api.load).mockResolvedValue(withShop);
  vi.mocked(api.save).mockRejectedValueOnce(new Error("disk"));
  render(<ComposePage />);
  const editor = await body();
  await userEvent.type(editor, "!");
  await pickAccount(shopLabel);
  expect(await screen.findByRole("alert")).toHaveTextContent("未保存");
  expect(api.setAlias).not.toHaveBeenCalled();
  expect(sendButton()).toBeDisabled();
  await userEvent.type(editor, "?");
  await userEvent.click(keepAddress());
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ body: "正文!?", revision: 7 }),
  );
  expect(api.confirmFrom).toHaveBeenCalledExactlyOnceWith(8, "me@x.com");
  expect(api.send).not.toHaveBeenCalled();
});

test("a draft reload keeps the sender check even after a program edits the body", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, fromError: "error.simplelogin_off" });
  vi.mocked(api.latest).mockResolvedValue({
    ...state,
    revision: 9,
    fromProgram: true,
    body: "updated externally",
  });
  render(<ComposePage />);
  const editor = await body();
  expect(sendButton()).toBeDisabled();
  await act(async () => h.draftChanged?.());
  await waitFor(() => expect(editor).toHaveValue("updated externally"));
  expect(keepAddress()).toBeEnabled();
  expect(sendButton()).toBeDisabled();
  expect(optionsButton()).toBeDisabled();
  fireEvent.keyDown(editor, { key: "Enter", metaKey: true });
  await userEvent.click(keepAddress());
  expect(api.confirmFrom).toHaveBeenCalledExactlyOnceWith(9, "me@x.com");
  expect(api.send).not.toHaveBeenCalled();
  expect(sendButton()).toBeEnabled();
});

test("a conflict during confirmation requires checking the newly loaded sender", async () => {
  vi.mocked(api.load).mockResolvedValue(withShop);
  vi.mocked(api.setAlias).mockRejectedValueOnce(new Error("error.simplelogin_off"));
  vi.mocked(api.confirmFrom).mockResolvedValueOnce({ conflict: true, revision: 0 });
  vi.mocked(api.latest).mockResolvedValue({
    ...state,
    from: 2,
    fromAddress: "unlisted@sl.example",
    alias: -1,
    revision: 12,
    body: "最新",
  });
  render(<ComposePage />);
  await body();
  await pickAccount(shopLabel);
  await userEvent.click(keepAddress());
  expect(await screen.findByRole("alertdialog")).toHaveTextContent("草稿在别处被修改");
  await userEvent.click(screen.getByRole("button", { name: "使用最新版本" }));
  expect(await body()).toHaveValue("最新");
  expect(screen.getByRole("alert")).toHaveTextContent("unlisted@sl.example");
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("unlisted@sl.example");
  expect(sendButton()).toBeDisabled();
  await userEvent.click(screen.getByRole("button", { name: "确认" }));
  expect(api.confirmFrom).toHaveBeenLastCalledWith(12, "unlisted@sl.example");
  expect(api.send).not.toHaveBeenCalled();
  expect(sendButton()).toBeEnabled();
});

test("removing a confirmed identity before send requires a new address confirmation", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...withShop, identity: 5 });
  vi.mocked(api.setAlias).mockRejectedValueOnce(new Error("error.simplelogin_off"));
  vi.mocked(api.send).mockResolvedValueOnce({
    ...noWarnings,
    conflict: true,
    fromError: "error.stale_draft",
  });
  vi.mocked(api.latest).mockResolvedValue({
    ...state,
    accounts: [{ ...state.accounts[0], identities: [] }, state.accounts[1]],
    fromAddress: "me@x.com",
    fromError: "error.stale_draft",
  });
  render(<ComposePage />);
  await body();
  await pickAccount(shopLabel);
  await userEvent.click(keepAddress());
  expect(api.confirmFrom).toHaveBeenCalledExactlyOnceWith(7, "contact@x.com");
  await userEvent.click(sendButton());
  expect(await screen.findByRole("alertdialog")).toHaveTextContent("草稿在别处被修改");
  await userEvent.click(screen.getByRole("button", { name: "使用最新版本" }));
  expect(screen.getByRole("alert")).toHaveTextContent("me@x.com");
  expect(sendButton()).toBeDisabled();
  expect(optionsButton()).toBeDisabled();
  fireEvent.keyDown(await body(), { key: "Enter", metaKey: true });
  await userEvent.click(screen.getByRole("button", { name: "确认" }));
  expect(api.confirmFrom).toHaveBeenLastCalledWith(7, "me@x.com");
  expect(api.send).toHaveBeenCalledTimes(1);
  expect(sendButton()).toBeEnabled();
});

test("picking a signature saves the body first and shows the new one", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, signatures: [{ id: 5, name: "Work" }] });
  vi.mocked(api.setSignature).mockResolvedValue({
    revision: 9,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- work sig</p>",
    updatedAt: new Date(2026, 9, 10, 11, 42).getTime(),
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  render(<ComposePage />);
  const el = await body();
  fireEvent.change(el, { target: { value: "正文!" } });
  vi.mocked(api.popupMenu).mockImplementationOnce(
    async (entries) => entries.find((e) => e.label === "Work")?.id ?? "",
  );
  await userEvent.click(screen.getByRole("button", { name: "要使用的签名" }));
  await waitFor(() => expect(api.setSignature).toHaveBeenCalledWith(5, 8));
  expect(order(vi.mocked(api.save))).toBeLessThan(order(vi.mocked(api.setSignature)));
  expect(await screen.findByText("-- work sig")).toBeInTheDocument();
  expect(screen.queryByText("-- me")).not.toBeInTheDocument();
  expect(el).toHaveValue("正文!");
});

test("switches the body to plain text and back, saving first", async () => {
  const change = (format: string, body: string, revision: number) => ({
    revision,
    attachments: [],
    conflict: false,
    signatureHtml: "-- \nme",
    updatedAt: state.updatedAt,
    accounts: state.accounts,
    signatures: [],
    from: 1,
    identity: 0,
    quote: "> 原文",
    to: state.to,
    cc: [],
    bcc: [],
    replyTo: "",
    subject: state.subject,
    body,
    fromProgram: false,
    format,
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  vi.mocked(api.setFormat)
    .mockResolvedValueOnce(change("plain", "<p>正文!</p><p>  第二段</p>", 9))
    .mockResolvedValueOnce(change("html", "<p>a<br>b</p>", 11));
  render(<ComposePage />);
  fireEvent.change(await body(), { target: { value: "正文!" } });
  await userEvent.click(screen.getByRole("button", { name: "纯文本" }));
  await waitFor(() => expect(api.setFormat).toHaveBeenCalledWith("plain", 8));
  expect(api.save).toHaveBeenCalledWith(expect.objectContaining({ body: "正文!" }));
  expect(order(vi.mocked(api.save))).toBeLessThan(order(vi.mocked(api.setFormat)));
  const plain = await body();
  expect(plain).toHaveValue("正文!\n\n  第二段");
  expect(plain).toHaveClass("font-mono");
  const sig = screen.getByText(/^-- /).closest('[data-slot="signature-preview"]');
  expect(sig).toHaveClass("whitespace-pre-wrap");
  expect(screen.getByRole("button", { name: "纯文本" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByRole("button", { name: "纯文本" })).toBeEnabled();

  fireEvent.change(plain, { target: { value: "a\nb" } });
  await userEvent.click(screen.getByRole("button", { name: "纯文本" }));
  await waitFor(() => expect(api.setFormat).toHaveBeenLastCalledWith("html", expect.any(Number)));
  expect(api.save).toHaveBeenLastCalledWith(expect.objectContaining({ body: "<p>a<br>b</p>" }));
  expect(await body()).toHaveValue("<p>a<br>b</p>"); // the rich editor (mocked) on the HTML
});

test("a signature laid out with a table shows as its HTML, table kept", async () => {
  vi.mocked(api.load).mockResolvedValue({
    ...state,
    signatureHtml:
      '<p>-- </p><table style="border-collapse: collapse"><tbody><tr><td style="color: red">Alice</td><td>CEO</td></tr></tbody></table>',
  });
  render(<ComposePage />);
  const cell = await screen.findByText("Alice");
  const preview = cell.closest('[data-slot="signature-preview"]');
  expect(preview?.querySelector("table")).not.toBeNull();
  expect(cell.tagName).toBe("TD");
  expect(cell.getAttribute("style")).toBe("color: red");
  expect(screen.getByText("CEO").tagName).toBe("TD");
});

test("OpenPGP: the menu signs and encrypts, and names the recipients without a key (ADR 0046)", async () => {
  const pgp = (encrypt: string) => ({ available: true, sign: true, encrypt });
  vi.mocked(api.load).mockResolvedValue({ ...state, openpgp: pgp("auto") });
  vi.mocked(api.openPGPMissing).mockResolvedValue(["a@x.com"]);
  vi.mocked(api.setOpenPGP).mockResolvedValue({
    revision: 8,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- me</p>",
    updatedAt: 0,
    openpgp: pgp("on"),
  });
  render(<ComposePage />);
  await body();
  const button = screen.getByRole("button", { name: "OpenPGP" });
  expect(button).toHaveTextContent("已签名"); // auto, a key missing: signed only
  await waitFor(() => expect(api.openPGPMissing).toHaveBeenCalledWith(["a@x.com"]));
  expect(await screen.findByText("没有 a@x.com 的密钥：将不加密发送")).toBeInTheDocument();
  vi.mocked(api.popupMenu).mockImplementationOnce(async (entries) => {
    expect(entries.find((e) => e.id === "sign")?.checked).toBe(true);
    expect(entries.find((e) => e.id === "encrypt:auto")?.checked).toBe(true);
    return "encrypt:on";
  });
  await userEvent.click(button);
  await waitFor(() => expect(api.setOpenPGP).toHaveBeenCalledWith(true, "on", 7));
  expect(await screen.findByText("没有 a@x.com 的密钥：无法加密发送")).toBeInTheDocument();
  expect(button).toHaveTextContent("已签名 · 已加密");
});

test("OpenPGP is hidden while the account has no key", async () => {
  render(<ComposePage />);
  await body();
  expect(screen.queryByRole("button", { name: "OpenPGP" })).not.toBeInTheDocument();
  expect(api.openPGPMissing).not.toHaveBeenCalled();
});

test("OpenPGP auto shows Encrypted only after the lookup for current recipients succeeds", async () => {
  let resolveLookup!: (v: string[]) => void;
  let rejectLookup!: (e: Error) => void;
  vi.mocked(api.load).mockResolvedValue({
    ...state,
    openpgp: { available: true, sign: true, encrypt: "auto" },
  });
  vi.mocked(api.openPGPMissing).mockImplementationOnce(
    () =>
      new Promise((res) => {
        resolveLookup = res;
      }),
  );
  render(<ComposePage />);
  await body();
  const button = screen.getByRole("button", { name: "OpenPGP" });
  expect(button).toHaveTextContent("已签名");
  expect(button).not.toHaveTextContent("已加密");
  await waitFor(() => expect(resolveLookup).toBeDefined());
  resolveLookup([]);
  await waitFor(() => expect(button).toHaveTextContent("已签名 · 已加密"));

  // Changing recipients clears the previous success and failure does not show Encrypted.
  vi.mocked(api.openPGPMissing).mockImplementationOnce(
    () =>
      new Promise((_, rej) => {
        rejectLookup = rej;
      }),
  );
  const toInput = screen.getByRole("combobox", { name: "收件人" });
  await userEvent.type(toInput, "b@x.com{Enter}");
  expect(button).not.toHaveTextContent("已加密");
  await waitFor(() => expect(rejectLookup).toBeDefined());
  rejectLookup(new Error("gpg failed"));
  await waitFor(() => expect(api.openPGPMissing).toHaveBeenCalledTimes(2));
  expect(button).toHaveTextContent("已签名");
  expect(button).not.toHaveTextContent("已加密");
});

test("OpenPGP stays visible when the account has no key if sign or encrypt is still set", async () => {
  vi.mocked(api.load).mockResolvedValue({
    ...state,
    openpgp: { available: false, sign: true, encrypt: "on" },
  });
  vi.mocked(api.setOpenPGP).mockResolvedValue({
    revision: 8,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- me</p>",
    updatedAt: 0,
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  render(<ComposePage />);
  await body();
  const button = screen.getByRole("button", { name: "OpenPGP" });
  expect(button).toBeInTheDocument();
  expect(button).not.toHaveTextContent("已加密");
  vi.mocked(api.popupMenu).mockImplementationOnce(async () => "encrypt:off");
  await userEvent.click(button);
  await waitFor(() => expect(api.setOpenPGP).toHaveBeenCalledWith(true, "off", 7));
});

test("picking an identity sends as it, with its signature and Reply-To", async () => {
  vi.mocked(api.setFrom).mockResolvedValue({
    revision: 8,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- Acme</p>",
    openpgp: { available: false, sign: false, encrypt: "off" },
    updatedAt: new Date(2026, 9, 10, 11, 42).getTime(),
    replyTo: "team@x.com",
    cc: [],
  });
  render(<ComposePage />);
  await body();
  await pickAccount("Acme <contact@x.com>");
  await waitFor(() => expect(api.setFrom).toHaveBeenCalledWith(1, 5, 7));
  expect(await screen.findByText("-- Acme")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("contact@x.com");
  // The Reply-To the switch set shows, and the next save keeps it.
  expect(await screen.findByRole("button", { name: "移除 team@x.com" })).toBeInTheDocument();
  expect(api.save).not.toHaveBeenCalled();
  await userEvent.type(await body(), "!");
  await userEvent.click(sendButton());
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ replyTo: "team@x.com", revision: 8 }),
  );
});

test("picking an identity shown as a mailbox on a reply puts its group in Cc (ADR 0052)", async () => {
  vi.mocked(api.setFrom).mockResolvedValue({
    revision: 8,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- Acme</p>",
    openpgp: { available: false, sign: false, encrypt: "off" },
    updatedAt: new Date(2026, 9, 10, 11, 42).getTime(),
    replyTo: "",
    cc: ["contact@x.com"],
  });
  render(<ComposePage />);
  await body();
  await pickAccount("Acme <contact@x.com>");
  await waitFor(() => expect(api.setFrom).toHaveBeenCalledWith(1, 5, 7));
  // The Cc the switch set shows, and the next save keeps it.
  expect(await screen.findByRole("button", { name: "移除 contact@x.com" })).toBeInTheDocument();
  expect(api.save).not.toHaveBeenCalled();
  await userEvent.type(await body(), "!");
  await userEvent.click(sendButton());
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ cc: ["contact@x.com"], revision: 8 }),
  );
});

test("switching to a SimpleLogin alias takes the identity's group out of Cc for good (#1081)", async () => {
  // A reply sent as an identity shown as a mailbox: its group is in Cc (ADR 0052).
  vi.mocked(api.load).mockResolvedValue({
    ...state,
    accounts: [
      {
        ...state.accounts[0],
        aliases: [{ id: 30, name: "", email: "hi@sl.io", lastSent: 1 }],
        simpleLogin: true,
      },
      state.accounts[1],
    ],
    identity: 5,
    cc: ["contact@x.com", "bob@x.com"],
  });
  const change = {
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- me</p>",
    openpgp: { available: false, sign: false, encrypt: "off" },
    updatedAt: new Date(2026, 9, 10, 11, 42).getTime(),
    replyTo: "",
    cc: ["bob@x.com"], // the group went, the Cc the user added stays
  };
  vi.mocked(api.setAlias).mockResolvedValue({ ...change, revision: 8 });
  render(<ComposePage />);
  await body();
  expect(screen.getByRole("button", { name: "移除 contact@x.com" })).toBeInTheDocument();
  await pickAccount("hi@sl.io");
  // Leaving the identity for the account's own address and the alias is one call (#1080).
  await waitFor(() => expect(api.setAlias).toHaveBeenCalledWith(1, 30, 7));
  expect(api.setFrom).not.toHaveBeenCalled();
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "移除 contact@x.com" })).not.toBeInTheDocument(),
  );
  expect(screen.getByRole("button", { name: "移除 bob@x.com" })).toBeInTheDocument();
  // Only the subject changes, then Send: neither the save nor what is sent brings the group back.
  const subject = screen.getByRole("textbox", { name: "主题" });
  fireEvent.change(subject, { target: { value: "你好!" } });
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.send).toHaveBeenCalled());
  const save = vi.mocked(api.save).mock;
  const switched = vi.mocked(api.setAlias).mock.invocationCallOrder[0];
  const after = save.calls
    .filter((_, i) => save.invocationCallOrder[i] > switched)
    .map((c) => c[0]);
  expect(after.at(-1)).toEqual(expect.objectContaining({ subject: "你好!", cc: ["bob@x.com"] }));
  for (const e of after) expect(e.cc).not.toContain("contact@x.com");
  // Send goes ahead on the revision that save wrote.
  expect(order(vi.mocked(api.send))).toBeGreaterThan(save.invocationCallOrder.at(-1) ?? 0);
});

test("an account switch that conflicts reverts the pill", async () => {
  vi.mocked(api.setFrom).mockResolvedValue({
    revision: 0,
    attachments: [],
    conflict: true,
    signatureHtml: "",
    updatedAt: 0,
    replyTo: "",
    cc: [],
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  render(<ComposePage />);
  await body();
  await pickAccount("work@x.com");
  await waitFor(() => expect(api.setFrom).toHaveBeenCalled());
  // behind the conflict's dialog, which hides the page from the a11y tree
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "发件账户", hidden: true })).toHaveTextContent(
      "me@x.com",
    ),
  );
  expect(screen.getByText("-- me")).toBeInTheDocument();
  expect(screen.getByRole("alertdialog")).toHaveTextContent("草稿在别处被修改");
});

// A SimpleLogin alias that only another account can send from (#1080).
const withAlias = {
  ...state,
  accounts: [
    state.accounts[0],
    { ...state.accounts[1], aliases: [{ id: 9, name: "", email: "shop@sl.x", lastSent: 1 }] },
  ],
};

test("an alias of another account moves the draft and binds the alias in one call", async () => {
  vi.mocked(api.load).mockResolvedValue(withAlias);
  vi.mocked(api.setAlias).mockResolvedValue({
    revision: 8,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- work</p>",
    openpgp: { available: false, sign: false, encrypt: "off" },
    updatedAt: new Date(2026, 9, 10, 11, 42).getTime(),
    replyTo: "",
    cc: [],
  });
  render(<ComposePage />);
  await body();
  await pickAccount("shop@sl.x");
  await waitFor(() => expect(api.setAlias).toHaveBeenCalledExactlyOnceWith(2, 9, 7));
  expect(api.setFrom).not.toHaveBeenCalled();
  expect(await screen.findByText("-- work")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("shop@sl.x");
});

test("an alias that fails to bind leaves the From shown as the one the draft sends", async () => {
  vi.mocked(api.load).mockResolvedValue(withAlias);
  vi.mocked(api.setAlias).mockRejectedValue(new Error("SimpleLogin is off"));
  render(<ComposePage />);
  await body();
  await pickAccount("shop@sl.x");
  await waitFor(() => expect(api.setAlias).toHaveBeenCalledWith(2, 9, 7));
  expect(api.setFrom).not.toHaveBeenCalled();
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("me@x.com"),
  );
  expect(screen.getByText("-- me")).toBeInTheDocument();
  // Nothing was written: once the user keeps me@x.com, the send is of the revision the window shows.
  expect(sendButton()).toBeDisabled();
  await userEvent.click(keepAddress());
  expect(api.confirmFrom).toHaveBeenCalledExactlyOnceWith(7, "me@x.com");
  await userEvent.click(sendButton());
  await waitFor(() => expect(api.send).toHaveBeenCalled());
  expect(vi.mocked(api.send).mock.calls[0][0]).toBe(7);
  expect(screen.getByRole("button", { name: "发件账户" })).toHaveTextContent("me@x.com");
});

test("attachments: add reports oversize, × removes", async () => {
  const a = { id: 3, filename: "a.pdf", size: 1024 };
  vi.mocked(api.addAttachments).mockResolvedValue({
    revision: 9,
    attachments: [a],
    conflict: false,
    signatureHtml: "<p>-- me</p>",
    tooLarge: ["big.zip"],
    images: [],
    notImage: [],
    failed: ["bad.bin"],
    updatedAt: new Date(2026, 9, 10, 11, 43).getTime(),
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  vi.mocked(api.removeAttachment).mockResolvedValue({
    revision: 10,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- me</p>",
    updatedAt: 0,
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "添加附件" }));
  expect(api.addAttachments).toHaveBeenCalledWith(7, false);
  expect(screen.getByText("a.pdf")).toBeInTheDocument();
  expect(screen.getByText("big.zip")).toBeInTheDocument();
  expect(screen.getByText("未能添加：bad.bin")).toBeInTheDocument();
  await waitFor(() => expect(api.titleBar).toHaveBeenLastCalledWith("你好", "草稿已保存 · 11:43"));
  vi.mocked(api.openAttachment).mockResolvedValue(undefined);
  await userEvent.click(screen.getByText("a.pdf"));
  expect(api.openAttachment).toHaveBeenCalledWith(3);
  await userEvent.click(screen.getByRole("button", { name: "移除 a.pdf" }));
  expect(api.removeAttachment).toHaveBeenCalledWith(3, 9);
  expect(screen.queryByText("a.pdf")).not.toBeInTheDocument();
});

test("insert image: adds one for the body and saves it there; a file no image is said", async () => {
  const cid = `img-${"c".repeat(32)}@godwit`;
  vi.mocked(api.addAttachments).mockResolvedValue({
    revision: 8,
    attachments: [],
    conflict: false,
    signatureHtml: "<p>-- me</p>",
    tooLarge: [],
    failed: [],
    images: [{ cid, url: "data:image/png;base64,AA==" }],
    notImage: ["scan.heic"],
    updatedAt: 0,
    openpgp: { available: false, sign: false, encrypt: "off" },
  });
  vi.mocked(api.save).mockResolvedValue({ revision: 9, conflict: false });
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "插入图片" }));
  expect(api.addAttachments).toHaveBeenCalledWith(7, true);
  expect(
    screen.getByText("正文中只能插入 PNG、JPEG、GIF 或 WebP 图片：scan.heic"),
  ).toBeInTheDocument();
  await act(async () => h.closing?.(3));
  expect(api.save).toHaveBeenCalledWith(
    expect.objectContaining({ body: `正文<img src="cid:${cid}">`, revision: 8 }),
  );
});

const conflictBySend = async () => {
  vi.mocked(api.save).mockResolvedValueOnce({ revision: 0, conflict: true });
  render(<ComposePage />);
  const el = await body();
  fireEvent.change(el, { target: { value: "正文!" } });
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  expect(api.send).not.toHaveBeenCalled();
  expect(screen.getByText("草稿在别处被修改")).toBeInTheDocument();
  return el;
};

test("a draft changed elsewhere (Wit's edit_draft) reloads a window with nothing unsaved", async () => {
  render(<ComposePage />);
  expect(await body()).toHaveValue("正文");
  vi.mocked(api.latest).mockResolvedValue({
    ...state,
    subject: "新主题",
    body: "Wit 改过",
    revision: 8,
  });
  await act(async () => h.draftChanged?.());
  await waitFor(async () => expect(await body()).toHaveValue("Wit 改过"));
  expect(screen.getByRole("textbox", { name: "主题" })).toHaveValue("新主题");
  // an older or the same revision changes nothing
  vi.mocked(api.latest).mockResolvedValue({ ...state, body: "旧的", revision: 8 });
  await act(async () => h.draftChanged?.());
  expect(await body()).toHaveValue("Wit 改过");
});

test("keep mine after conflict", async () => {
  vi.mocked(api.latest).mockResolvedValue({
    ...state,
    body: "别处",
    signatureHtml: "<p>-- new</p>",
    revision: 30,
  });
  vi.mocked(api.save).mockResolvedValue({ revision: 31, conflict: false });
  const el = await conflictBySend();
  await userEvent.click(screen.getByRole("button", { name: "保留我的版本" }));
  expect(api.latest).toHaveBeenCalled();
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ body: "正文!", revision: 30 }),
  );
  expect(el).toHaveValue("正文!");
  expect(screen.getByText("-- new")).toBeInTheDocument();
  expect(screen.queryByText("草稿在别处被修改")).not.toBeInTheDocument();
});

test("use latest after conflict", async () => {
  vi.mocked(api.latest).mockResolvedValue({
    ...state,
    to: ["z@x.com"],
    subject: "新主题",
    body: "最新",
    revision: 30,
  });
  await conflictBySend();
  await userEvent.click(screen.getByRole("button", { name: "使用最新版本" }));
  expect(await body()).toHaveValue("最新");
  expect(screen.getByRole("textbox", { name: "主题" })).toHaveValue("新主题");
  expect(screen.getByRole("button", { name: "移除 z@x.com" })).toBeInTheDocument();
  expect(screen.queryByText("草稿在别处被修改")).not.toBeInTheDocument();
  await userEvent.type(await body(), "!");
  await act(async () => h.closing?.(1));
  expect(api.save).toHaveBeenLastCalledWith(
    expect.objectContaining({ body: "最新!", revision: 30 }),
  );
});

test("a failed read of the latest offers 重试", async () => {
  vi.mocked(api.latest).mockRejectedValueOnce(new Error("x"));
  vi.mocked(api.latest).mockResolvedValue({ ...state, body: "最新", revision: 30 });
  await conflictBySend();
  await userEvent.click(screen.getByRole("button", { name: "使用最新版本" }));
  await userEvent.click(await screen.findByRole("button", { name: "重试" }));
  expect(api.latest).toHaveBeenCalledTimes(2);
  expect(await body()).toHaveValue("最新");
});

test("the bottom bar holds the format toolbar, 稍后发送 and 发送 only: no discard, no note", async () => {
  render(<ComposePage />);
  await body();
  const bar = document.querySelector("[data-bar]") as HTMLElement;
  expect(within(bar).getByRole("button", { name: "发送" })).toBeInTheDocument();
  expect(within(bar).queryByRole("button", { name: "丢弃草稿" })).toBeNull();
  expect(bar).not.toHaveTextContent("只能写草稿");
  // a narrow window wraps it, the toolbar first and 发送 with its options kept at the end (ml-auto)
  expect(bar).toHaveClass("flex-wrap");
  const send = within(bar).getByRole("button", { name: "发送" });
  const end = bar.lastElementChild as HTMLElement;
  expect(end).toHaveClass("ml-auto");
  expect(end.firstElementChild).toBe(send);
  expect(end.lastElementChild).toBe(within(end).getByRole("button", { name: "发送选项" }));
});

test("send during composition: a composition that never ends sends nothing", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  try {
    const u = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    render(<ComposePage />);
    const el = await body();
    await u.click(el);
    act(() => {
      el.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
    });
    fireEvent.change(el, { target: { value: "正文ni" } });
    await u.click(screen.getByRole("button", { name: "发送" }));
    await act(() => vi.advanceTimersByTimeAsync(1500));
    expect(api.send).not.toHaveBeenCalled();
    expect(api.save).not.toHaveBeenCalled();
    fireEvent.change(el, { target: { value: "正文你" } });
    expect(el).toHaveValue("正文你");
  } finally {
    vi.useRealTimers();
  }
});

test("a conflict stopping the adding part way still lists the files added", async () => {
  const a = { id: 3, filename: "a.pdf", size: 1024 };
  vi.mocked(api.addAttachments).mockResolvedValue({
    revision: 12,
    attachments: [a],
    conflict: true,
    signatureHtml: "<p>-- me</p>",
    updatedAt: 0,
    openpgp: { available: false, sign: false, encrypt: "off" },
    tooLarge: [],
    failed: [],
    images: [],
    notImage: [],
  });
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "添加附件" }));
  expect(screen.getByText("a.pdf")).toBeInTheDocument();
  expect(screen.getByText("草稿在别处被修改")).toBeInTheDocument();
});

describe("files dropped from the file manager", () => {
  let emit: (name: string, payload: unknown) => void;
  beforeEach(() => {
    emit = installFake({});
  });
  afterEach(() => {
    delete window.mygo;
  });
  const drag = (type: "dragEnter" | "dragLeave" | "drop", types = ["Files"]) =>
    fireEvent[type](document.body, { dataTransfer: { types } });
  const overlay = () => screen.queryByText("松开以添加附件");

  test("are attached together, the refused named; a drop target shows while dragging", async () => {
    const paths = ["/d/a.pdf", "/d/b.png", "/d/big.zip", "/d/Photos"];
    vi.mocked(api.attachDropped).mockResolvedValue({
      revision: 9,
      attachments: [
        { id: 3, filename: "a.pdf", size: 1024 },
        { id: 4, filename: "b.png", size: 2048 },
      ],
      conflict: false,
      signatureHtml: "<p>-- me</p>",
      tooLarge: ["big.zip"],
      failed: ["Photos"],
      images: [],
      notImage: [],
      updatedAt: 0,
      openpgp: { available: false, sign: false, encrypt: "off" },
    });
    render(<ComposePage />);
    await body();
    drag("dragEnter");
    drag("dragEnter"); // into a child: still over the page
    expect(overlay()).toHaveAttribute("role", "status");
    drag("dragLeave");
    expect(overlay()).toBeInTheDocument();
    drag("dragLeave");
    expect(overlay()).not.toBeInTheDocument();
    drag("dragEnter");
    drag("drop");
    expect(overlay()).not.toBeInTheDocument();
    await act(async () => emit("mygo:file-drop", { paths, x: 10, y: 10 }));
    expect(api.attachDropped).toHaveBeenCalledWith(7, paths, false); // not on the body
    expect(screen.getByText("a.pdf")).toBeInTheDocument();
    expect(screen.getByText("b.png")).toBeInTheDocument();
    expect(screen.getByText("big.zip")).toBeInTheDocument();
    expect(screen.getByText("未能添加：Photos")).toBeInTheDocument();
    expect(api.addAttachments).not.toHaveBeenCalled();
  });

  test("image files dropped on the body go in it; the other files are attached", async () => {
    const cid = `img-${"d".repeat(32)}@godwit`;
    const result = {
      conflict: false,
      signatureHtml: "<p>-- me</p>",
      tooLarge: [],
      failed: [],
      notImage: [],
      updatedAt: 0,
      openpgp: { available: false, sign: false, encrypt: "off" },
    };
    vi.mocked(api.attachDropped)
      .mockResolvedValueOnce({
        ...result,
        revision: 8,
        attachments: [],
        images: [{ cid, url: "data:image/png;base64,AA==" }],
      })
      .mockResolvedValueOnce({
        ...result,
        revision: 9,
        attachments: [{ id: 3, filename: "a.pdf", size: 1024 }],
        images: [],
      });
    render(<ComposePage />);
    const el = await body();
    document.elementFromPoint = () => el;
    try {
      await act(async () =>
        emit("mygo:file-drop", { paths: ["/d/a.pdf", "/d/Shot.PNG"], x: 5, y: 5 }),
      );
    } finally {
      delete (document as { elementFromPoint?: unknown }).elementFromPoint;
    }
    expect(api.attachDropped).toHaveBeenNthCalledWith(1, 7, ["/d/Shot.PNG"], true);
    await waitFor(() =>
      expect(api.attachDropped).toHaveBeenNthCalledWith(2, 8, ["/d/a.pdf"], false),
    );
    expect(el).toHaveValue(`正文<img src="cid:${cid}">`);
    expect(await screen.findByText("a.pdf")).toBeInTheDocument();
  });

  test("a drag of text shows no drop target", async () => {
    render(<ComposePage />);
    await body();
    drag("dragEnter", ["text/plain"]);
    expect(overlay()).not.toBeInTheDocument();
  });

  test("are not taken while the page is locked, as the attach button is not", async () => {
    vi.mocked(api.send).mockImplementation(() => new Promise(() => {})); // sending until the end
    render(<ComposePage />);
    await body();
    await userEvent.click(screen.getByRole("button", { name: "发送" }));
    expect(screen.getByRole("button", { name: "添加附件" })).toBeDisabled();
    drag("dragEnter");
    expect(overlay()).not.toBeInTheDocument();
    await act(async () => emit("mygo:file-drop", { paths: ["/d/a.pdf"], x: 0, y: 0 }));
    expect(api.attachDropped).not.toHaveBeenCalled();
  });
});

test("conflict resolution runs once at a time, frozen, and use-latest drops pending input", async () => {
  let give!: (s: ComposeStateT) => void;
  vi.mocked(api.latest).mockImplementation(() => new Promise((r) => (give = r)));
  const el = await conflictBySend();
  // input that reached the page behind the conflict's dialog (hidden from the a11y tree, not gone)
  fireEvent.change(screen.getByRole("combobox", { name: "收件人", hidden: true }), {
    target: { value: "p@q.r" },
  });
  fireEvent.click(screen.getByRole("button", { name: "使用最新版本" }));
  expect(el).toHaveAttribute("readonly");
  expect(screen.getByRole("textbox", { name: "主题", hidden: true })).toHaveAttribute("readonly");
  fireEvent.click(screen.getByRole("button", { name: "保留我的版本" }));
  fireEvent.click(screen.getByRole("button", { name: "使用最新版本" }));
  expect(api.latest).toHaveBeenCalledTimes(1);
  await act(async () => give({ ...state, body: "最新", revision: 30 }));
  expect(await body()).toHaveValue("最新");
  expect(await body()).not.toHaveAttribute("readonly");
  expect(screen.getByRole("combobox", { name: "收件人" })).toHaveValue("");
});

test.each([
  ["send: draft changed since it was loaded", "草稿在别处被修改。"],
  ["boom", "出错了：boom"],
])("a rejected call reads in the page's copy: %s", async (msg, text) => {
  vi.mocked(api.send).mockRejectedValueOnce(new Error(msg));
  render(<ComposePage />);
  await body();
  await userEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.toast).toHaveBeenCalledWith("error", text)); // drawn by native
});

test("a failed load shows the error and retries into the draft", async () => {
  vi.stubGlobal("mygo", { locale: "zh-Hans", on: () => () => {} });
  try {
    vi.mocked(api.load).mockRejectedValueOnce(new Error("boom"));
    render(<ComposePage />);
    const retry = await screen.findByRole("button", { name: "重试" });
    expect(screen.getByText("出错了：boom")).toBeInTheDocument();
    await userEvent.click(retry);
    expect(await body()).toHaveValue("正文");
  } finally {
    vi.unstubAllGlobals();
  }
});

test("at 640 by 480 the fields and body scroll while the toolbar and Send stay put", async () => {
  vi.stubGlobal("innerWidth", 640);
  vi.stubGlobal("innerHeight", 480);
  vi.mocked(api.load).mockResolvedValue({ ...state, body: "a long line\n".repeat(400) });
  const { container } = render(<ComposePage />);
  const editor = await body();
  const scroll = container.querySelector<HTMLElement>("[data-scroll]");
  const bar = container.querySelector<HTMLElement>("[data-bar]");
  const toolbar = container.querySelector<HTMLElement>("[data-toolbar]");
  const send = screen.getByRole("button", { name: "发送" });
  if (!scroll || !bar || !toolbar) throw new Error("the card's regions are missing");
  // The fields and the body are in the one scroll area, which takes the card's spare height...
  expect(scroll).toContainElement(screen.getByRole("textbox", { name: "主题" }));
  expect(scroll).toContainElement(editor);
  expect(scroll).toHaveClass("overflow-auto", "min-h-0", "flex-1");
  // ...the toolbar and Send are in the bar beside it, in no scroll area and never shrunk.
  expect(bar).toContainElement(toolbar);
  expect(bar).toContainElement(send);
  expect(bar).toHaveClass("shrink-0");
  expect(scroll).not.toContainElement(bar);
  expect(bar.closest("[data-scroll]")).toBeNull();
  // The card clips (so only the scroll area scrolls) and fills the window's height.
  expect(scroll.parentElement).toBe(bar.parentElement);
  expect(bar.parentElement).toHaveClass("flex", "flex-col", "overflow-hidden", "h-full");
  expect(container.querySelector("main")).toHaveClass("h-screen", "flex-col");
  vi.unstubAllGlobals();
});
