import { act, cleanup, render, screen } from "@testing-library/react";
import { PlainEditor } from "./PlainEditor";

const t = (k: string) => (k === "compose.body" ? "body" : k);

// jsdom lays nothing out: each test sets the area's width and its text's height.
let observers: ResizeObserverCallback[] = [];
let scrollHeight = 0;
let clientWidth = 0;

beforeEach(() => {
  observers = [];
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(cb: ResizeObserverCallback) {
        observers.push(cb);
      }
      observe() {}
      disconnect() {}
    },
  );
  vi.spyOn(HTMLTextAreaElement.prototype, "scrollHeight", "get").mockImplementation(
    () => scrollHeight,
  );
  vi.spyOn(HTMLTextAreaElement.prototype, "clientWidth", "get").mockImplementation(
    () => clientWidth,
  );
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const resized = () =>
  act(() => {
    for (const cb of observers) cb([], {} as ResizeObserver);
  });

test("grows with its text when it gets narrower", async () => {
  clientWidth = 600;
  scrollHeight = 300;
  render(
    <PlainEditor initial="<p>long</p>" readOnly={false} placeholder="" onChange={() => {}} t={t} />,
  );
  await act(async () => {}); // document.fonts.ready, where the page has it
  const area = screen.getByLabelText("body");
  expect(area.style.height).toBe("300px");

  // The Wit panel opens: the same text wraps into more lines.
  clientWidth = 400;
  scrollHeight = 480;
  resized();
  expect(area.style.height).toBe("480px");
});

test("leaves its height alone when only the height changed", async () => {
  clientWidth = 600;
  scrollHeight = 300;
  render(
    <PlainEditor initial="<p>long</p>" readOnly={false} placeholder="" onChange={() => {}} t={t} />,
  );
  await act(async () => {}); // document.fonts.ready, where the page has it
  const area = screen.getByLabelText("body");
  scrollHeight = 999;
  resized();
  expect(area.style.height).toBe("300px");
});
