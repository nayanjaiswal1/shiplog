import { CATEGORIES } from "@/lib/categories";
import type { ChangeRef } from "@/lib/types";

/** One PR: category glyph, number, title, and the rule behind each fact (hover a rule for its meaning). */
export function ChangeRow({ change: c, rules, showRepo }: { change: ChangeRef; rules: Record<string, string>; showRepo: boolean }) {
  const cat = CATEGORIES[c.category];
  const Icon = cat.icon;
  return (
    <li className="flex gap-3 px-4 py-3">
      <span className={`mt-0.5 flex w-20 shrink-0 items-center gap-1.5 text-xs font-medium ${cat.text}`}>
        <Icon aria-hidden className="size-3.5" />
        {cat.label}
      </span>
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <p className="leading-snug">
          <a href={c.url} target="_blank" rel="noreferrer" className="mr-2 font-mono text-sm">
            {showRepo ? `${c.repo}` : ""}#{c.number}
          </a>
          <span className="break-words">{c.title}</span>
          {c.breaking ? <span className="chip chip-danger ml-2 align-middle">Breaking</span> : null}
        </p>
        <p className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-muted-foreground">
          {c.type ? <Rule label={`${c.type}${c.scope ? `(${c.scope})` : ""}`} rule={c.type_rule} rules={rules} /> : null}
          {c.feature ? <Rule label={`feature ${c.feature}`} rule={c.feature_rule} rules={rules} /> : null}
          {c.release ? <Rule label={c.release} rule={c.release_rule} rules={rules} /> : null}
          {c.issues.length ? <span>closes {c.issues.map((n) => `#${n}`).join(", ")}</span> : null}
          <span className="tabular-nums">
            {c.test_count} test{c.test_count === 1 ? "" : "s"}, {c.doc_count} doc{c.doc_count === 1 ? "" : "s"}
          </span>
        </p>
      </div>
    </li>
  );
}

function Rule({ label, rule, rules }: { label: string; rule: string; rules: Record<string, string> }) {
  return (
    <span title={rules[rule] ?? rule}>
      <span className="font-mono">{label}</span> <span className="opacity-80">via {rule.replaceAll("_", " ")}</span>
    </span>
  );
}
