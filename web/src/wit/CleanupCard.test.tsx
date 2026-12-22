import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import type { CleanupCard as Card } from "@/mygo";
import { makeT } from "@/shared/i18n";
import { type CleanupApi, CleanupCard, formatBytes } from "./CleanupCard";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const t = makeT("zh-Hans");
const MB = 1 << 20;

const list = (o: Partial<Card> = {}): Card => ({
  id: 12,
  source: "wit",
  reason: "<b>旧</b>的通知邮件",
  messages: 4,
  bytes: 7 * MB,
  state: "open",
  groups: [
    {
      kind: "suggested",
      sender: "digest@medium.com",
      name: "Medium Daily Digest",
      protected: "",
      messages: 2,
      bytes: 3 * MB,
      items: [
        { id: 1, bytes: 2 * MB, checked: true },
        { id: 2, bytes: MB, checked: true },
      ],
    },
    {
      kind: "maybe",
      sender: "hi@producthunt.com",
      name: "",
      protected: "",
      messages: 1,
      bytes: MB,
      items: [{ id: 3, bytes: MB, checked: false }],
    },
    {
      kind: "protected",
      sender: "",
      name: "",
      protected: "starred",
      messages: 1,
      bytes: 3 * MB,
      items: [{ id: 4, bytes: 3 * MB, checked: false }],
    },
  ],
  ...o,
});

const setup = (l: Card, o: Partial<CleanupApi> = {}) => {
  const api: CleanupApi = {
    load: vi.fn().mockResolvedValue(l),
    confirm: vi
      .fn()
      .mockResolvedValue({ batch: 9, messages: 2, bytes: 3 * MB, due: Date.now() + 10_000 }),
    undo: vi.fn().mockResolvedValue({ restored: 1, changed: 0, gone: 1 }),
    ...o,
  };
  render(<CleanupCard id={12} api={api} fallback={<span>工具行</span>} t={t} />);
  return api;
};

const box = (name: string) => screen.getByRole("checkbox", { name });

test("formatBytes reads as the settings' sizes", () => {
  expect(formatBytes(512)).toBe("512 B");
  expect(formatBytes(1536)).toBe("1.5 KB");
  expect(formatBytes(1.9 * 1024 * MB)).toBe("1.9 GB");
});

test("suggested mail starts checked, maybe and protected unchecked; the AI's reason is plain text", async () => {
  setup(list());
  expect(await screen.findByText("删除邮件")).toBeInTheDocument();
  expect(screen.getByText("待确认")).toBeInTheDocument();
  expect(box("Medium Daily Digest")).toHaveAttribute("aria-checked", "true");
  expect(box("hi@producthunt.com")).toHaveAttribute("aria-checked", "false");
  expect(box("已加星标")).toHaveAttribute("aria-checked", "false");
  expect(box("建议删除")).toHaveAttribute("aria-checked", "true");
  expect(box("受保护的邮件")).toHaveAttribute("aria-checked", "false");
  expect(screen.getByText("AI 给的理由")).toBeInTheDocument();
  expect(screen.getByText("<b>旧</b>的通知邮件")).toBeInTheDocument();
  expect(screen.getByText("全选 · 已选 2 封邮件，可腾出 3.0 MB")).toBeInTheDocument();
  const sug = screen.getByRole("region", { name: "建议删除" });
  expect(within(sug).getByText("1 个发件人 · 2 封邮件 · 3.0 MB")).toBeInTheDocument();
  expect(within(sug).getByText("2 封邮件 · 3.0 MB · digest@medium.com")).toBeInTheDocument();
  expect(screen.getByText("AI 删不了这些邮件，你勾上才会删除")).toBeInTheDocument();
  expect(screen.getByText("立即永久删除，不能撤销")).toBeInTheDocument();
});

test("toggling senders changes what Delete deletes, exactly the checked ids", async () => {
  const user = userEvent.setup();
  const api = setup(list());
  await screen.findByText("删除邮件");
  await user.click(box("已加星标"));
  await user.click(box("Medium Daily Digest"));
  expect(box("全选 · 已选 1 封邮件，可腾出 3.0 MB")).toHaveAttribute("aria-checked", "mixed");
  await user.click(screen.getByRole("button", { name: "删除 1 封邮件" }));
  expect(api.confirm).toHaveBeenCalledWith(12, [4]);
  expect(await screen.findByText("已永久删除 2 封邮件（3.0 MB）")).toBeInTheDocument();
});

test("nothing checked: Delete is off; Cancel folds the card", async () => {
  const user = userEvent.setup();
  const api = setup(list());
  await screen.findByText("删除邮件");
  await user.click(box("建议删除"));
  expect(screen.getByRole("button", { name: "删除 0 封邮件" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "取消" }));
  expect(screen.getByText("已取消，没有删除任何邮件")).toBeInTheDocument();
  expect(api.confirm).not.toHaveBeenCalled();
});

test("undo takes the confirm back while it may, and says what it could not", async () => {
  const user = userEvent.setup();
  const api = setup(list());
  await screen.findByText("删除邮件");
  await user.click(screen.getByRole("button", { name: "删除 2 封邮件" }));
  await user.click(await screen.findByRole("button", { name: "撤销" }));
  expect(api.undo).toHaveBeenCalledWith(9);
  expect(
    await screen.findByText("已撤销 1 封邮件 · 1 封邮件已最终删除，找不回来了"),
  ).toBeInTheDocument();
});

test("the undo button goes once its time passes", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  setup(list());
  await screen.findByText("删除邮件");
  await user.click(screen.getByRole("button", { name: "删除 2 封邮件" }));
  await screen.findByRole("button", { name: "撤销" });
  await act(() => vi.advanceTimersByTimeAsync(10_001));
  expect(screen.queryByRole("button", { name: "撤销" })).toBeNull();
  expect(screen.getByText("已永久删除 2 封邮件（3.0 MB）")).toBeInTheDocument();
});

test("an expired, confirmed or empty list says so; one that fails to load is the call's line", async () => {
  setup(list({ state: "expired" }));
  expect(
    await screen.findByText("这张清理清单已过期（24 小时内有效），让 AI 重新列一张吧。"),
  ).toBeInTheDocument();
  cleanup();
  setup(list({ state: "confirmed" }));
  expect(await screen.findByText("这张清理清单已经确认过了。")).toBeInTheDocument();
  cleanup();
  setup(list({ groups: [] }));
  expect(await screen.findByText("清单里的邮件都已移走或删除。")).toBeInTheDocument();
  cleanup();
  setup(list(), { load: vi.fn().mockRejectedValue(new Error("x")) });
  expect(await screen.findByText("工具行")).toBeInTheDocument();
});

test("a failed confirm shows the list as it is now", async () => {
  const user = userEvent.setup();
  const load = vi
    .fn()
    .mockResolvedValueOnce(list())
    .mockResolvedValueOnce(list({ state: "expired" }));
  setup(list(), { load, confirm: vi.fn().mockRejectedValue(new Error("expired")) });
  await screen.findByText("删除邮件");
  await user.click(screen.getByRole("button", { name: "删除 2 封邮件" }));
  expect(
    await screen.findByText("这张清理清单已过期（24 小时内有效），让 AI 重新列一张吧。"),
  ).toBeInTheDocument();
});
