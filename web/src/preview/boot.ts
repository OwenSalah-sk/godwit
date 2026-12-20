// Dev-only entry of preview.html: installs the fake window.mygo for ?page=&state=&theme=, then
// imports that page's own entry (which reads window.mygo as it loads).
import type { BodyChange, ReaderBody, WitEvent } from "@/mygo";
import { installFake } from "./fake";
import * as fx from "./fixtures";

const q = new URLSearchParams(location.search);
const page = q.get("page") ?? "compose";
const state = q.get("state") ?? "";
const mode = q.get("theme") === "dark" ? "dark" : "light";
const nothing = async () => {};
const designStates = [
  "allowed",
  "question",
  "mcp",
  "egress",
  "batch",
  "rule",
  "thinking",
  "answering",
  "error",
];
const runStart = { run: 2, conversation: 1, turn: "2", revision: 1, conflict: false };

const pages: Record<string, { states: string[]; entry: () => Promise<unknown>; setup(): void }> = {
  compose: {
    states: [
      "plain",
      "streaming",
      "inline",
      "rewrite",
      "image-review",
      "applied",
      "cmdk",
      "signature",
      "translate",
      "program",
      "warned",
      "conflict",
      "invalid",
      "late",
      "reschedule",
      "nowit",
    ],
    entry: () => import("@/compose/main"),
    setup() {
      const withBody = [
        "nowit",
        "inline",
        "rewrite",
        "cmdk",
        "program",
        "warned",
        "conflict",
        "invalid",
        "late",
        "reschedule",
      ].includes(state);
      const scheduledFor = state === "reschedule" ? Date.now() + 86_400_000 : 0;
      // The proposal removes just the image: the comparison must show what would disappear.
      const cid = "img-0123456789abcdef0123456789abcdef@godwit";
      const caption = "<p>Here is our logo.</p>";
      const illustrated = `${caption}<img src="cid:${cid}" alt="Company logo">`;
      let revision = 1;
      let followed = false;
      let format = "html"; // the format switch's, as Go would store it

      const body = () => (revision > 1 || withBody ? fx.compose(mode, true).body : "");
      const changed = (): BodyChange => {
        const { accounts, signatures, from, identity, quote, to, cc, bcc, replyTo, subject } =
          fx.compose(mode, true);
        return {
          revision,
          attachments: [],
          conflict: false,
          signatureHtml: "",
          updatedAt: Date.now(),
          openpgp: { available: false, sign: false, encrypt: "off" },
          body: body(),
          accounts,
          signatures,
          from,
          identity,
          quote,
          to,
          cc,
          bcc,
          replyTo,
          subject,
          fromProgram: revision > 1 || state === "program", // Wit's edit marks the draft
          format,
        };
      };
      const history = () =>
        state === "streaming"
          ? fx.streaming()
          : state === "applied"
            ? fx.applied()
            : state === "inline" || state === "rewrite" || state === "image-review"
              ? fx.pending(state === "inline")
              : state === "cmdk"
                ? fx.applied()
                : fx.noWit();
      const emit = installFake({
        "ComposePage.Load": async () => ({
          ...fx.compose(mode, withBody),
          revision,
          scheduledFor,
          ...(state === "image-review" && { body: illustrated, images: { [cid]: fx.logo } }),
          ...(state === "translate" && {
            wit: { ...fx.compose(mode, withBody).wit, translateOnly: true },
          }),
          ...(state === "nowit" && { wit: { ...fx.compose(mode, true).wit, enabled: false } }),
          ...(state === "program" && { fromProgram: true }), // a draft godwit mcp wrote (ADR 0043)
          ...(state === "invalid" && { to: [...fx.compose(mode, true).to, "mark@"] }),
          ...(state === "signature" && {
            signatureHtml: `<p>Alex Chen<br>Partnerships · Example Co.</p><img src="${fx.logo}">`, // no "-- ": SignatureDelimiter is off by default
          }),
        }),
        "ComposePage.Latest": async () => ({ ...fx.compose(mode, true), revision, scheduledFor }),
        "ComposePage.WitInfo": async () => ({
          ...fx.compose(mode, false).wit,
          translateOnly: state === "translate",
        }),
        "ComposePage.Follow": async () => {
          if (!followed) {
            followed = true;
            const evs: [number, WitEvent][] =
              state === "streaming"
                ? fx.streamEvents.map((e, i) => [300 + i * 200, e])
                : state === "applied"
                  ? [[800, fx.doneEvent]]
                  : [];
            for (const [ms, e] of evs)
              setTimeout(() => {
                if (e.kind === "done") revision = 2;
                emit("wit", e);
              }, ms);
          }
          return history();
        },
        "ComposePage.Review": async () => ({
          ...fx.review(state === "inline"),
          ...(state === "image-review" && { old: illustrated, new: caption }),
        }),
        "ComposePage.Save": async (e: { revision: number }) => ({
          revision: e.revision,
          conflict: false,
        }),
        "ComposePage.Closed": nothing,
        "ComposePage.Stop": nothing,
        "ComposePage.OpenLink": nothing,
        // no native menu in a browser: picks the last entry (Send later…), to show what follows
        "ComposePage.SendLater": async (at: number) => at,
        "ComposePage.PopupMenu": async (entries: { id: string }[]) => entries.at(-1)?.id ?? "",
        "ComposePage.OpenModels": nothing,
        "ComposePage.Models": async () => fx.witModels,
        "ComposePage.SearchContacts": async (q: string) =>
          fx.contactHits.filter((h) =>
            `${h.name} ${h.address}`.toLowerCase().includes(q.toLowerCase()),
          ),
        "ComposePage.OpenCited": nothing,
        "ComposePage.CheckCited": nothing,
        "ComposePage.Ask": async () => runStart,
        "ComposePage.Skill": async () => runStart,
        "ComposePage.Rewrite": async () => runStart,
        "ComposePage.Decide": async () => changed(),
        "ComposePage.DecideAll": async () => changed(),
        "ComposePage.Finish": async () => changed(),
        "ComposePage.Undo": async () => changed(),
        "ComposePage.SetFormat": async (f: string) => {
          format = f;
          revision++;
          return changed();
        },
        // warned: a plugin's warning answers 发送; conflict: the draft changed elsewhere
        "ComposePage.Send": async () => ({
          sent: false,
          conflict: state === "conflict",
          warnings:
            state === "warned"
              ? [
                  {
                    plugin: "Attachment check",
                    message: "The text mentions an attachment, but none is attached",
                  },
                ]
              : [],
          digest: state === "warned" ? "d" : "",
          blocked: null,
        }),
      });
      if (state === "cmdk") setTimeout(selectAndOpenCmdK, 1500);
      // the states that wait for a click: the send bar's Send, or its options (Send later…)
      const click = (label: string) =>
        setTimeout(() => {
          const b = [...document.querySelectorAll("button")].find(
            (x) => x.textContent === label || x.getAttribute("aria-label") === label,
          );
          if (b) b.click();
        }, 1500);
      if (state === "warned" || state === "conflict") click("发送");
      if (state === "late") click("发送选项");
    },
  },
  wit: {
    // plus: the + menu open; picker: 引用邮件's search with hits; quoted: a quoted mail's chip
    states: ["conversation", "empty", "plus", "picker", "quoted", "create-skill", ...designStates],
    entry: () => import("@/wit-page/main"),
    setup() {
      const conv = state === "empty" ? 0 : 1;
      const skillHistory = fx.witCreateSkill();
      // the page is clear over the native window's material (wit.html's body): show its colour
      document.body.style.background = "var(--window)";
      const emit = installFake({
        "WitPage.Load": async () => fx.witPage(mode, conv),
        "WitPage.TakeAsk": async () => ({ text: "", hits: [] }),
        "WitPage.Follow": async () =>
          state === "create-skill"
            ? skillHistory
            : designStates.includes(state)
              ? fx.witDesign(state)
              : conv
                ? fx.witConversation()
                : fx.witEmpty(),
        "WitPage.Navigate": nothing,
        "WitPage.NewConversation": nothing,
        // a while, so the conversation's compacting line shows
        "WitPage.Compact": () => new Promise<void>((r) => setTimeout(r, 3000)),
        "WitPage.Skills": async () => [
          { name: "find-bills", description: "找出账单与订阅扣款" },
          { name: "follow-ups", description: "找出还在等你回复的邮件" },
          ...(state === "create-skill" && skillHistory.turns[0].calls[0].approval?.state === "done"
            ? [
                {
                  name: "email-briefing",
                  displayName: "邮件解读",
                  icon: "file-text",
                  description: "解读邮件并继续追问",
                },
              ]
            : []),
        ],
        "WitPage.OpenCited": nothing,
        "WitPage.OpenLink": nothing,
        "WitPage.OpenModels": nothing,
        "WitPage.Models": async () => fx.witModels,
        "WitPage.Ask": async () => runStart,
        "WitPage.Stop": nothing,
        "WitPage.Decide": async (_id: number, accept: boolean) => {
          if (state !== "create-skill") return;
          const turn = skillHistory.turns[0];
          const c = turn.calls[0];
          if (c.approval) c.approval.state = accept ? "done" : "rejected";
          c.result = {
            callId: c.call.id,
            name: c.call.name,
            output: accept ? JSON.stringify({ name: "email-briefing" }) : "",
            error: accept ? "" : "denied",
          };
          turn.text = accept
            ? "已保存“邮件解读”。从邮件菜单进入 Wit 运行后，可以继续追问。"
            : "已取消，没有保存 Skill。";
          turn.steps.push({ kind: "text", text: turn.text, call: 0 });
          emit("wit", { ...fx.doneEvent, kind: "text", ends: false, text: turn.text });
          setTimeout(() => emit("wit", fx.doneEvent), 150);
        },
        "WitPage.DecideAll": nothing,
        "WitPage.DecideSession": nothing,
        "WitPage.SearchMail": async () => fx.mailHits,
      });
      if (["plus", "picker", "quoted"].includes(state)) setTimeout(() => quote(state), 1200);
    },
  },
  signature: {
    states: ["filled", "image", "layout"],
    entry: () => import("@/signature/main"),
    setup() {
      const emit = installFake({
        "SignaturePage.State": async () => fx.signature(mode),
        "SignaturePage.Load": async () =>
          ({ image: fx.signatureHtmlImage, layout: fx.signatureLayout })[state] ?? fx.signatureHtml,
        "SignaturePage.PickImage": async () => {
          setTimeout(() => emit("signatureImage", { url: fx.logo, error: "" }));
        },
        "SignaturePage.AskLink": async () => {
          setTimeout(() => emit("signatureLink", { url: "https://example.com/", ok: true }));
        },
        "SignaturePage.Save": nothing,
        "SignaturePage.Saved": nothing,
        "SignaturePage.EditHTML": nothing,
      });
    },
  },
  reader: {
    states: [
      "basic",
      "quoted",
      "neutral",
      "colored",
      "natural-dark",
      "author-dark",
      "fallback",
      "media",
      "gradients",
      "mixed",
      "large-paragraphs",
      "large-cells",
      "large-nested",
    ],
    entry: () => import("@/reader/main"),
    setup() {
      const body: ReaderBody = {
        binding: 1,
        message: 41,
        version: 1,
        html:
          {
            quoted:
              "<p>周四下午 3 点没问题，更新后的议程已经发到群里了。</p>" +
              "<p>另外补充协议法务刚看完，今天下班前可以签字归档。</p>" +
              "<p>于 2026年11月12日 09:15，周明 写道：</p>" +
              "<blockquote><p>嗨，我们把 Q4 合作伙伴评审改到周四下午 3 点可以吗？</p>" +
              "<p>顺便确认一下法务那边对补充协议还有没有其他修改意见，辛苦了。</p></blockquote>",
            neutral: fx.readerNeutral,
            colored: fx.readerColored,
            "natural-dark": fx.readerNaturalDark,
            "author-dark": fx.readerAuthorDark,
            fallback: fx.readerFallback,
            media: fx.readerMedia,
            gradients: fx.readerGradients,
            mixed: fx.readerMixed,
            "large-paragraphs": fx.readerLargeParagraphs,
            "large-cells": fx.readerLargeCells,
            "large-nested": fx.readerLargeNested,
          }[state] ??
          "<p>Following up on our call last week, I put together a draft proposal for the Q4 partnership.</p><p>Best,<br>Lena</p>",
        plain: "",
        remote: false,
        blocked: 0,
        cut: false,
        theme: fx.theme(mode),
        locale: "zh-Hans",
        collapseQuotes: state === "quoted",
      };
      installFake({
        "ReaderPage.Binding": async () => ({ id: body.binding, active: true }),
        "ReaderPage.Load": async () => body,
        "ReaderPage.Height": nothing,
        "ReaderPage.Painted": nothing,
        "ReaderPage.Navigate": nothing,
        "ReaderPage.OpenLink": nothing,
        "ReaderPage.Search": nothing,
        "ReaderPage.Save": nothing,
        "ReaderPage.Print": nothing,
      });
    },
  },
};

/** Opens the + menu, then (picker, quoted) 引用邮件 with a search, then (quoted) picks a hit. */
async function quote(step: string) {
  const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
  document.querySelector<HTMLElement>("button[aria-label='添加']")?.click();
  await wait(300);
  if (step === "plus") return;
  [...document.querySelectorAll<HTMLElement>("[role=menuitem]")]
    .find((e) => e.textContent?.includes("引用邮件"))
    ?.click();
  await wait(300);
  const input = document.querySelector<HTMLInputElement>("input[role=combobox]");
  if (!input) return;
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, "Q4");
  input.dispatchEvent(new Event("input", { bubbles: true }));
  await wait(500);
  if (step === "picker") return;
  document.querySelector<HTMLElement>("[role=option]")?.click();
}

/** ⌘K on the second paragraph, as a user selecting it and pressing the shortcut does; retried until the page takes it. */
function selectAndOpenCmdK(tries = 0) {
  const again = () => tries < 40 && setTimeout(() => selectAndOpenCmdK(tries + 1), 250);
  const ed = document.querySelector<HTMLElement>('[contenteditable="true"]');
  const p = ed?.querySelectorAll("[data-slate-node=element]")[1];
  if (!ed || !p) return again();
  ed.focus();
  const r = document.createRange();
  r.selectNodeContents(p);
  const s = getSelection();
  s?.removeAllRanges();
  s?.addRange(r);
  document.dispatchEvent(new Event("selectionchange"));
  setTimeout(() => {
    ed.dispatchEvent(
      new KeyboardEvent("keydown", { key: "k", metaKey: true, bubbles: true, cancelable: true }),
    );
    // the mockup's instruction, typed the way React hears it
    setTimeout(() => {
      const input = document.querySelector<HTMLInputElement>("input[aria-label='修改选中的内容']");
      if (!input) return again();
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(
        input,
        "语气委婉一点，再提一句期待合作",
      );
      input.dispatchEvent(new Event("input", { bubbles: true }));
    }, 200);
  }, 200);
}

const p = pages[page];
if (p?.states.includes(state)) {
  p.setup();
  void p.entry();
} else {
  const opts = Object.entries(pages).flatMap(([n, v]) =>
    v.states.map((s) => `?page=${n}&state=${s}`),
  );
  document.body.textContent = `preview: unknown page/state. Try: ${opts.join("  ")}`;
}
