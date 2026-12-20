import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import type { Approval, BodyChange, ComposeState, Review, RunStart, WitEvent } from "@/mygo";
import { type Legacy, legacy } from "@/wit/fixtures";
import { ComposePage } from "./ComposePage";
// ComposePage imports the panel on demand: load it with the file, not inside setup's first wait
import "@/wit/Panel";
import type * as Saver from "./saver";

// Runs at the moment the saver takes a stored revision: a send from then on passes it.
const atLatest = vi.hoisted(() => ({ f: undefined as (() => void) | undefined }));
const changed = vi.hoisted(() => ({ f: undefined as (() => void) | undefined }));
vi.mock("./saver", async (importOriginal) => {
  const m = await importOriginal<typeof Saver>();
  return {
    ...m,
    createSaver: (...a: Parameters<typeof m.createSaver>) => {
      const s = m.createSaver(...a);
      const use = s.useLatest.bind(s);
      s.useLatest = (r, snap) => {
        atLatest.f?.();
        use(r, snap);
      };
      return s;
    },
  };
});

const h = vi.hoisted(() => ({ wit: new Set<(e: WitEvent) => void>(), editorMounts: 0 }));
vi.mock("@/mygo", () => ({
  ComposePage: {
    load: vi.fn(),
    save: vi.fn(),
    closed: vi.fn(),
    latest: vi.fn(),
    follow: vi.fn(),
    ask: vi.fn(),
    skill: vi.fn(),
    stop: vi.fn(),
    review: vi.fn(),
    decide: vi.fn(),
    decideAll: vi.fn(),
    answer: vi.fn(),
    finish: vi.fn(),
    undo: vi.fn(),
    rewrite: vi.fn(),
    openLink: vi.fn(),
    send: vi.fn(),
    models: vi.fn(),
    setModel: vi.fn(),
    openCited: vi.fn(),
    checkCited: vi.fn(),
    titleBar: vi.fn(),
    toast: vi.fn(),
    editing: vi.fn(),
  },
  events: {
    closing: { on: () => () => {} },
    format: { on: () => () => {} },
    theme: { on: () => () => {} },
    draftChanged: {
      on: (f: () => void) => {
        changed.f = f;
        return () => {};
      },
    },
    wit: {
      on: (f: (e: WitEvent) => void) => {
        h.wit.add(f);
        return () => h.wit.delete(f);
      },
    },
  },
}));
vi.mock("@/components/toast", async (orig) => ({
  ...(await orig<typeof import("@/components/toast")>()),
  toast: Object.assign(vi.fn(), { error: vi.fn(), warning: vi.fn(), success: vi.fn() }),
}));
// The body as a textarea that reads `initial` at mount; ⌘K on a selection gives its plain text
// (the textarea's value) and the selection, as the Plate editor does (its own tests cover toText).
vi.mock("./editor/Editor", async () => {
  const { useEffect, useImperativeHandle, useState } = await import("react");
  return {
    Editor(p: {
      initial: string;
      readOnly: boolean;
      placeholder: string;
      onChange(html: string): void;
      onCmdK?(s: unknown): void;
      popover?: unknown;
      t(k: string): string;
      ref?: React.Ref<{ setValue(html: string): void }>;
    }) {
      const [v, setV] = useState(p.initial);
      useImperativeHandle(p.ref, () => ({ setValue: setV }), []);
      useEffect(() => {
        h.editorMounts++;
      }, []);
      return (
        <>
          <textarea
            aria-label={p.t("compose.body")}
            data-cmdk={!!p.onCmdK}
            placeholder={p.placeholder}
            value={v}
            readOnly={p.readOnly}
            onChange={(e) => {
              if (p.readOnly) return;
              setV(e.target.value);
              p.onChange(e.target.value);
            }}
            onKeyDown={(e) => {
              const el = e.currentTarget;
              if (e.key !== "k" || !e.metaKey || !p.onCmdK || el.selectionStart === el.selectionEnd)
                return;
              p.onCmdK({
                text: el.value,
                start: el.selectionStart,
                end: el.selectionEnd,
              });
            }}
          />
          {p.popover as ReactNode}
        </>
      );
    },
  };
});

import { toast } from "@/components/toast";
import { ComposePage as api } from "@/mygo";

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;

const state: ComposeState = {
  draftId: 1,
  accounts: [{ id: 1, email: "me@x.com", identities: [] }],
  signatures: [],
  from: 1,
  identity: 0,
  to: ["a@x.com"],
  cc: [],
  bcc: [],
  replyTo: "",
  subject: "你好",
  body: "正文",
  quote: "",
  signatureHtml: "",
  attachments: [],
  revision: 7,
  updatedAt: 0,
  openpgp: { available: false, sign: false, encrypt: "off" },
  theme: { mode: "light", light: {}, dark: {}, fontSize: 14, bodyFontSize: 14 },
  locale: "zh-Hans",
  format: "html",
  wit: { enabled: true, translateOnly: false, skills: [], languages: [], chips: [], model: "" },
} as unknown as ComposeState;
const empty: Legacy = {
  conversation: 1,
  model: "",
  effort: "",
  usage: { input: 0, output: 0, context: 0, cached: 0, history: 0, summary: 0, compactable: false },
  running: 0,
  messages: [],
  approvals: [],
};
const pending: Approval = {
  id: 4,
  run: 7,
  callId: "c1",
  tool: "update_draft",
  summary: "partial",
  state: "pending",
  error: "",
  destinations: [],
  sessionAllow: false,
  draft: 0,
  args: "",
  draftEdit: true,
};
const withPending = {
  conversation: 1,
  model: "",
  effort: "",
  usage: { input: 0, output: 0, context: 0, cached: 0, history: 0, summary: 0, compactable: false },
  running: 0,
  messages: [
    {
      id: "q0",
      role: "user",
      text: "改",
      reasoning: "",
      quoted: [],
      calls: [],
      results: [],
      citations: [],
      runs: [7],
      elapsed: 0,
    },
    {
      id: "a1",
      role: "assistant",
      text: "",
      reasoning: "",
      quoted: [],
      calls: [{ id: "c1", name: "update_draft", args: "{}" }],
      results: [],
      citations: [],
      runs: [7],
      elapsed: 0,
    },
  ],
  approvals: [pending],
} satisfies Legacy;
const op = (kind: string, change: number, s: string) => ({
  kind,
  change,
  tokens: [{ text: s, bold: false, italic: false, href: "" }],
  link: "",
});
const inline: Review = {
  approval: 4,
  tool: "update_draft",
  kind: "partial",
  inline: true,
  ratio: 0.2,
  exact: true,
  changes: 2,
  blocks: [
    {
      kind: "paragraph",
      level: 0,
      ordered: false,
      added: false,
      removed: false,
      whole: -1,
      ops: [
        op("same", -1, "Hi "),
        op("del", 0, "Bob"),
        op("ins", 0, "Ann"),
        op("same", -1, " and "),
        op("ins", 1, "more"),
      ],
    },
  ],
  old: "<p>Hi Bob and</p>",
  new: "<p>Hi Ann and more</p>",
};
const change = (body: string, revision: number): BodyChange => ({
  revision,
  accounts: state.accounts,
  signatures: state.signatures,
  from: state.from,
  identity: 0,
  quote: state.quote,
  to: state.to,
  cc: [],
  bcc: [],
  replyTo: "",
  subject: "",
  body,
  conflict: false,
  attachments: [],
  signatureHtml: "",
  updatedAt: 0,
  openpgp: { available: false, sign: false, encrypt: "off" },
  fromProgram: true, // Wit's edit marks the draft (ADR 0043)
  format: "html",
});
const ev = (e: Partial<WitEvent>): WitEvent => ({
  conversation: 1,
  run: 7,
  turn: "1",
  kind: "text",
  text: "",
  call: null,
  result: null,
  interrupts: [],
  citations: [],
  approvals: [],
  error: "",
  ...e,
  ends: e.ends ?? (e.kind === "done" || e.kind === "error"),
});
const emit = (e: Partial<WitEvent>) =>
  act(() => {
    for (const f of [...h.wit]) f(ev(e));
  });
const latest = (body: string, revision: number) => ({
  ...state,
  body,
  revision,
  fromProgram: true,
});

beforeEach(() => {
  vi.resetAllMocks();
  h.wit.clear();
  vi.mocked(api.load).mockResolvedValue(state);
  vi.mocked(api.save).mockResolvedValue({ revision: 8, conflict: false });
  vi.mocked(api.follow).mockResolvedValue(legacy(empty));
  vi.mocked(api.review).mockResolvedValue(inline);
  vi.mocked(api.stop).mockResolvedValue();
  vi.mocked(api.setModel).mockResolvedValue();
  for (const f of [api.titleBar, api.toast]) vi.mocked(f).mockResolvedValue();
});

const body = () => screen.findByRole("textbox", { name: "正文" });
/** A run started, as Ask and Skill resolve to it. */
const rs = (run: number): RunStart => ({
  run,
  conversation: 1,
  turn: String(run),
  revision: 0,
  conflict: false,
});
const setup = async (history: Legacy = empty) => {
  vi.mocked(api.follow).mockResolvedValue(legacy(history));
  render(<ComposePage />);
  // The file's first mount is cold (fresh jsdom, unwarmed React and jsdom CSS): over 1 s on CI.
  await screen.findByRole("textbox", { name: "告诉 Wit 你想怎么回" }, { timeout: 3000 });
};

test("inline review: accept one, reject one → finish([1,-1]); the body takes the result", async () => {
  vi.mocked(api.finish).mockResolvedValue(change("<p>Hi Ann and</p>", 9));
  vi.mocked(api.latest).mockResolvedValue(latest("<p>Hi Ann and</p>", 9));
  await setup(withPending);
  const region = await screen.findByRole("region", { name: "正文修订" });
  expect(screen.getByText("2 处修改待确认")).toBeInTheDocument();
  expect(region.querySelector("del")).toHaveTextContent("Bob");
  expect(
    screen.getByText("修改 2 处。鼠标停在某处修改上，可以单独接受或拒绝。"),
  ).toBeInTheDocument();
  const changes = region.querySelectorAll("[data-change]");
  fireEvent.mouseEnter(changes[0]);
  fireEvent.click(screen.getByRole("button", { name: "接受" }));
  expect(screen.getByText("1 处修改待确认")).toBeInTheDocument();
  act(() => (changes[1] as HTMLElement).focus()); // the caret's stand-in
  fireEvent.click(screen.getByRole("button", { name: "拒绝" }));
  await waitFor(() => expect(api.finish).toHaveBeenCalledWith(4, [1, -1]));
  expect(await body()).toHaveValue("<p>Hi Ann and</p>");
  expect(screen.queryByRole("region", { name: "正文修订" })).toBeNull();
  // a mixed decision changed the body: undo offers it back
  expect(await screen.findByRole("button", { name: "撤销" })).toBeInTheDocument();
});

test("an empty body with Wit shows the hint", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, body: "" });
  await setup();
  expect(await body()).toHaveAttribute("placeholder", "自己写，或者在右边告诉 Wit 你想怎么回");
});

test("a change's popover offers 接受 before 拒绝", async () => {
  await setup(withPending);
  const region = await screen.findByRole("region", { name: "正文修订" });
  fireEvent.mouseEnter(region.querySelector("[data-change]") as HTMLElement);
  expect(
    within(region)
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["接受", "拒绝"]);
});

test("the formatting toolbar sits in the bottom bar with Send, disabled while an edit waits", async () => {
  await setup(withPending);
  await screen.findByRole("region", { name: "正文修订" });
  const bold = screen.getByRole("button", { name: "加粗" });
  expect(bold).toBeDisabled();
  const send = screen.getByRole("button", { name: "发送" });
  expect(send.closest("[data-bar]")).toContainElement(bold);
});

test("attach is off while an edit waits; accepting still applies", async () => {
  vi.mocked(api.decide).mockResolvedValue(change("<p>Hi Ann and more</p>", 9));
  vi.mocked(api.latest).mockResolvedValue(latest("<p>Hi Ann and more</p>", 9));
  await setup(withPending);
  await screen.findByRole("region", { name: "正文修订" });
  expect(screen.getByRole("button", { name: "添加附件" })).toBeDisabled();
  fireEvent.click(screen.getAllByRole("button", { name: "全部接受" })[0]);
  await waitFor(() => expect(api.decide).toHaveBeenCalledWith(4, true));
  expect(await body()).toHaveValue("<p>Hi Ann and more</p>");
});

test("tabbing out of ⌘K closes it", async () => {
  await setup();
  const b = (await body()) as HTMLTextAreaElement;
  b.setSelectionRange(0, 2);
  fireEvent.keyDown(b, { key: "k", metaKey: true });
  const input = screen.getByRole("textbox", { name: "修改选中的内容" });
  fireEvent.blur(input, { relatedTarget: b });
  expect(screen.queryByText(/^(⌘K|Ctrl\+K) · 只修改选中的这一段$/)).toBeNull();
});

test("accept all → decide(id, true)", async () => {
  vi.mocked(api.decide).mockResolvedValue(change("<p>Hi Ann and more</p>", 9));
  vi.mocked(api.latest).mockResolvedValue(latest("<p>Hi Ann and more</p>", 9));
  await setup(withPending);
  await screen.findByRole("region", { name: "正文修订" });
  expect(screen.queryByText("来自程序的草稿")).not.toBeInTheDocument(); // the user's own draft
  // the banner's and the panel card's
  expect(screen.getAllByRole("button", { name: "全部接受" })).toHaveLength(2);
  fireEvent.click(screen.getAllByRole("button", { name: "全部接受" })[1]);
  await waitFor(() => expect(api.decide).toHaveBeenCalledWith(4, true));
  expect(await body()).toHaveValue("<p>Hi Ann and more</p>");
  expect(screen.getByText("来自程序的草稿")).toBeInTheDocument(); // Wit wrote in it now (ADR 0043)
  expect(api.finish).not.toHaveBeenCalled();
  // the run the decision resumed streams in the panel, on its answer
  emit({ kind: "text", text: "已改好。" });
  emit({ kind: "done" });
  expect(await screen.findByText("已改好。")).toBeInTheDocument();
  expect(await body()).toHaveValue("<p>Hi Ann and more</p>");
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "撤销" })).toBeInTheDocument();
});

test("a review hides the editor without unmounting it: accepting sets the body into it", async () => {
  vi.mocked(api.decide).mockResolvedValue(change("<p>Hi Ann and more</p>", 9));
  vi.mocked(api.latest).mockResolvedValue(latest("<p>Hi Ann and more</p>", 9));
  await setup(withPending);
  await screen.findByRole("region", { name: "正文修订" });
  expect(screen.queryByRole("textbox", { name: "正文" })).toBeNull(); // hidden under the review
  const mounts = h.editorMounts;
  fireEvent.click(screen.getAllByRole("button", { name: "全部接受" })[1]);
  expect(await body()).toHaveValue("<p>Hi Ann and more</p>");
  expect(h.editorMounts).toBe(mounts); // the same editor, its undo history kept
});

test("Wit writing a blank body hides the editor without unmounting it", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, body: "<p><br></p>" });
  vi.mocked(api.ask).mockResolvedValue(rs(7));
  vi.mocked(api.latest).mockResolvedValue(latest("<p>Hi Lena</p>", 9));
  await setup();
  const mounts = h.editorMounts;
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "写{Enter}");
  expect(await screen.findByText("助手正在写入正文，暂时不能编辑")).toBeInTheDocument();
  expect(screen.queryByRole("textbox", { name: "正文" })).toBeNull();
  emit({ kind: "done" });
  expect(await body()).toHaveValue("<p>Hi Lena</p>");
  expect(h.editorMounts).toBe(mounts);
});

test("⌘Z after Wit applied is the editor's own: it never undoes on the server", async () => {
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 9));
  await setup();
  emit({ kind: "done" });
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
  const b = await body();
  fireEvent.keyDown(b, { key: "z", metaKey: true });
  fireEvent.keyDown(b, { key: "z", ctrlKey: true });
  fireEvent.keyDown(document.body, { key: "z", metaKey: true });
  await act(async () => {});
  expect(api.undo).not.toHaveBeenCalled();
});

test("reject all: the body is kept, and there is nothing to undo", async () => {
  vi.mocked(api.decide).mockResolvedValue(change("正文", 9));
  vi.mocked(api.latest).mockResolvedValue(latest("正文", 9));
  await setup(withPending);
  await screen.findByRole("region", { name: "正文修订" });
  fireEvent.click(screen.getAllByRole("button", { name: "全部拒绝" })[0]);
  await waitFor(() => expect(api.decide).toHaveBeenCalledWith(4, false));
  expect(await body()).toHaveValue("正文");
  await act(async () => {});
  expect(screen.queryByText("已应用到正文")).toBeNull();
});

test("a subject edited and saved during a run does not keep Wit's body from reloading", async () => {
  vi.mocked(api.ask).mockResolvedValue(rs(7));
  await setup();
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "写{Enter}");
  await waitFor(async () => expect(await body()).toHaveAttribute("readonly"));
  await userEvent.type(screen.getByRole("textbox", { name: "主题" }), "！");
  await waitFor(() => expect(api.save).toHaveBeenCalled(), { timeout: 2000 });
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 10));
  emit({ kind: "done" });
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
  expect(await body()).toHaveValue("Wit 写的");
});

test("typing while sending toasts once", async () => {
  vi.mocked(api.send).mockReturnValue(new Promise(() => {}));
  await setup();
  const b = await body();
  fireEvent.keyDown(b, { key: "Enter", metaKey: true });
  await waitFor(() => expect(api.send).toHaveBeenCalled());
  for (const key of ["a", "b", "c"]) fireEvent.keyDown(b, { key });
  expect(
    vi.mocked(toast).mock.calls.filter(([m]) => m === "正在发送，暂时不能修改草稿"),
  ).toHaveLength(1);
});

test("opening ⌘K clears the applied note", async () => {
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 9));
  await setup();
  emit({ kind: "done" });
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
  const b = (await body()) as HTMLTextAreaElement;
  b.setSelectionRange(0, 3);
  fireEvent.keyDown(b, { key: "k", metaKey: true });
  expect(screen.getByText(/^(⌘K|Ctrl\+K) · 只修改选中的这一段$/)).toBeInTheDocument();
  expect(screen.queryByText("已应用到正文")).toBeNull();
});

test("the draft changed elsewhere (Wit's edit_draft) is taken, and the applied note with its undo goes", async () => {
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 9));
  await setup();
  emit({ kind: "done" });
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
  vi.mocked(api.latest).mockResolvedValue(latest("别处改的", 10));
  await act(async () => changed.f?.());
  await waitFor(async () => expect(await body()).toHaveValue("别处改的"));
  expect(screen.queryByText("已应用到正文")).toBeNull();
});

test("rewrite: the new version, compare toggles to 原文 | 新版本", async () => {
  vi.mocked(api.review).mockResolvedValue({
    ...inline,
    inline: false,
    ratio: 0.62,
    blocks: [],
    old_subject: "Old Subject",
    subject: "New Subject",
    subject_ops: [op("del", 0, "Old"), op("ins", 0, "New"), op("same", -1, " Subject")],
  });
  await setup(withPending);
  expect(await screen.findByText("已整体重写，改动约 62%")).toBeInTheDocument();
  expect(screen.getByText("整体重写，改动约 62%。")).toBeInTheDocument(); // the panel card
  expect(screen.getByText("Hi Ann and more")).toBeInTheDocument();
  expect(screen.getByText("New Subject")).toBeInTheDocument();
  expect(screen.queryByText("Old")).toBeNull(); // diffs are not shown in rewrite mode
  expect(screen.queryByRole("region", { name: "原文" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "对比原文" }));
  expect(screen.getByRole("region", { name: "原文" })).toHaveTextContent("Hi Bob and");
  expect(screen.getByRole("region", { name: "新版本" })).toHaveTextContent("Hi Ann and more");
  fireEvent.click(screen.getByRole("button", { name: "返回新版本" }));
  expect(screen.queryByRole("region", { name: "原文" })).toBeNull();
});

const moved = "img-0123456789abcdef0123456789abcdef@godwit";
const removed = "img-fedcba9876543210fedcba9876543210@godwit";
const images = { [moved]: "data:image/png;base64,AAAA", [removed]: "data:image/gif;base64,BBBB" };

test("whole-body review shows moved and removed draft images in their original and proposed positions", async () => {
  const text = "<p>Caption</p>";
  const unknown = "img-00000000000000000000000000000000@godwit";
  const untrusted = `<img src="cid:${unknown}"><img src="data:image/png;base64,CCCC"><img src="https://example.org/other.png">`;
  vi.mocked(api.load).mockResolvedValue({ ...state, images });
  vi.mocked(api.review).mockResolvedValue({
    ...inline,
    inline: false,
    blocks: [],
    old: `<img src="cid:${removed}">${text}<img src="cid:${moved}">`,
    new: `<img src="cid:${moved}" srcset="https://example.org/other.png 2x">${text}${untrusted}`,
  });
  await setup(withPending);
  const blocks = (caption: HTMLElement) =>
    Array.from(
      caption.parentElement?.children ?? [],
      (el) => el.getAttribute("src") ?? el.textContent,
    );
  const proposal = await screen.findByText("Caption");
  expect(blocks(proposal)).toEqual([images[moved], "Caption"]);
  expect(proposal.parentElement?.querySelector("[srcset]")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "对比原文" }));
  const original = screen.getByRole("region", { name: "原文" });
  const revised = screen.getByRole("region", { name: "新版本" });
  expect(blocks(within(original).getByText("Caption"))).toEqual([
    images[removed],
    "Caption",
    images[moved],
  ]);
  expect(blocks(within(revised).getByText("Caption"))).toEqual([images[moved], "Caption"]);
});

test("locked while running: typing in the body toasts once", async () => {
  vi.mocked(api.ask).mockResolvedValue(rs(7));
  await setup();
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "改短{Enter}");
  await waitFor(() => expect(api.ask).toHaveBeenCalledWith("改短", [], "", "", zone));
  expect(await screen.findByText("助手正在写入正文，暂时不能编辑")).toBeInTheDocument();
  const b = await body();
  expect(b).toHaveAttribute("readonly");
  fireEvent.keyDown(b, { key: "a" });
  fireEvent.keyDown(b, { key: "b" });
  expect(
    vi.mocked(toast.warning).mock.calls.filter(([m]) => m === "先接受或拒绝助手的修改"),
  ).toHaveLength(1);
  vi.mocked(api.latest).mockResolvedValue(latest("正文", 7));
  emit({ kind: "done" });
  await waitFor(() => expect(b).not.toHaveAttribute("readonly"));
});

test("a run on a blank body shows update_draft's text in the read-only body as it comes", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, body: "<p><br></p>", images });
  vi.mocked(api.ask).mockResolvedValue(rs(7));
  await setup();
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "写{Enter}");
  expect(await screen.findByText("助手正在写入正文，暂时不能编辑")).toBeInTheDocument();
  expect(screen.queryByRole("textbox", { name: "正文" })).toBeNull();
  const html = `<p>Hi <b>Lena</b></p><p>Thanks <img src="cid:${moved}"><img src="${images[moved]}"></p>`;
  emit({
    kind: "tool_call",
    call: { id: "c1", name: "update_draft", args: JSON.stringify({ html }) },
  });
  const region = await screen.findByRole("region", { name: "正文" });
  expect(region).toHaveTextContent("Hi LenaThanks");
  expect(region.querySelector("img")).toBeNull(); // sanitized
  expect(screen.queryByText("Wit 正在写…")).toBeNull();
});

test("a run ending without applying clears its streamed text: a resumed run shows a blank body", async () => {
  const blank = { ...state, body: "<p><br></p>" };
  vi.mocked(api.load).mockResolvedValue(blank);
  vi.mocked(api.latest).mockResolvedValue(blank);
  vi.mocked(api.ask).mockResolvedValue(rs(7));
  vi.mocked(api.decide).mockResolvedValue(change("<p><br></p>", 7));
  await setup();
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "写{Enter}");
  const html = "<p>Hi Lena</p>";
  emit({
    kind: "tool_call",
    call: { id: "c1", name: "update_draft", args: JSON.stringify({ html }) },
  });
  expect(await screen.findByRole("region", { name: "正文" })).toHaveTextContent("Hi Lena");
  const ping = {
    ...pending,
    id: 5,
    callId: "p1",
    tool: "plugin_netty_ping",
    args: "{}",
    draftEdit: false,
  };
  emit({
    kind: "tool_call",
    call: { id: "p1", name: "plugin_netty_ping", args: "{}" },
  });
  emit({
    kind: "interrupted",
    interrupts: [{ id: "p1", name: "plugin_netty_ping", args: "{}" }],
    approvals: [ping],
    ends: true,
  });
  await waitFor(() => expect(api.latest).toHaveBeenCalled());
  fireEvent.click(await screen.findByRole("button", { name: "允许" }));
  await waitFor(() => expect(api.decide).toHaveBeenCalledWith(5, true));
  emit({ kind: "text", text: "继续" }); // the resumed run streams
  expect(await screen.findByText("助手正在写入正文，暂时不能编辑")).toBeInTheDocument();
  expect(screen.getByRole("region", { name: "正文" })).not.toHaveTextContent("Hi Lena");
});

test("reload skips a local edit", async () => {
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 9));
  await setup();
  const b = await body();
  await userEvent.type(b, "！"); // not saved yet
  emit({ kind: "done" });
  await waitFor(() => expect(api.latest).toHaveBeenCalled());
  await act(async () => {});
  expect(b).toHaveValue("正文！");
  expect(screen.queryByText("已应用到正文")).toBeNull();
});

test("reload: the newest read wins", async () => {
  const reads: ((s: ComposeState) => void)[] = [];
  vi.mocked(api.latest).mockImplementation(() => new Promise((r) => reads.push(r)));
  await setup();
  emit({ kind: "done" });
  emit({ run: 8, kind: "done" });
  await waitFor(() => expect(reads).toHaveLength(2));
  await act(async () => reads[1](latest("新的", 9)));
  await act(async () => reads[0](latest("旧的", 11))); // an older read, answered later
  expect(await body()).toHaveValue("新的");
});

test("a failed reload offers 重试", async () => {
  vi.mocked(api.latest).mockRejectedValueOnce(new Error("x"));
  await setup();
  emit({ kind: "done" });
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 9));
  fireEvent.click(await screen.findByRole("button", { name: "重试" }));
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
});

test("applied, then undo adopts the body; no reload overwrites it", async () => {
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 9));
  vi.mocked(api.undo).mockResolvedValue(change("正文", 10));
  await setup();
  emit({ kind: "done" });
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
  expect(await body()).toHaveValue("Wit 写的");
  fireEvent.click(screen.getByRole("button", { name: "撤销" }));
  await waitFor(() => expect(api.undo).toHaveBeenCalled());
  await waitFor(async () => expect(await body()).toHaveValue("正文"));
  expect(screen.queryByText("已应用到正文")).toBeNull();
  emit({ kind: "done" }); // a later read of the draft before the undo
  await waitFor(() => expect(api.latest).toHaveBeenCalledTimes(2));
  await act(async () => {});
  expect(await body()).toHaveValue("正文");
});

test("⌘K saves first, then rewrites the selection of the text saved", async () => {
  vi.mocked(api.rewrite).mockResolvedValue({
    run: 9,
    revision: 8,
    conflict: false,
    conversation: 0,
    turn: "9",
  });
  await setup();
  const b = (await body()) as HTMLTextAreaElement;
  await userEvent.clear(b);
  await userEvent.type(b, "Hello world");
  b.setSelectionRange(6, 11);
  fireEvent.keyDown(b, { key: "k", metaKey: true });
  expect(screen.getByText(/^(⌘K|Ctrl\+K) · 只修改选中的这一段$/)).toBeInTheDocument();
  await userEvent.type(screen.getByRole("textbox", { name: "修改选中的内容" }), "更正式{Enter}");
  await waitFor(() => expect(api.rewrite).toHaveBeenCalled());
  const [rev, txt, start, end, instr] = vi.mocked(api.rewrite).mock.calls[0];
  expect(vi.mocked(api.save).mock.invocationCallOrder[0]).toBeLessThan(
    vi.mocked(api.rewrite).mock.invocationCallOrder[0],
  );
  expect(vi.mocked(api.save).mock.calls.at(-1)?.[0].body).toBe("Hello world");
  expect([rev, instr]).toEqual([8, "更正式"]);
  expect(txt.slice(start, end)).toBe("world");
  await waitFor(() => expect(b).toHaveAttribute("readonly")); // the ⌘K run locks the body
  vi.mocked(api.latest).mockResolvedValue(latest("Hello world", 8));
  emit({ run: 9, conversation: 3, kind: "done" });
  await waitFor(() => expect(b).not.toHaveAttribute("readonly"));
  expect(api.follow).toHaveBeenCalledTimes(2); // the panel follows the draft's conversation again
});

test("after a ⌘K run, free input in the panel runs Ask", async () => {
  vi.mocked(api.rewrite).mockResolvedValue({
    run: 9,
    revision: 8,
    conflict: false,
    conversation: 0,
    turn: "9",
  });
  vi.mocked(api.ask).mockResolvedValue(rs(10));
  await setup();
  const b = (await body()) as HTMLTextAreaElement;
  await userEvent.clear(b);
  await userEvent.type(b, "Hello world");
  b.setSelectionRange(6, 11);
  fireEvent.keyDown(b, { key: "k", metaKey: true });
  await userEvent.type(screen.getByRole("textbox", { name: "修改选中的内容" }), "更正式{Enter}");
  await waitFor(() => expect(api.rewrite).toHaveBeenCalledTimes(1));
  vi.mocked(api.latest).mockResolvedValue(latest("Hello world", 8));
  emit({ run: 9, conversation: 3, kind: "done" });
  await waitFor(() => expect(b).not.toHaveAttribute("readonly"));
  await userEvent.type(
    screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }),
    "更正式{Enter}",
  );
  await waitFor(() => expect(api.ask).toHaveBeenCalledWith("更正式", [], "", "", zone));
  expect(api.rewrite).toHaveBeenCalledTimes(1);
});

test("what is queued and typed during a ⌘K run outlives the panel's remount: the queue is asked", async () => {
  vi.mocked(api.rewrite).mockResolvedValue({
    run: 9,
    revision: 8,
    conflict: false,
    conversation: 0,
    turn: "9",
  });
  vi.mocked(api.ask).mockResolvedValue(rs(10));
  await setup();
  const b = (await body()) as HTMLTextAreaElement;
  await userEvent.clear(b);
  await userEvent.type(b, "Hello world");
  b.setSelectionRange(6, 11);
  fireEvent.keyDown(b, { key: "k", metaKey: true });
  await userEvent.type(screen.getByRole("textbox", { name: "修改选中的内容" }), "更正式{Enter}");
  await waitFor(() => expect(b).toHaveAttribute("readonly"));
  const panelInput = () => screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" });
  await userEvent.type(panelInput(), "然后加署名{Enter}");
  await userEvent.type(panelInput(), "还没写完");
  expect(api.ask).not.toHaveBeenCalled();
  vi.mocked(api.latest).mockResolvedValue(latest("Hello world", 8));
  emit({ run: 9, conversation: 3, kind: "done" });
  await waitFor(() => expect(api.follow).toHaveBeenCalledTimes(2)); // the panel remounts
  await waitFor(() => expect(api.ask).toHaveBeenCalledWith("然后加署名", [], "", "", zone));
  expect(panelInput()).toHaveValue("还没写完");
});

test("⌘K goes to Wit only with a model and unlocked; else the link popover", async () => {
  await setup();
  expect(await body()).toHaveAttribute("data-cmdk", "true");
  vi.mocked(api.ask).mockResolvedValue(rs(7));
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "x{Enter}");
  await waitFor(async () => expect(await body()).toHaveAttribute("data-cmdk", "false"));
});

test("⌘K in the translate-only panel keeps the link popover: there is nothing to ask", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, wit: { ...state.wit, translateOnly: true } });
  render(<ComposePage />);
  expect(await body()).toHaveAttribute("data-cmdk", "false");
  expect(await body()).toHaveAttribute("placeholder", ""); // nothing to tell Wit on the right
});

test("⌘K without a model keeps the link popover", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, wit: { ...state.wit, enabled: false } });
  render(<ComposePage />);
  expect(await body()).toHaveAttribute("data-cmdk", "false");
});

test("a tool's approval is decided in the panel; the run it resumes streams there", async () => {
  const ping = (id: number, callId: string): Approval => ({
    ...pending,
    id,
    callId,
    tool: "plugin_netty_ping",
    args: "{}",
    draftEdit: false,
  });
  vi.mocked(api.decide).mockResolvedValue(change("正文", 7));
  vi.mocked(api.decideAll).mockResolvedValue(change("正文", 7));
  vi.mocked(api.latest).mockResolvedValue(latest("正文", 7));
  await setup({
    ...withPending,
    messages: [
      withPending.messages[0],
      {
        ...withPending.messages[1],
        reasoning: "",
        quoted: [],
        calls: [
          { id: "p1", name: "plugin_netty_ping", args: "{}" },
          { id: "p2", name: "plugin_netty_ping", args: "{}" },
          { id: "p3", name: "plugin_netty_ping", args: "{}" },
        ],
      },
    ],
    approvals: [ping(5, "p1"), ping(6, "p2"), ping(8, "p3")],
  });
  expect(screen.getAllByText("Wit 想要：plugin_netty_ping")).toHaveLength(3);
  expect(screen.queryByRole("region", { name: "正文修订" })).toBeNull(); // not a draft edit
  fireEvent.click(screen.getAllByRole("button", { name: "拒绝" })[0]);
  await waitFor(() => expect(api.decide).toHaveBeenCalledWith(5, false));
  await waitFor(() => expect(screen.getAllByText("Wit 想要：plugin_netty_ping")).toHaveLength(2));
  fireEvent.click(screen.getAllByRole("button", { name: "全部允许" })[0]);
  await waitFor(() => expect(api.decideAll).toHaveBeenCalledWith(7, true));
  await waitFor(() => expect(screen.queryByText("Wit 想要：plugin_netty_ping")).toBeNull());
  emit({ kind: "text", text: "都发出去了。" });
  emit({ kind: "done" });
  expect(await screen.findByText("都发出去了。")).toBeInTheDocument();
  // the next question can start: nothing waits
  vi.mocked(api.ask).mockResolvedValue(rs(9));
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "再来{Enter}");
  await waitFor(() => expect(api.ask).toHaveBeenCalledWith("再来", [], "", "", zone));
});

test("Stop while ⌘K starts stops its run once Rewrite returns it, never another run", async () => {
  let started!: (r: RunStart) => void;
  vi.mocked(api.rewrite).mockReturnValue(new Promise((r) => (started = r)));
  await setup();
  const b = (await body()) as HTMLTextAreaElement;
  b.setSelectionRange(0, 2);
  fireEvent.keyDown(b, { key: "k", metaKey: true });
  await userEvent.type(screen.getByRole("textbox", { name: "修改选中的内容" }), "更正式{Enter}");
  await waitFor(() => expect(api.rewrite).toHaveBeenCalled());
  fireEvent.click(await screen.findByRole("button", { name: "停止" }));
  await act(async () => {});
  expect(api.stop).not.toHaveBeenCalled();
  await act(async () =>
    started({ run: 9, revision: 7, conflict: false, conversation: 0, turn: "9" }),
  );
  await waitFor(() => expect(api.stop).toHaveBeenCalledWith(9));
  expect(api.stop).toHaveBeenCalledTimes(1);
  vi.mocked(api.latest).mockResolvedValue(latest("正文", 7));
  emit({ run: 9, conversation: 3, kind: "error", error: "" });
  await waitFor(() => expect(b).not.toHaveAttribute("readonly"));
  // the intent is spent: the next ⌘K run is not stopped
  vi.mocked(api.rewrite).mockResolvedValue({
    run: 10,
    revision: 7,
    conflict: false,
    conversation: 0,
    turn: "9",
  });
  const b2 = (await body()) as HTMLTextAreaElement;
  b2.setSelectionRange(0, 2);
  fireEvent.keyDown(b2, { key: "k", metaKey: true });
  await userEvent.type(screen.getByRole("textbox", { name: "修改选中的内容" }), "再改{Enter}");
  await waitFor(() => expect(api.rewrite).toHaveBeenCalledTimes(2));
  await act(async () => {});
  expect(api.stop).toHaveBeenCalledTimes(1);
});

test("a run ending while its start's save is in flight reloads the body once the saver is idle", async () => {
  let started!: (r: RunStart) => void;
  vi.mocked(api.ask).mockReturnValue(new Promise((r) => (started = r)));
  vi.mocked(api.latest).mockResolvedValue(latest("Wit 写的", 9));
  await setup();
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "写{Enter}");
  await waitFor(() => expect(api.ask).toHaveBeenCalled());
  emit({ kind: "done" }); // a first generation, applied at once: the run is over before Ask returns
  await waitFor(() => expect(api.latest).toHaveBeenCalled());
  await act(async () => {});
  expect(await body()).toHaveValue("正文"); // skipped: the saver is busy
  await act(async () => started(rs(7)));
  await waitFor(async () => expect(await body()).toHaveValue("Wit 写的"));
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
});

test("全部允许 on a run with a tool's call and a body edit settles both: the edit applies, Wit unlocks", async () => {
  const ping: Approval = {
    ...pending,
    id: 5,
    callId: "p1",
    tool: "plugin_netty_ping",
    args: "{}",
    draftEdit: false,
  };
  vi.mocked(api.decideAll).mockResolvedValue(change("<p>Hi Ann and more</p>", 9));
  vi.mocked(api.latest).mockResolvedValue(latest("<p>Hi Ann and more</p>", 9));
  await setup({
    ...withPending,
    messages: [
      withPending.messages[0],
      {
        ...withPending.messages[1],
        reasoning: "",
        quoted: [],
        calls: [
          { id: "c1", name: "update_draft", args: "{}" },
          { id: "p1", name: "plugin_netty_ping", args: "{}" },
        ],
      },
    ],
    approvals: [pending, ping],
  });
  await screen.findByRole("region", { name: "正文修订" });
  fireEvent.click(screen.getByRole("button", { name: "全部允许" }));
  await waitFor(() => expect(api.decideAll).toHaveBeenCalledWith(7, true));
  await waitFor(() => expect(screen.queryByRole("region", { name: "正文修订" })).toBeNull());
  emit({ kind: "text", text: "都好了。" });
  emit({ kind: "done" });
  expect(await screen.findByText("都好了。")).toBeInTheDocument();
  const b = await body();
  expect(b).toHaveValue("<p>Hi Ann and more</p>");
  await waitFor(() => expect(b).not.toHaveAttribute("readonly"));
  expect(await screen.findByText("已应用到正文")).toBeInTheDocument();
  vi.mocked(api.ask).mockResolvedValue(rs(9));
  await userEvent.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "再来{Enter}");
  await waitFor(() => expect(api.ask).toHaveBeenCalledWith("再来", [], "", "", zone));
});

test("a run's end drops its body edits no longer waiting", async () => {
  vi.mocked(api.latest).mockResolvedValue(latest("正文", 7));
  await setup(withPending);
  await screen.findByRole("region", { name: "正文修订" });
  emit({ kind: "error", error: "" }); // decided elsewhere, or cancelled: the run is over
  await waitFor(() => expect(screen.queryByRole("region", { name: "正文修订" })).toBeNull());
  await waitFor(async () => expect(await body()).not.toHaveAttribute("readonly"));
});

test("links go through the host's openLink (ComposePage.openLink)", async () => {
  const user = userEvent.setup();
  vi.mocked(api.openLink).mockResolvedValue();
  await setup({
    ...empty,
    messages: [
      {
        id: "q0",
        role: "user",
        text: "Q",
        reasoning: "",
        quoted: [],
        calls: [],
        results: [],
        citations: [],
        runs: [7],
        elapsed: 0,
      },
      {
        id: "a1",
        role: "assistant",
        text: "[b](mailto:x@y.z)",
        reasoning: "",
        quoted: [],
        calls: [],
        results: [],
        citations: [],
        runs: [7],
        elapsed: 0,
      },
    ],
  });
  await user.click(await screen.findByText("b"));
  await user.click(await screen.findByRole("button", { name: "打开" }));
  expect(api.openLink).toHaveBeenCalledWith("mailto:x@y.z");
});

afterEach(() => vi.unstubAllGlobals());

test("a language change keeps the draft and the panel's unsent question", async () => {
  let change: (p: { locale: string; dir: string }) => void = () => {};
  vi.stubGlobal("mygo", {
    locale: "zh-Hans",
    on: (name: string, listener: typeof change) => {
      if (name === "mygo:locale") change = listener; // not the page's other events (file drops)
      return () => {};
    },
  });
  await setup();
  fireEvent.change(await body(), { target: { value: "unsaved draft" } });
  const question = screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" });
  fireEvent.change(question, { target: { value: "unsent question" } });
  act(() => change({ locale: "en", dir: "ltr" }));
  expect(await screen.findByRole("textbox", { name: "Message body" })).toHaveValue("unsaved draft");
  await waitFor(() => expect(api.follow).toHaveBeenCalledOnce());
  expect(question).toBeInTheDocument();
  expect(question).toHaveValue("unsent question");
});

test("the panel picks the conversation's model as the Wit page does: the next Ask runs on it", async () => {
  vi.mocked(api.models).mockResolvedValue([
    { ref: "a/sonnet", service: "A", name: "sonnet", default: true },
    { ref: "b/gpt", service: "B", name: "gpt", default: false },
  ]);
  vi.mocked(api.ask).mockResolvedValue(rs(10));
  vi.mocked(api.load).mockResolvedValue({ ...state, wit: { ...state.wit, model: "sonnet" } });
  await setup();
  const user = userEvent.setup();
  await user.click(screen.getByTitle("选择模型"));
  await user.click(await screen.findByRole("menuitemradio", { name: "gpt" }));
  await user.type(screen.getByRole("textbox", { name: "告诉 Wit 你想怎么回" }), "改短{Enter}");
  await waitFor(() => expect(api.ask).toHaveBeenCalledWith("改短", [], "b/gpt", "", zone));
});

test("a question in the panel is answered there; the resumed run streams on its answer", async () => {
  const args = JSON.stringify({
    questions: [
      {
        question: "Which tone?",
        header: "Tone",
        multiSelect: false,
        options: [
          { label: "Formal", description: "Polite" },
          { label: "Casual", description: "Friendly" },
        ],
      },
    ],
  });
  const question: Approval = {
    ...pending,
    callId: "q1",
    tool: "ask_user_question",
    summary: "Which tone?",
    args,
    draftEdit: false,
  };
  const [ask, said] = withPending.messages;
  vi.mocked(api.answer).mockResolvedValue(change("正文", 7));
  await setup({
    ...withPending,
    messages: [ask, { ...said, calls: [{ id: "q1", name: "ask_user_question", args }] }],
    approvals: [question],
  });
  const user = userEvent.setup();
  expect(await screen.findByText("Wit 想问你")).toBeInTheDocument();
  expect(screen.queryByRole("region", { name: "正文修订" })).toBeNull();
  await user.click(screen.getByRole("radio", { name: /Formal/ }));
  await user.click(screen.getByRole("button", { name: "提交" }));
  await waitFor(() => expect(api.answer).toHaveBeenCalledWith(4, 0, [["Formal"]]));
  expect(api.decide).not.toHaveBeenCalled();
  emit({ kind: "text", text: "按正式的语气写好了。" });
  emit({ kind: "done" });
  expect(await screen.findByText("按正式的语气写好了。")).toBeInTheDocument();
  expect(screen.queryByText("Wit 想问你")).toBeNull();
});

test("调整 on the panel card sets the proposal aside unapplied and asks Wit what to change", async () => {
  vi.mocked(api.decide).mockResolvedValue(change("正文", 9));
  vi.mocked(api.latest).mockResolvedValue(latest("正文", 9));
  vi.mocked(api.ask).mockResolvedValue(rs(8));
  await setup(withPending);
  await screen.findByRole("region", { name: "正文修订" });
  // the card's header (its tool's name), not the panel's own 调整
  const card = screen.getByText("update_draft").parentElement as HTMLElement;
  fireEvent.click(within(card).getByRole("button", { name: "调整" }));
  await userEvent.type(screen.getByPlaceholderText("这份提案要怎么改？"), "第二句短一点{Enter}");
  await waitFor(() => expect(api.decide).toHaveBeenCalledWith(4, false));
  expect(api.decide).not.toHaveBeenCalledWith(4, true);
  emit({ kind: "done" });
  await waitFor(() => expect(api.ask).toHaveBeenCalledWith("第二句短一点", [], "", "", zone));
  expect(await body()).toHaveValue("正文");
});

test.each([
  ["partial", "done", "已接受提案。"],
  ["initial", "done", "草稿已写好。"],
  ["no_change", "done", "草稿没有改动。"],
  ["partial", "rejected", "已放弃提案。"],
])(
  "a settled %s edit (%s) says so on its answer, from the saved approval",
  async (summary, st, line) => {
    await setup({ ...withPending, approvals: [{ ...pending, summary, state: st }] });
    expect(await screen.findByRole("status")).toHaveTextContent(line);
  },
);

test.each([
  ["a skill's", { ...pending, callId: "skill" }],
  ["a ⌘K", { ...pending, tool: "update_selection" }],
])("%s proposal has no 调整: the history a follow-up runs on does not hold it", async (_, a) => {
  await setup({ ...withPending, approvals: [a] });
  await screen.findByRole("region", { name: "正文修订" });
  const card = (await screen.findByText(a.tool)).parentElement as HTMLElement;
  expect(within(card).queryByRole("button", { name: "调整" })).toBeNull();
});

test("a reload shows the recipients and attachments changed behind the window", async () => {
  vi.mocked(api.latest).mockResolvedValue({
    ...latest("Wit 写的", 9),
    bcc: ["eve@x.com"],
    attachments: [{ id: 3, filename: "plan.pdf", size: 10 }],
  });
  await setup();
  emit({ kind: "done" });
  expect(await screen.findByRole("button", { name: "移除 eve@x.com" })).toBeInTheDocument();
  expect(screen.getByText("plan.pdf")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull(); // nothing was being typed
});

test("the saver takes a reload's revision only once its recipients and account show", async () => {
  vi.mocked(api.latest).mockResolvedValue({
    ...latest("Wit 写的", 9),
    accounts: [...state.accounts, { id: 2, email: "new@x.com", identities: [] }], // added since the window opened
    from: 2,
    bcc: ["eve@x.com"],
  });
  let shown: [boolean, string | null] | undefined;
  atLatest.f = () => {
    shown = [
      !!screen.queryByRole("button", { name: "移除 eve@x.com" }),
      screen.getByRole("button", { name: "发件账户" }).textContent,
    ];
  };
  await setup();
  emit({ kind: "done" });
  await waitFor(() => expect(shown).toEqual([true, "new@x.com"]));
  atLatest.f = undefined;
});

test("a row being typed in stays open when a reload empties it", async () => {
  vi.mocked(api.load).mockResolvedValue({ ...state, cc: ["cat@x.com"] });
  await setup();
  const cc = screen.getByRole("combobox", { name: "抄送" });
  await userEvent.type(cc, "dan@x.com");
  vi.mocked(api.latest).mockResolvedValue({ ...latest("Wit 写的", 9), cc: [] });
  emit({ kind: "done" });
  expect(await screen.findByRole("alert")).toHaveTextContent("收件人已在别处被修改");
  expect(screen.queryByRole("button", { name: "移除 cat@x.com" })).toBeNull();
  expect(screen.getByRole("combobox", { name: "抄送" })).toHaveValue("dan@x.com");
});

test("an address being typed survives a reload that changes the recipients, and the clash shows", async () => {
  await setup();
  const to = screen.getByRole("combobox", { name: "收件人" });
  await userEvent.type(to, "bob@x.com");
  vi.mocked(api.latest).mockResolvedValue({ ...latest("Wit 写的", 9), to: ["ann@x.com"] });
  emit({ kind: "done" });
  expect(await screen.findByRole("button", { name: "移除 ann@x.com" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "移除 a@x.com" })).toBeNull();
  expect(to).toHaveValue("bob@x.com");
  expect(screen.getByRole("alert")).toHaveTextContent("收件人已在别处被修改");
  await userEvent.type(to, "{Enter}");
  expect(screen.getByRole("button", { name: "移除 bob@x.com" })).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});
