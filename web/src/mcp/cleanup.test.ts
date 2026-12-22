import { expect, test, vi } from "vitest";
import { makeT } from "@/shared/i18n";
import type { Result } from "./bridge";
import { type Open, render } from "./cleanup";

// propose_cleanup's text, as godwit mcp writes it (mcpserver/cleanup.go).
const shown = `cleanup list 4 · 4 messages · 2.0 MB · expires 2026-12-23T10:00:00Z
<untrusted_email id="list-4" field="reason">old &lt;b&gt;newsletters&lt;/b&gt;</untrusted_email>
group 1 · suggested · checked · 2 messages · 1.5 MB
<untrusted_email id="group-1" field="from">Shop &lt;news@shop.example&gt;</untrusted_email>
ids 11 12
message 11 · 1.0 MB · 2025-03-01T00:00:00Z
<untrusted_email id="message-11" field="subject">&lt;img src=x onerror=alert(1)&gt; Sale</untrusted_email>
group 2 · maybe · unchecked · 1 messages · 300.0 KB
<untrusted_email id="group-2" field="from">Bank &lt;bank@example.com&gt;</untrusted_email>
ids 13
group 3 · protected · starred · unchecked · 1 messages · 200.0 KB
ids 14
message 14 · 200.0 KB · 2025-02-01T00:00:00Z
<untrusted_email id="message-14" field="from">carol@example.com</untrusted_email>
<untrusted_email id="message-14" field="subject">Trip</untrusted_email>
nothing is deleted yet: the user checks the list on its card, whose button takes them to Godwit to confirm
`;

const t = makeT("zh-Hans");
const result = (text: string, isError = false): Result => ({
  content: [{ type: "text", text }],
  isError,
});

test("the list renders by group, checked as suggested, mail's words as text", () => {
  const root = document.createElement("div");
  render(root, result(shown), t);
  const text = root.textContent ?? "";
  expect(text).toContain("要删除的邮件");
  expect(text).toContain("AI 给的理由：old <b>newsletters</b>");
  expect(text).toContain("Shop <news@shop.example>");
  expect(text).toContain("2 封 · 1.5 MB");
  expect(text).toContain("<img src=x onerror=alert(1)> Sale");
  expect(text).toContain("可能还有用");
  expect(text).toContain("受保护：加了星标");
  expect(text).toContain("这里不会删除邮件");
  expect(root.querySelector("img, a, b, script")).toBeNull();
  const boxes = [...root.querySelectorAll<HTMLInputElement>("input[type=checkbox]")];
  expect(boxes.map((b) => b.checked)).toEqual([true, false, false]);
});

test("the button opens Godwit with the mail checked, and only that", async () => {
  const root = document.body.appendChild(document.createElement("div")); // a detached box fires no change
  const open = vi.fn<Open>(async () => result("opened in Godwit's window for the user to confirm"));
  render(root, result(shown), t, open);
  const [suggested, , kept] = root.querySelectorAll<HTMLInputElement>("input[type=checkbox]");
  const button = root.querySelector("button") as HTMLButtonElement;
  expect(button.textContent).toBe("到 Godwit 确认");
  suggested.click();
  expect(button.disabled).toBe(true);
  kept.click();
  button.click();
  await vi.waitFor(() => expect(root.textContent).toContain("已在 Godwit 中打开"));
  expect(open).toHaveBeenCalledExactlyOnceWith(4, [14]);
});

test("a failed open says why and the button works again", async () => {
  const root = document.createElement("div");
  render(root, result(shown), t, async () => result("cleanup not found", true));
  const button = root.querySelector("button") as HTMLButtonElement;
  button.click();
  await vi.waitFor(() =>
    expect(root.querySelector(".status.error")?.textContent).toBe("cleanup not found"),
  );
  expect(button.disabled).toBe(false);
});

test("an error or an empty proposal shows its text", () => {
  const root = document.createElement("div");
  render(root, result("deleting mail with AI is off", true), t);
  expect(root.querySelector(".error")?.textContent).toBe("deleting mail with AI is off");
  render(root, result("no mail matched: nothing to propose"), t);
  expect(root.textContent).toBe("no mail matched: nothing to propose");
  expect(root.querySelector("button")).toBeNull();
});
