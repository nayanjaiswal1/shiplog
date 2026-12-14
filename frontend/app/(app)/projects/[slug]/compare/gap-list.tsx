import { BookX, CircleCheck, CircleDot, FlaskConicalOff, HelpCircle, OctagonX } from "lucide-react";
import { EmptyState } from "@/shared/ui/empty-state";
import type { Gap } from "@/lib/types";

const KINDS: Record<string, { label: string; icon: typeof BookX }> = {
  ci_failing_at_tag: { label: "CI failing at the tag", icon: OctagonX },
  issue_open_after_fix: { label: "Issue still open after a fix", icon: CircleDot },
  feature_without_tests: { label: "Changed without tests", icon: FlaskConicalOff },
  feature_without_docs: { label: "Changed without docs", icon: BookX },
  pr_without_type: { label: "PR without a change type", icon: HelpCircle },
};

export function GapList({ gaps }: { gaps: Gap[] }) {
  if (gaps.length === 0) {
    return (
      <div className="card-base">
        <EmptyState icon={<CircleCheck />} title="No gaps in this range">
          Every changed feature has tests and docs, CI passed at the tag and no fixed issue is still open.
        </EmptyState>
      </div>
    );
  }
  const groups = new Map<string, Gap[]>();
  for (const g of gaps) groups.set(g.kind, [...(groups.get(g.kind) ?? []), g]);
  return (
    <div className="flex flex-col gap-4">
      {[...groups].map(([kind, items]) => {
        const meta = KINDS[kind] ?? { label: kind, icon: HelpCircle };
        const Icon = meta.icon;
        return (
          <section key={kind} aria-label={meta.label} className="card-base overflow-hidden">
            <div className="card-header bg-muted/40">
              <h3 className="flex items-center gap-2">
                <Icon aria-hidden className="size-4 text-warning" />
                {meta.label}
              </h3>
              <span className="text-xs text-muted-foreground tabular-nums">{items.length}</span>
            </div>
            <ul className="divide-y divide-border">
              {items.map((g, i) => (
                <li key={`${g.repo}-${g.feature}-${i}`} className="flex flex-col gap-1 px-4 py-3">
                  <p className="text-sm">{g.message}</p>
                  {g.evidence.length ? (
                    <p className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs">
                      <span className="text-muted-foreground">Evidence</span>
                      {g.evidence.map((e) => (
                        <a key={`${e.kind}-${e.ref}`} href={e.url} target="_blank" rel="noreferrer" className="font-mono">
                          {e.ref}
                        </a>
                      ))}
                    </p>
                  ) : null}
                </li>
              ))}
            </ul>
          </section>
        );
      })}
    </div>
  );
}
