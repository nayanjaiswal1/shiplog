"use client";

import Link from "next/link";
import { Bot, ChevronRight, CircleAlert, FileDiff, LoaderCircle, Send, Square, Unplug, Wrench } from "lucide-react";
import { useEffect, useReducer, useRef, useState, useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import { cn } from "@nayanjaiswal1/kit/lib/utils";
import type { AgentKey, TaskAgent, TaskAgentEvent, TaskMessage } from "@/lib/types";
import { compactNumber, MODEL_PATTERN, promptError } from "../../settings/coding-agents/rules";
import { sendMessage, stopAgent, taskMessages } from "../actions";
import { busy, chatItems, chatReducer, EMPTY_CHAT, parseData, shortInput, type ChatItem } from "./chat-state";

/** The stream sends the last 10 messages on connect; older ones load on request. */
const STREAM_MESSAGES = 10;

type Conn = "connecting" | "open" | "reconnecting" | "closed" | "ended";

const STATUS: Record<TaskMessage["status"], { label: string; className: string }> = {
  queued: { label: "Queued", className: "chip-muted" },
  running: { label: "Working", className: "chip-primary" },
  done: { label: "Done", className: "chip-success" },
  failed: { label: "Failed", className: "chip-danger" },
  stopped: { label: "Stopped", className: "chip-muted" },
};

const AGENT_STATUS: Record<TaskAgent["status"], { label: string; className: string }> = {
  idle: { label: "Idle", className: "chip-muted" },
  working: { label: "Working", className: "chip-primary" },
  needs_you: { label: "Needs you", className: "chip-warning" },
};

const usd = new Intl.NumberFormat("en", { style: "currency", currency: "USD", maximumFractionDigits: 4 });

export function ChatPanel({
  taskId,
  agent,
  canMessage,
  open,
  keys,
}: {
  taskId: string;
  agent: TaskAgent | null;
  canMessage: boolean;
  /** False once the task is deleting or closed: no new messages. */
  open: boolean;
  /** Keys the caller may pick for this task (only loaded when they can message). */
  keys: AgentKey[];
}) {
  const [chat, dispatch] = useReducer(chatReducer, EMPTY_CHAT);
  const [conn, setConn] = useState<Conn>("connecting");
  const [attempt, setAttempt] = useState(0);
  const [announce, setAnnounce] = useState("");
  const [older, setOlder] = useState<{ cursor: string; done: boolean; error: string }>({ cursor: "", done: false, error: "" });
  const [loadingOlder, startOlder] = useTransition();
  const logRef = useRef<HTMLDivElement>(null);
  const stick = useRef(true);

  useEffect(() => {
    const es = new EventSource(`/api/tasks/${taskId}/events`);
    es.onopen = () => setConn("open");
    // The browser reconnects by itself with Last-Event-ID while readyState is CONNECTING; CLOSED means it gave up.
    es.onerror = () => setConn(es.readyState === EventSource.CLOSED ? "closed" : "reconnecting");
    es.addEventListener("agent", (m) => {
      const e = parseData<TaskAgentEvent>(m.data);
      if (!e) return;
      dispatch({ type: "event", event: e });
      if (e.kind === "message" && e.text) setAnnounce(`Claude: ${e.text.slice(0, 300)}`);
      if (e.kind === "error") setAnnounce(`Claude error: ${(e.text ?? "").slice(0, 300)}`);
    });
    es.addEventListener("message", (m) => {
      const msg = parseData<TaskMessage>(m.data);
      if (msg) dispatch({ type: "messages", items: [msg] });
    });
    es.addEventListener("end", () => {
      es.close();
      setConn("ended");
    });
    return () => es.close();
  }, [taskId, attempt]);

  // Follow new content while the reader is at the bottom; leave them where they scrolled otherwise.
  useEffect(() => {
    const el = logRef.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [chat]);

  function loadOlder() {
    startOlder(async () => {
      const res = await taskMessages(taskId, older.cursor);
      if (!res.ok || !res.data) {
        setOlder((o) => ({ ...o, error: res.error ?? "Could not load earlier messages." }));
        return;
      }
      stick.current = false;
      const page = res.data;
      dispatch({ type: "messages", items: page.items });
      setOlder({ cursor: page.next_cursor, done: !page.next_cursor, error: "" });
    });
  }

  const working = agent?.status === "working" || busy(chat.messages);
  const loading = conn === "connecting" && chat.messages.length === 0;
  const status = agent ? AGENT_STATUS[agent.status] : null;

  return (
    <section aria-labelledby="chat" className="card-base flex min-w-0 flex-col">
      <div className="card-header flex-wrap gap-y-2">
        <h2 id="chat" className="flex items-center gap-2">
          <Bot aria-hidden className="size-4" />
          Claude
        </h2>
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          {agent?.model ? <span className="truncate font-mono text-xs text-muted-foreground">{agent.model}</span> : null}
          {agent?.key ? (
            <span className="truncate text-xs text-muted-foreground" title={agent.key.scope === "workspace" ? "Workspace key" : "Personal key"}>
              {agent.key.name} …{agent.key.last4}
            </span>
          ) : null}
          {status ? (
            <span className={`chip ${status.className}`}>
              <span aria-hidden className={cn("size-1.5 rounded-pill bg-current", agent?.status === "working" && "motion-safe:animate-pulse")} />
              {status.label}
            </span>
          ) : null}
          {canMessage && working ? <StopButton taskId={taskId} /> : null}
        </div>
      </div>

      {agent?.status === "needs_you" ? <NeedsYou reason={agent.needs_you} /> : null}

      {conn === "reconnecting" || conn === "closed" ? (
        <output className="alert-warning mx-4 mt-3 flex-wrap items-center justify-between">
          <span className="flex items-center gap-2">
            <Unplug aria-hidden className="size-4 shrink-0" />
            {conn === "reconnecting" ? "Connection lost, reconnecting…" : "Connection lost."}
          </span>
          {conn === "closed" ? (
            <Button size="sm" variant="outline" onClick={() => {
                setConn("connecting");
                setAttempt((a) => a + 1);
              }}>
              Reconnect
            </Button>
          ) : null}
        </output>
      ) : null}

      <div
        ref={logRef}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 48;
        }}
        className="flex max-h-[70dvh] min-h-48 flex-col gap-4 overflow-y-auto overscroll-contain p-4"
      >
        {loading ? (
          <div aria-busy="true" aria-label="Loading messages" className="flex flex-col gap-3">
            <Skeleton className="ml-auto h-12 w-3/4" />
            <Skeleton className="h-4 w-5/6" />
            <Skeleton className="h-4 w-2/3" />
          </div>
        ) : chat.messages.length === 0 ? (
          <EmptyState icon={<Bot />} title="Tell Claude what to change" className="my-auto">
            {canMessage && open
              ? "Claude edits the code in this preview. The app reloads, so you see each change here and in the preview."
              : open
                ? "Only the person who started this preview, owners and admins can message Claude here."
                : "No messages were sent in this preview."}
          </EmptyState>
        ) : (
          <>
            {chat.messages.length >= STREAM_MESSAGES && !older.done ? (
              <div className="flex flex-col items-center gap-2">
                <Button variant="ghost" size="sm" disabled={loadingOlder} onClick={loadOlder}>
                  {loadingOlder ? "Loading…" : "Show earlier messages"}
                </Button>
                {older.error ? (
                  <p role="alert" className="text-sm text-destructive">
                    {older.error}
                  </p>
                ) : null}
              </div>
            ) : null}
            <ol className="flex flex-col gap-5" aria-label="Messages">
              {chat.messages.map((m) => (
                <MessageBlock key={m.id} message={m} events={chat.events[m.id] ?? []} />
              ))}
            </ol>
          </>
        )}
      </div>

      <p className="sr-only" aria-live="polite">
        {announce}
      </p>

      {canMessage && open ? <PromptBox taskId={taskId} agent={agent} keys={keys} /> : null}
    </section>
  );
}

function NeedsYou({ reason }: { reason: string }) {
  return (
    <output className="alert-warning mx-4 mt-3 flex-col">
      <span className="flex items-start gap-2">
        <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
        <span className="min-w-0 break-words">{reason || "Claude needs a usable key."}</span>
      </span>
      <span className="text-sm">
        Pick a key below for your next message, or <Link href="/settings/coding-agents">manage keys in Settings → Coding agents</Link>.
      </span>
    </output>
  );
}

function StopButton({ taskId }: { taskId: string }) {
  const [pending, start] = useTransition();
  return (
    <Button
      size="sm"
      variant="destructive"
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await stopAgent(taskId);
          if (res.ok) toast.success("Stopped. Files and the session stay.");
          else toast.error(res.error ?? "Could not stop Claude.");
        })
      }
    >
      <Square aria-hidden />
      {pending ? "Stopping…" : "Stop"}
    </Button>
  );
}

function MessageBlock({ message: m, events }: { message: TaskMessage; events: TaskAgentEvent[] }) {
  const s = STATUS[m.status];
  const items = chatItems(events);
  return (
    <li className="flex min-w-0 flex-col gap-2">
      <div className="ml-6 flex min-w-0 flex-col items-end gap-1 self-end sm:ml-16">
        <p className="whitespace-pre-wrap break-words rounded-lg bg-primary px-3 py-2 text-sm text-primary-foreground">{m.body}</p>
        <span className="flex flex-wrap items-center justify-end gap-2 text-xs text-muted-foreground">
          {m.user ? <span>@{m.user.login}</span> : null}
          {m.model ? <span className="font-mono">{m.model}</span> : null}
          <span className={`chip ${s.className}`}>
            {m.status === "running" ? <LoaderCircle aria-hidden className="size-3 motion-safe:animate-spin" /> : <span aria-hidden className="size-1.5 rounded-pill bg-current" />}
            {s.label}
          </span>
        </span>
      </div>
      {items.length ? (
        <div className="mr-2 flex min-w-0 flex-col gap-2 sm:mr-10">
          {items.map((it) => (
            <Item key={it.id} item={it} />
          ))}
        </div>
      ) : m.status === "queued" ? (
        <p className="text-sm text-muted-foreground">Waiting for the agent to start…</p>
      ) : null}
      {m.status === "failed" ? (
        <p role="alert" className="alert-error break-words">
          {m.detail || "The turn failed."}
          {m.reason === "key" || m.reason === "limit" ? (
            <>
              {" "}
              <Link href="/settings/coding-agents" className="font-medium underline underline-offset-2">
                Coding agents settings
              </Link>
            </>
          ) : null}
        </p>
      ) : null}
      {m.status === "stopped" ? <p className="text-sm text-muted-foreground">Stopped. Files and the session stay; send another message to go on.</p> : null}
    </li>
  );
}

function Fold({ summary, children, danger }: { summary: React.ReactNode; children: React.ReactNode; danger?: boolean }) {
  return (
    <details className={cn("group rounded-md border text-sm", danger ? "border-destructive/40 bg-destructive/5" : "border-border")}>
      <summary className="flex min-h-11 min-w-0 cursor-pointer list-none items-center gap-2 px-3 py-1.5 lg:min-h-9 [&::-webkit-details-marker]:hidden">
        <ChevronRight aria-hidden className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90 motion-reduce:transition-none" />
        {summary}
      </summary>
      <div className="flex flex-col gap-2 border-t border-border p-3">{children}</div>
    </details>
  );
}

function Pre({ text }: { text: string }) {
  return <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-words text-xs">{text}</pre>;
}

function Item({ item }: { item: ChatItem }) {
  switch (item.type) {
    case "text":
      return <p className="whitespace-pre-wrap break-words text-sm">{item.text}</p>;
    case "fold":
      return (
        <Fold summary={<span className="text-muted-foreground">{item.label}</span>}>
          <Pre text={item.text} />
        </Fold>
      );
    case "tool":
      return (
        <Fold
          danger={item.failed}
          summary={
            <>
              <Wrench aria-hidden className={cn("size-4 shrink-0", item.failed ? "text-destructive" : "text-muted-foreground")} />
              <span className="shrink-0 font-medium">{item.tool}</span>
              <span className="min-w-0 truncate font-mono text-xs text-muted-foreground">{shortInput(item.input)}</span>
              <span className={cn("ml-auto shrink-0 text-xs", item.failed ? "text-destructive" : "text-muted-foreground")}>
                {item.failed ? "Failed" : item.done ? "Done" : <LoaderCircle aria-label="Running" className="size-3.5 motion-safe:animate-spin" />}
              </span>
            </>
          }
        >
          {item.input ? <Pre text={item.input} /> : null}
          {item.done ? item.output ? <Pre text={item.output} /> : <p className="text-xs text-muted-foreground">No output.</p> : <p className="text-xs text-muted-foreground">Running…</p>}
        </Fold>
      );
    case "files":
      return (
        <ul aria-label="Files changed" className="flex flex-wrap gap-1.5">
          {item.paths.map((p) => (
            <li key={p} className="tag-chip min-w-0 max-w-full gap-1">
              <FileDiff aria-hidden className="size-3 shrink-0" />
              <span className="truncate">{p}</span>
            </li>
          ))}
        </ul>
      );
    case "finished": {
      const u = item.usage;
      return (
        <p className={cn("flex flex-wrap gap-x-3 gap-y-1 border-t border-border pt-2 text-xs tabular-nums", item.failed ? "text-destructive" : "text-muted-foreground")}>
          {item.failed ? <span className="break-words">Turn failed{item.text ? `: ${item.text}` : "."}</span> : null}
          {u ? (
            <>
              <span>{compactNumber(u.input_tokens + u.cache_read_tokens + u.cache_write_tokens)} tokens in</span>
              <span>{compactNumber(u.output_tokens)} out</span>
              {u.cost_usd ? <span>{usd.format(u.cost_usd)}</span> : null}
            </>
          ) : null}
        </p>
      );
    }
    case "error":
      return (
        <p className="alert-error break-words">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          <span className="min-w-0">{item.text}</span>
        </p>
      );
  }
}

function PromptBox({ taskId, agent, keys }: { taskId: string; agent: TaskAgent | null; keys: AgentKey[] }) {
  const [body, setBody] = useState("");
  const [model, setModel] = useState("");
  const [key, setKey] = useState("");
  const [error, setError] = useState<{ field: "prompt" | "model" | "key" | "form"; text: string } | null>(null);
  const [pending, start] = useTransition();
  const showKeys = agent?.status === "needs_you" || keys.length > 1;

  function submit() {
    if (pending) return;
    const bad = promptError(body);
    if (bad) return setError({ field: "prompt", text: bad });
    if (model.trim() && !MODEL_PATTERN.test(model.trim())) return setError({ field: "model", text: "A model name has letters, digits and . _ - [ ] only." });
    setError(null);
    start(async () => {
      const res = await sendMessage(taskId, { body, model: model.trim(), key });
      if (res.ok) {
        setBody("");
        setKey("");
        return;
      }
      const f = res.fieldErrors ?? {};
      if (f.body || f.prompt) setError({ field: "prompt", text: f.body ?? f.prompt ?? "" });
      else if (f.model) setError({ field: "model", text: f.model });
      else if (f.key) setError({ field: "key", text: f.key });
      else setError({ field: "form", text: res.error ?? "Could not send the message." });
    });
  }

  return (
    <form
      noValidate
      className="flex flex-col gap-3 border-t border-border p-4"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      <label htmlFor={`prompt-${taskId}`} className="text-sm font-medium">
        Message Claude
      </label>
      <Textarea
        id={`prompt-${taskId}`}
        name="prompt"
        rows={3}
        value={body}
        onChange={(e) => setBody(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
            e.preventDefault();
            submit();
          }
        }}
        aria-invalid={error?.field === "prompt"}
        aria-describedby={`prompt-${taskId}-hint`}
        placeholder={agent?.has_session ? "Now make the header sticky…" : "Make the checkout button green…"}
        className="min-h-20 resize-y text-base sm:text-sm"
      />
      <p id={`prompt-${taskId}-hint`} className={cn("text-xs", error?.field === "prompt" ? "text-destructive" : "text-muted-foreground")} role={error?.field === "prompt" ? "alert" : undefined}>
        {error?.field === "prompt" ? error.text : agent?.has_session ? "Continues the same conversation. Ctrl+Enter or ⌘+Enter sends." : "Ctrl+Enter or ⌘+Enter sends."}
      </p>
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
        <div className="flex min-w-0 flex-1 flex-col gap-1.5">
          <label htmlFor={`model-${taskId}`} className="text-xs font-medium text-muted-foreground">
            Model (optional)
          </label>
          <Input
            id={`model-${taskId}`}
            name="model"
            value={model}
            onChange={(e) => setModel(e.target.value)}
            placeholder={agent?.model || "Default"}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            maxLength={100}
            aria-invalid={error?.field === "model"}
            className="font-mono"
          />
        </div>
        {showKeys ? (
          <div className="flex min-w-0 flex-1 flex-col gap-1.5">
            <label htmlFor={`key-${taskId}`} className="text-xs font-medium text-muted-foreground">
              Key
            </label>
            <select
              id={`key-${taskId}`}
              value={key}
              onChange={(e) => setKey(e.target.value)}
              aria-invalid={error?.field === "key"}
              className="h-11 w-full rounded-md border border-input bg-background px-3 text-sm text-foreground shadow-card aria-invalid:border-destructive lg:h-10"
            >
              <option value="">{agent?.key ? `Keep ${agent.key.name}` : "Choose automatically"}</option>
              {keys.map((k) => (
                <option key={k.id} value={k.id}>
                  {k.name} …{k.last4} ({k.scope === "workspace" ? "workspace" : "yours"})
                </option>
              ))}
            </select>
          </div>
        ) : null}
        <Button type="submit" disabled={pending} className="sm:self-end">
          <Send aria-hidden />
          {pending ? "Sending…" : "Send"}
        </Button>
      </div>
      {showKeys && keys.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          No key you can use here. <Link href="/settings/coding-agents">Add one in Settings → Coding agents</Link>.
        </p>
      ) : null}
      {error && error.field !== "prompt" ? (
        <p role="alert" className="text-sm text-destructive">
          {error.text}
        </p>
      ) : null}
    </form>
  );
}
