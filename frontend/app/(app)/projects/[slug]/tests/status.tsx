import type { QaCase, QaRun } from "@/lib/types";

const CASE_STATUS: Record<QaCase["status"], { label: string; className: string }> = {
  passed: { label: "Passed", className: "chip-success" },
  failed: { label: "Failed", className: "chip-danger" },
  blocked: { label: "Blocked", className: "chip-warning" },
  error: { label: "Error", className: "chip-warning" },
  "": { label: "Not run", className: "chip-muted" },
};

export function StatusChip({ status }: { status: QaCase["status"] }) {
  const s = CASE_STATUS[status];
  return (
    <span className={`chip ${s.className}`}>
      <span aria-hidden className="size-1.5 rounded-pill bg-current" />
      {s.label}
    </span>
  );
}

export const RUN_STATUS: Record<QaRun["status"], { label: string; className: string }> = {
  running: { label: "Running", className: "chip-primary" },
  succeeded: { label: "Finished", className: "chip-success" },
  failed: { label: "Failed", className: "chip-danger" },
  canceled: { label: "Stopped", className: "chip-muted" },
};

export const PRIORITY_CLASS: Record<QaCase["priority"], string> = { high: "chip-danger", medium: "chip-primary", low: "chip-muted" };

export const tokens = (n: number) => (n >= 1_000_000 ? `${(n / 1_000_000).toFixed(1)}M` : n >= 1000 ? `${Math.round(n / 1000)}k` : String(n));

export const duration = (ms: number) => (ms >= 60_000 ? `${Math.floor(ms / 60_000)}m ${Math.round((ms % 60_000) / 1000)}s` : `${Math.round(ms / 1000)}s`);
