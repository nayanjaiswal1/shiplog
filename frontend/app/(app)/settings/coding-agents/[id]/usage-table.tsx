"use client";

import Link from "next/link";
import { BarChart3 } from "lucide-react";
import { useState, useTransition } from "react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import type { AgentKeyUsage, Page } from "@/lib/types";
import { keyUsage } from "../actions";

const dayFormat = new Intl.DateTimeFormat("en", { dateStyle: "medium", timeZone: "UTC" });
const num = new Intl.NumberFormat("en");

/** "2026-12-23" (a UTC day) as "Dec 23, 2026" on server and client alike. */
function day(d: string): string {
  const date = new Date(`${d}T00:00:00Z`);
  return Number.isNaN(date.getTime()) ? d : dayFormat.format(date);
}

/** Usage rows newest first, with keyset Load more. */
export function UsageTable({ id, initial }: { id: string; initial: Page<AgentKeyUsage> }) {
  const [rows, setRows] = useState(initial.items);
  const [next, setNext] = useState(initial.next_cursor);
  const [error, setError] = useState("");
  const [pending, start] = useTransition();

  if (rows.length === 0) {
    return (
      <div className="card-base">
        <EmptyState icon={<BarChart3 />} title="No usage yet" action={<Button asChild variant="outline"><Link href="/tasks" className="hover:no-underline">Go to tasks</Link></Button>}>
          Usage shows up here once a task sends its agent a message with this key, or someone drafts a preview config with it.
        </EmptyState>
      </div>
    );
  }

  function loadMore() {
    setError("");
    start(async () => {
      const res = await keyUsage(id, next);
      if (!res.ok || !res.data) {
        setError(res.error ?? "Could not load more usage.");
        return;
      }
      const page = res.data;
      setRows((r) => [...r, ...page.items]);
      setNext(page.next_cursor);
    });
  }

  return (
    <>
      <div className="card-base table-cards overflow-hidden">
        <table className="data-table">
          <thead>
            <tr>
              <th scope="col">Day</th>
              <th scope="col">Task</th>
              <th scope="col">Person</th>
              <th scope="col">Model</th>
              <th scope="col" className="text-right">
                Requests
              </th>
              <th scope="col" className="text-right">
                Input
              </th>
              <th scope="col" className="text-right">
                Output
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((u, i) => (
              // Rows have no id; (day, task, person, model) is the API's unique key.
              <tr key={`${u.day}-${u.kind}-${u.task?.id ?? "hidden"}-${u.user?.login ?? ""}-${u.model}-${i}`}>
                <td className="whitespace-nowrap">{day(u.day)}</td>
                <td data-label="Task" className="min-w-0">
                  {u.kind === "draft" ? (
                    <span>Config draft</span>
                  ) : u.task ? (
                    <Link href={`/tasks/${u.task.id}`} className="flex min-w-0 items-baseline gap-1.5">
                      <span className="font-mono text-xs text-muted-foreground tabular-nums">#{u.task.number}</span>
                      <span className="truncate">{u.task.title}</span>
                    </Link>
                  ) : (
                    <span className="text-muted-foreground">A task you cannot see</span>
                  )}
                </td>
                <td data-label="Person" className="text-muted-foreground">
                  {u.user ? `@${u.user.login}` : "Removed user"}
                </td>
                <td data-label="Model" className="break-all font-mono text-xs">
                  {u.model}
                </td>
                <td data-label="Requests" className="text-right tabular-nums">
                  {num.format(u.requests)}
                </td>
                <td data-label="Input" className="text-right tabular-nums">
                  {num.format(u.input_tokens)}
                </td>
                <td data-label="Output" className="text-right tabular-nums">
                  {num.format(u.output_tokens)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="sr-only" aria-live="polite">
        {`${rows.length} usage rows shown`}
      </p>
      {error ? (
        <p role="alert" className="alert-error mt-4">
          {error}
        </p>
      ) : null}
      {next ? (
        <div className="mt-4 flex justify-center">
          <Button variant="outline" disabled={pending} onClick={loadMore}>
            {pending ? "Loading…" : error ? "Try again" : "Load more"}
          </Button>
        </div>
      ) : null}
    </>
  );
}
