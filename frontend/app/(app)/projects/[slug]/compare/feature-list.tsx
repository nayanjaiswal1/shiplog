import { Check, Layers, X } from "lucide-react";
import { EmptyState } from "@/shared/ui/empty-state";
import { CATEGORY_ORDER } from "@/lib/categories";
import type { ChangeRef, FeatureChange } from "@/lib/types";
import { ChangeRow } from "./change-row";

export function FeatureList({ features, rules, showRepo }: { features: FeatureChange[]; rules: Record<string, string>; showRepo: boolean }) {
  if (features.length === 0) {
    return (
      <div className="card-base">
        <EmptyState icon={<Layers />} title="No classified PRs in this range">
          Every merged PR here is unclassified. See the Unclassified tab.
        </EmptyState>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-4">
      {features.map((f) => {
        const changes: ChangeRef[] = CATEGORY_ORDER.flatMap((k) => (k === "unclassified" ? [] : f[k]));
        const name = f.feature || "Not linked to a feature";
        return (
          <section key={name} aria-label={name} className="card-base overflow-hidden">
            <div className="card-header bg-muted/40">
              <h3 className="flex items-center gap-2">
                <span className={f.feature ? "font-mono" : "text-muted-foreground"}>{name}</span>
                <span className="text-xs font-normal text-muted-foreground tabular-nums">
                  {changes.length} PR{changes.length === 1 ? "" : "s"}
                </span>
              </h3>
              <span className="flex gap-1.5">
                <Flag ok={f.tested} label="Tested" />
                <Flag ok={f.documented} label="Documented" />
              </span>
            </div>
            <ul className="divide-y divide-border">
              {changes.map((c) => (
                <ChangeRow key={`${c.repo}#${c.number}`} change={c} rules={rules} showRepo={showRepo} />
              ))}
            </ul>
          </section>
        );
      })}
    </div>
  );
}

function Flag({ ok, label }: { ok: boolean; label: string }) {
  const Icon = ok ? Check : X;
  return (
    <span className={`chip ${ok ? "chip-success" : "chip-muted"}`}>
      <Icon aria-hidden className="size-3" />
      {ok ? label : `Not ${label.toLowerCase()}`}
    </span>
  );
}
