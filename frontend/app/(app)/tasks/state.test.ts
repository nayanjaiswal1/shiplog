import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vite-plus/test";
import { TaskStateChip } from "./state";

const html = (p: Parameters<typeof TaskStateChip>[0]) => renderToStaticMarkup(TaskStateChip(p));

describe("TaskStateChip", () => {
  it("says a queued task waits for a slot only while the runners are full", () => {
    expect(html({ state: "queued", runnersFull: true })).toContain("Waiting for a slot");
    expect(html({ state: "queued" })).toContain("Queued");
  });

  it("keeps every other state's label when the runners are full", () => {
    expect(html({ state: "failed", runnersFull: true })).toContain("Failed");
    expect(html({ state: "ready", runnersFull: true })).toContain("Ready");
  });
});
