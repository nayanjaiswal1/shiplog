import type { TestStep, UiTestRunStatus } from "@/lib/types";

export const RUN_STATUS: Record<UiTestRunStatus, { label: string; className: string }> = {
  queued: { label: "Queued", className: "chip-muted" },
  running: { label: "Running", className: "chip-primary" },
  passed: { label: "Passed", className: "chip-success" },
  failed: { label: "Failed", className: "chip-danger" },
  error: { label: "Could not run", className: "chip-warning" },
};

const q = (s?: string) => `“${s ?? ""}”`;

/** One readable line per recorded step; mirrors stepLabel in backend/internal/agent/replay.go. */
export function stepLabel(s: TestStep): string {
  switch (s.action) {
    case "navigate":
      return `Open ${s.url}`;
    case "click":
    case "dblclick":
    case "hover": {
      const verb = { click: "Click", dblclick: "Double-click", hover: "Hover" }[s.action];
      return s.role ? `${verb} ${s.role} ${q(s.name)}` : `${verb} at (${s.x ?? 0}, ${s.y ?? 0})`;
    }
    case "type":
      return `Type ${q(s.text)}`;
    case "key":
      return `Press ${s.text}`;
    case "select":
      return `Set ${s.role} ${q(s.name)} to ${String(s.value)}`;
    case "expect_text":
      return `Check text ${q(s.text)} is visible`;
    case "expect_url":
      return `Check URL contains ${q(s.text)}`;
    case "expect_element":
      return `Check ${s.role} ${q(s.name)} is present`;
    case "expect_api":
      return `Check ${s.method} ${s.path} returns ${Math.floor((s.status ?? 0) / 100)}xx`;
    default:
      return s.action;
  }
}
