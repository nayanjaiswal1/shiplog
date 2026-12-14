"use client";

import { useId, useState } from "react";

export interface SegmentedTab {
  id: string;
  label: React.ReactNode;
  content: React.ReactNode;
}

/**
 * Tabs on the segmented switch: the pill slides to the active tab. The active
 * tab is kept in the URL (`?<param>=<id>`) with history.replaceState, so links
 * and reloads keep it without a server round trip. Arrow keys, Home and End
 * move between tabs (WAI-ARIA tabs pattern).
 */
export function SegmentedTabs({ tabs, initial, param, label }: { tabs: SegmentedTab[]; initial?: string; param: string; label: string }) {
  const start = Math.max(0, tabs.findIndex((t) => t.id === initial));
  const [active, setActive] = useState(start);
  const base = useId();

  function select(i: number, focus = false) {
    const next = (i + tabs.length) % tabs.length;
    setActive(next);
    const url = new URL(window.location.href);
    if (next === 0) url.searchParams.delete(param);
    else url.searchParams.set(param, tabs[next].id);
    window.history.replaceState(window.history.state, "", url);
    if (focus) document.getElementById(`${base}-tab-${next}`)?.focus();
  }

  return (
    <div className="flex flex-col gap-4">
      <div role="tablist" aria-label={label} className="segmented self-start max-w-full overflow-x-auto">
        <span aria-hidden className="segmented-pill" style={{ "--i": active, "--n": tabs.length } as React.CSSProperties} />
        {tabs.map((t, i) => (
          <button
            key={t.id}
            id={`${base}-tab-${i}`}
            type="button"
            role="tab"
            aria-selected={i === active}
            aria-controls={`${base}-panel-${i}`}
            tabIndex={i === active ? 0 : -1}
            className="segmented-item"
            onClick={() => select(i)}
            onKeyDown={(e) => {
              const to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[e.key];
              if (to === undefined) return;
              e.preventDefault();
              select(to, true);
            }}
          >
            {t.label}
          </button>
        ))}
      </div>
      {tabs.map((t, i) => (
        <div key={t.id} id={`${base}-panel-${i}`} role="tabpanel" aria-labelledby={`${base}-tab-${i}`} hidden={i !== active}>
          {t.content}
        </div>
      ))}
    </div>
  );
}
