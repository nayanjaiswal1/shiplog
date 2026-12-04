"use client";

import { Asterisk, Globe, Hand, Play, Power, Save, Send, Square, Unplug } from "lucide-react";
import { useRouter } from "next/navigation";
import { useCallback, useEffect, useRef, useState, useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import { cn } from "@nayanjaiswal1/kit/lib/utils";
import type { AgentEvent, AgentState } from "@/lib/types";
import {
  controlAgent,
  endAgentSession,
  saveAgentTest,
  sendAgentInput,
  sendAgentMessage,
  startAgentSession,
  type AgentInput,
} from "../actions";

const W = 1280; // page viewport, backend/internal/agent ViewportW x ViewportH
const H = 800;
const TYPING_MS = 2500;
const TEXT_FLUSH_MS = 150;
const MAX_MESSAGE = 4000;

type Line = { id: number; kind: "user" | "assistant" | "system" | "step" | "error"; text: string; failed?: boolean };
type Ripple = { id: number; x: number; y: number };

const STATE_LABEL: Record<AgentState, string> = {
  idle: "Ready",
  working: "AI is working",
  takeover: "You're in control",
  stopped: "Stopped",
  error: "Something went wrong",
};

// Keys forwarded by name during takeover. Tab is left to the page so focus can leave the view.
const NAMED_KEYS = new Set([
  "Enter", "Backspace", "Delete", "Escape", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
  "Home", "End", "PageUp", "PageDown", " ",
]);

/** The live browser (70%) and the chat (30%) for one agent session. */
export function AgentConsole({ initialSession }: { initialSession: string | null }) {
  const router = useRouter();
  const [session, setSession] = useState(initialSession);
  const [opening, startOpening] = useTransition();

  const open = () =>
    startOpening(async () => {
      const res = await startAgentSession();
      if (res.ok && res.data) setSession(res.data.id);
      else toast.error(res.error ?? "Could not open a browser.");
    });

  if (!session) {
    return (
      <div className="card-base">
        <EmptyState
          icon={<Globe />}
          title="Open a browser to start"
          action={
            <Button onClick={open} disabled={opening}>
              <Power aria-hidden />
              {opening ? "Opening browser…" : "Open browser"}
            </Button>
          }
        >
          The agent gets its own browser on the server. Tell it what to test; it clicks through the page while you watch, then saves what it did as
          a repeatable test.
        </EmptyState>
      </div>
    );
  }
  return (
    <Live
      key={session}
      id={session}
      onEnded={() => {
        setSession(null);
        router.refresh();
      }}
    />
  );
}

function Live({ id, onEnded }: { id: string; onEnded: () => void }) {
  const [state, setState] = useState<AgentState | "connecting">("connecting");
  const [lost, setLost] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [url, setUrl] = useState("");
  const [lines, setLines] = useState<Line[]>([]);
  const [pointer, setPointer] = useState<{ x: number; y: number } | null>(null);
  const [ripples, setRipples] = useState<Ripple[]>([]);
  const [typing, setTyping] = useState<string | null>(null);
  const [hasFrame, setHasFrame] = useState(false);
  const imgRef = useRef<HTMLImageElement>(null);
  const seq = useRef(0);
  const typingTimer = useRef<ReturnType<typeof setTimeout>>(undefined);

  useEffect(() => {
    const es = new EventSource(`/api/agent/sessions/${id}/events`);
    // The server replays the chat on every (re)connect, so start from empty each time.
    es.onopen = () => {
      setLost(false);
      setLines([]);
    };
    es.onerror = () => {
      if (es.readyState === EventSource.CLOSED) setLost(true);
    };
    es.onmessage = (m) => {
      let e: AgentEvent;
      try {
        e = JSON.parse(m.data as string) as AgentEvent;
      } catch {
        return;
      }
      const n = ++seq.current;
      switch (e.kind) {
        case "frame":
          if (imgRef.current && e.data) imgRef.current.src = `data:image/jpeg;base64,${e.data}`;
          setHasFrame(true);
          break;
        case "status":
          setState(e.state as AgentState);
          if (e.state !== "working") setTyping(null);
          break;
        case "url":
          setUrl(e.text ?? "");
          break;
        case "pointer":
          setPointer({ x: e.x ?? 0, y: e.y ?? 0 });
          break;
        case "click":
          setPointer({ x: e.x ?? 0, y: e.y ?? 0 });
          setRipples((r) => [...r.slice(-4), { id: n, x: e.x ?? 0, y: e.y ?? 0 }]);
          break;
        case "typing":
          setTyping(e.text ?? "");
          clearTimeout(typingTimer.current);
          typingTimer.current = setTimeout(() => setTyping(null), TYPING_MS);
          break;
        case "message":
          setLines((l) => [...l, { id: n, kind: e.role ?? "system", text: e.text ?? "" }]);
          break;
        case "step":
          setLines((l) => [...l, { id: n, kind: "step", text: e.text ?? "", failed: e.state === "failed" }]);
          break;
        case "error":
          setLines((l) => [...l, { id: n, kind: "error", text: e.text ?? "" }]);
          break;
      }
    };
    return () => {
      es.close();
      clearTimeout(typingTimer.current);
    };
  }, [id, attempt]);

  const working = state === "working";
  const control = state === "takeover";

  return (
    <div className="grid gap-4 lg:grid-cols-[minmax(0,7fr)_minmax(0,3fr)]">
      <section aria-label="Live browser" className="card-base flex min-w-0 flex-col gap-3 p-3">
        <UrlBar id={id} url={url} editable={control} />
        <Stage
          id={id}
          imgRef={imgRef}
          hasFrame={hasFrame}
          working={working}
          control={control}
          pointer={working ? pointer : null}
          ripples={ripples}
          typing={working ? typing : null}
          onRippleEnd={(rid) => setRipples((r) => r.filter((x) => x.id !== rid))}
        />
        <Controls id={id} state={state} onEnded={onEnded} />
        {lost ? (
          <div role="alert" className="alert-warning items-center justify-between">
            <span className="flex items-center gap-2">
              <Unplug aria-hidden className="size-4 shrink-0" />
              Lost the live view. The browser may have closed after 10 minutes idle.
            </span>
            <span className="flex gap-2">
              <Button size="sm" variant="outline" onClick={() => setAttempt((a) => a + 1)}>
                Reconnect
              </Button>
              <Button size="sm" variant="outline" onClick={onEnded}>
                New browser
              </Button>
            </span>
          </div>
        ) : null}
      </section>
      <div className="min-w-0 lg:relative">
        <Chat id={id} lines={lines} state={state} />
      </div>
      <p className="sr-only" aria-live="polite">
        {state === "connecting" ? "" : STATE_LABEL[state]}
      </p>
    </div>
  );
}

function UrlBar({ id, url, editable }: { id: string; url: string; editable: boolean }) {
  const [draft, setDraft] = useState<string | null>(null);
  const [pending, start] = useTransition();
  const value = draft ?? url;
  return (
    <form
      className="flex items-center gap-2"
      onSubmit={(ev) => {
        ev.preventDefault();
        if (!editable || !value.trim()) return;
        start(async () => {
          const res = await sendAgentInput(id, { type: "navigate", url: value.trim() });
          if (res.ok) setDraft(null);
          else toast.error(res.error ?? "Could not open that address.");
        });
      }}
    >
      <label htmlFor="agent-url" className="sr-only">
        Address
      </label>
      <Input
        id="agent-url"
        name="url"
        type="url"
        inputMode="url"
        autoComplete="off"
        spellCheck={false}
        readOnly={!editable}
        value={value}
        placeholder={editable ? "https://example.com…" : "The agent opens pages here"}
        onChange={(ev) => setDraft(ev.target.value)}
        className={cn("min-w-0 flex-1 font-mono text-sm", !editable && "bg-muted text-muted-foreground")}
        title={editable ? undefined : "Press Take over to type an address"}
      />
      {editable ? (
        <Button type="submit" variant="outline" disabled={pending}>
          {pending ? "Opening…" : "Go"}
        </Button>
      ) : null}
    </form>
  );
}

function Stage({
  id,
  imgRef,
  hasFrame,
  working,
  control,
  pointer,
  ripples,
  typing,
  onRippleEnd,
}: {
  id: string;
  imgRef: React.RefObject<HTMLImageElement | null>;
  hasFrame: boolean;
  working: boolean;
  control: boolean;
  pointer: { x: number; y: number } | null;
  ripples: Ripple[];
  typing: string | null;
  onRippleEnd: (id: number) => void;
}) {
  const stageRef = useRef<HTMLDivElement>(null);
  const queue = useRef<Promise<unknown>>(Promise.resolve());
  const text = useRef("");
  const textTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const wheel = useRef({ dx: 0, dy: 0, x: 0, y: 0, timer: undefined as ReturnType<typeof setTimeout> | undefined });

  // Inputs go one at a time, in order; a failure is shown and the rest continue.
  const send = useCallback(
    (input: AgentInput) => {
      queue.current = queue.current.then(async () => {
        const res = await sendAgentInput(id, input);
        if (!res.ok) toast.error(res.error ?? "The browser did not take that input.");
      });
    },
    [id],
  );
  const flushText = useCallback(() => {
    clearTimeout(textTimer.current);
    if (text.current) send({ type: "text", text: text.current });
    text.current = "";
  }, [send]);

  useEffect(() => () => clearTimeout(textTimer.current), []);

  // Page pixels from a pointer position on the scaled view.
  const toPage = (clientX: number, clientY: number) => {
    const r = stageRef.current?.getBoundingClientRect() ?? new DOMRect(0, 0, W, H);
    const x = Math.min(W - 1, Math.max(0, Math.round(((clientX - r.left) / r.width) * W)));
    const y = Math.min(H - 1, Math.max(0, Math.round(((clientY - r.top) / r.height) * H)));
    return { x, y };
  };

  return (
    <div
      ref={stageRef}
      className="agent-stage focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
      data-working={working}
      data-control={control ? "user" : "ai"}
      tabIndex={control ? 0 : -1}
      role={control ? "application" : undefined}
      aria-label={control ? "Remote browser. Click to interact; typed keys go to the page." : undefined}
      onClick={(ev) => {
        if (!control) return;
        flushText();
        stageRef.current?.focus();
        send({ type: "click", ...toPage(ev.clientX, ev.clientY) });
      }}
      onWheel={(ev) => {
        if (!control) return;
        const w = wheel.current;
        Object.assign(w, toPage(ev.clientX, ev.clientY));
        w.dx += ev.deltaX;
        w.dy += ev.deltaY;
        if (w.timer) return;
        w.timer = setTimeout(() => {
          send({ type: "wheel", x: w.x, y: w.y, dx: w.dx, dy: w.dy });
          Object.assign(w, { dx: 0, dy: 0, timer: undefined });
        }, 100);
      }}
      onKeyDown={(ev) => {
        if (!control || ev.key === "Tab") return;
        const mod = ev.ctrlKey || ev.metaKey || ev.altKey;
        if (ev.key.length === 1 && ev.key !== " " && !mod) {
          ev.preventDefault();
          text.current += ev.key;
          clearTimeout(textTimer.current);
          textTimer.current = setTimeout(flushText, TEXT_FLUSH_MS);
          return;
        }
        if (!NAMED_KEYS.has(ev.key) && !(mod && ev.key.length === 1)) return;
        ev.preventDefault();
        flushText();
        const chord = [ev.ctrlKey && "ctrl", ev.metaKey && "meta", ev.altKey && "alt", ev.shiftKey && ev.key.length > 1 && "shift"]
          .filter(Boolean)
          .join("+");
        const key = ev.key === " " ? "Space" : ev.key;
        send({ type: "key", key: chord ? `${chord}+${key}` : key });
      }}
    >
      {/* eslint-disable-next-line nextjs/no-img-element -- JPEG frames from the screencast, swapped in place */}
      <img ref={imgRef} alt="Live view of the agent's browser" width={W} height={H} className={cn("size-full select-none object-contain", !hasFrame && "invisible")} draggable={false} />
      {!hasFrame ? (
        <p className="absolute inset-0 flex items-center justify-center p-4 text-center text-sm text-muted-foreground">Waiting for the first frame…</p>
      ) : null}

      {working ? (
        <span className="agent-pill">
          <Asterisk aria-hidden className="size-3.5" />
          AI is working here
        </span>
      ) : control ? (
        <span className="agent-pill agent-pill-user">
          <Hand aria-hidden className="size-3.5" />
          You&rsquo;re in control
        </span>
      ) : null}

      {ripples.map((r) => (
        <span key={r.id} aria-hidden className="agent-ripple" style={{ "--x": r.x, "--y": r.y } as React.CSSProperties} onAnimationEnd={() => onRippleEnd(r.id)} />
      ))}
      {pointer ? (
        <span aria-hidden className="agent-pointer" style={{ "--x": pointer.x, "--y": pointer.y } as React.CSSProperties}>
          <svg viewBox="0 0 24 24" className="size-6" fill="currentColor" stroke="white" strokeWidth="1.5" strokeLinejoin="round">
            <path d="M4 2.5 19.5 12l-7 1.6L9 20.5z" />
          </svg>
          {typing !== null ? <span className="agent-typing">Typing{typing ? `: ${typing}` : "…"}</span> : null}
        </span>
      ) : null}
    </div>
  );
}

function Controls({ id, state, onEnded }: { id: string; state: AgentState | "connecting"; onEnded: () => void }) {
  const [pending, start] = useTransition();
  const [name, setName] = useState("");
  const [saving, setSaving] = useState(false);

  const run = (fn: () => Promise<{ ok?: boolean; error?: string }>, fail: string, after?: () => void) =>
    start(async () => {
      const res = await fn();
      if (res.ok) after?.();
      else toast.error(res.error ?? fail);
    });

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        {state === "working" ? (
          <Button variant="destructive" disabled={pending} onClick={() => run(() => controlAgent(id, "stop"), "Could not stop the agent.")}>
            <Square aria-hidden />
            Stop
          </Button>
        ) : null}
        {state === "working" || state === "idle" ? (
          <Button variant="outline" disabled={pending} onClick={() => run(() => controlAgent(id, "takeover"), "Could not take over.")}>
            <Hand aria-hidden />
            Take over
          </Button>
        ) : null}
        {state === "takeover" ? (
          <Button disabled={pending} onClick={() => run(() => controlAgent(id, "resume"), "Could not hand back to the AI.")}>
            <Play aria-hidden />
            Resume AI
          </Button>
        ) : null}
        {state === "idle" ? (
          <Button variant="outline" disabled={pending} aria-expanded={saving} onClick={() => setSaving((s) => !s)}>
            <Save aria-hidden />
            Save as test
          </Button>
        ) : null}
        <Button
          variant="ghost"
          className="ml-auto"
          disabled={pending}
          onClick={() => {
            if (!window.confirm("Close this browser? Steps you haven't saved as a test are lost.")) return;
            run(() => endAgentSession(id), "Could not close the browser.", onEnded);
          }}
        >
          <Power aria-hidden />
          Close browser
        </Button>
      </div>
      {saving && state === "idle" ? (
        <form
          className="flex flex-wrap items-center gap-2"
          onSubmit={(ev) => {
            ev.preventDefault();
            run(
              () => saveAgentTest(id, name),
              "Could not save the test.",
              () => {
                toast.success("Saved. Run it any time from Saved tests.");
                setSaving(false);
                setName("");
              },
            );
          }}
        >
          <label htmlFor="test-name" className="sr-only">
            Test name
          </label>
          <Input
            id="test-name"
            name="name"
            maxLength={200}
            value={name}
            onChange={(ev) => setName(ev.target.value)}
            placeholder="Search finds shoes…"
            className="min-w-0 flex-1"
          />
          <Button type="submit" disabled={pending}>
            {pending ? "Saving…" : "Save test"}
          </Button>
        </form>
      ) : null}
    </div>
  );
}

function Chat({ id, lines, state }: { id: string; lines: Line[]; state: AgentState | "connecting" }) {
  const [text, setText] = useState("");
  const [pending, start] = useTransition();
  const logRef = useRef<HTMLDivElement>(null);
  const canSend = state === "idle" || state === "error";

  useEffect(() => {
    const el = logRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [lines]);

  const submit = () => {
    const t = text.trim();
    if (!t || !canSend) return;
    start(async () => {
      const res = await sendAgentMessage(id, t);
      if (res.ok) setText("");
      else toast.error(res.error ?? "Could not send the message.");
    });
  };

  return (
    <section aria-label="Chat with the agent" className="card-base flex h-[28rem] flex-col lg:absolute lg:inset-0 lg:h-auto">
      <div className="card-header">
        <h2 className="text-sm">Chat</h2>
        <span className={cn("chip", state === "working" ? "chip-warning" : state === "takeover" ? "chip-primary" : state === "error" ? "chip-danger" : "chip-muted")}>
          <span aria-hidden className="size-1.5 rounded-pill bg-current" />
          {state === "connecting" ? "Connecting…" : STATE_LABEL[state]}
        </span>
      </div>
      <div ref={logRef} role="log" aria-label="Agent messages" className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto overscroll-contain p-3 text-sm">
        {lines.length === 0 ? (
          <p className="m-auto max-w-56 text-center text-muted-foreground">
            Try: search for &ldquo;shoes&rdquo; on https://example.com and click the second result.
          </p>
        ) : (
          lines.map((l) => <ChatLine key={l.id} line={l} />)
        )}
      </div>
      <form
        className="flex flex-col gap-2 border-t border-border p-3"
        onSubmit={(ev) => {
          ev.preventDefault();
          submit();
        }}
      >
        <label htmlFor="agent-message" className="sr-only">
          Message the agent
        </label>
        <Textarea
          id="agent-message"
          name="message"
          rows={2}
          maxLength={MAX_MESSAGE}
          value={text}
          onChange={(ev) => setText(ev.target.value)}
          onKeyDown={(ev) => {
            if (ev.key === "Enter" && !ev.shiftKey && !ev.nativeEvent.isComposing) {
              ev.preventDefault();
              submit();
            }
          }}
          placeholder={canSend ? "Tell the agent what to test…" : state === "takeover" ? "Press Resume AI to continue…" : "The agent is working…"}
          className="min-h-16 resize-none text-base sm:text-sm"
        />
        <Button type="submit" disabled={pending || !canSend || !text.trim()} className="self-end">
          <Send aria-hidden />
          {pending ? "Sending…" : "Send"}
        </Button>
      </form>
    </section>
  );
}

function ChatLine({ line }: { line: Line }) {
  switch (line.kind) {
    case "user":
      return <p className="ml-6 self-end whitespace-pre-wrap break-words rounded-lg bg-primary px-3 py-2 text-primary-foreground">{line.text}</p>;
    case "assistant":
      return <p className="mr-6 whitespace-pre-wrap break-words rounded-lg bg-muted px-3 py-2">{line.text}</p>;
    case "step":
      return <p className={cn("break-words text-xs", line.failed ? "text-destructive" : "text-muted-foreground")}>{line.text}</p>;
    case "error":
      return (
        <p role="alert" className="alert-error break-words">
          {line.text}
        </p>
      );
    default:
      return line.text.startsWith("Please take over") ? (
        <p className="break-words rounded-lg border-2 border-agent px-3 py-2 font-medium">{line.text}</p>
      ) : (
        <p className="break-words text-xs text-muted-foreground">{line.text}</p>
      );
  }
}
