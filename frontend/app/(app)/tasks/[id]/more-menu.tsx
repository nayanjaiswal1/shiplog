"use client";

import { Copy, Ellipsis, GitCompareArrows } from "lucide-react";
import Link from "next/link";
import { useEffect, useRef } from "react";

type Other = { id: string; number: number; title: string };

/**
 * The task page's More menu: Duplicate, and Compare with another task of the same project. A <details> so it
 * works without script; Escape and a click outside close it.
 */
export function MoreMenu({ taskId, others, moreOthers }: { taskId: string; others: Other[] | null; moreOthers: boolean }) {
  const ref = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    const close = (e: Event) => {
      const el = ref.current;
      if (!el?.open) return;
      if (e instanceof KeyboardEvent ? e.key === "Escape" : !el.contains(e.target as Node)) {
        el.open = false;
        if (e instanceof KeyboardEvent) el.querySelector("summary")?.focus();
      }
    };
    document.addEventListener("pointerdown", close);
    document.addEventListener("keydown", close);
    return () => {
      document.removeEventListener("pointerdown", close);
      document.removeEventListener("keydown", close);
    };
  }, []);

  const item = "flex min-h-11 min-w-0 items-center gap-2 rounded-sm px-3 text-sm text-foreground hover:bg-accent hover:no-underline lg:min-h-9";
  return (
    <details ref={ref} className="relative">
      <summary className="inline-flex h-11 cursor-pointer list-none items-center gap-2 rounded-md border border-input bg-background px-4 text-sm font-medium shadow-card hover:bg-accent lg:h-10 [&::-webkit-details-marker]:hidden">
        <Ellipsis aria-hidden className="size-4" />
        More
      </summary>
      <div className="absolute left-0 z-raised sm:right-0 sm:left-auto mt-1 flex w-[min(20rem,calc(100vw-2rem))] flex-col gap-0.5 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-raised">
        <Link href={`/tasks?new=1&from=${taskId}`} className={item}>
          <Copy aria-hidden className="size-4 shrink-0" />
          Duplicate
        </Link>
        <p className="flex items-center gap-2 px-3 pt-2 pb-1 text-xs font-medium text-muted-foreground">
          <GitCompareArrows aria-hidden className="size-3.5" />
          Compare with…
        </p>
        {others === null ? (
          <p className="px-3 pb-2 text-sm text-muted-foreground">Could not load the project&rsquo;s other tasks.</p>
        ) : others.length === 0 ? (
          <p className="px-3 pb-2 text-sm text-muted-foreground">No other task of this project yet. Duplicate this one to compare two runs.</p>
        ) : (
          <ul className="flex max-h-64 flex-col overflow-y-auto overscroll-contain">
            {others.map((t) => (
              <li key={t.id}>
                <Link href={`/tasks/compare?a=${taskId}&b=${t.id}`} className={item}>
                  <span className="font-mono text-xs text-muted-foreground tabular-nums">#{t.number}</span>
                  <span className="truncate">{t.title}</span>
                </Link>
              </li>
            ))}
            {moreOthers ? <li className="px-3 py-2 text-xs text-muted-foreground">Showing the 50 newest.</li> : null}
          </ul>
        )}
      </div>
    </details>
  );
}
