"use client";

import { Globe, Power, Save, Send } from "lucide-react";
import { useEffect, useRef, useState, useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@/shared/ui/button";
import { Input } from "@/shared/ui/input";
import { Textarea } from "@/shared/ui/textarea";
import type { ChatState } from "@/lib/types";
import { agentClose, agentSave, agentSend, agentState } from "../../../actions";

const POLL_MS = 1500;

const ENTRY: Record<ChatState["log"][number]["role"], string> = {
  user: "self-end max-w-[85%] rounded-lg bg-primary px-3 py-2 text-primary-foreground",
  agent: "max-w-[85%] rounded-lg bg-muted px-3 py-2",
  reply: "max-w-[85%] rounded-lg border border-border bg-card px-3 py-2",
  check: "text-xs text-muted-foreground",
  error: "alert-error",
};

/** Chat with Claude while it drives a real browser; save what it did as a test. */
export function BrowserAgent({ slug, initial, ready }: { slug: string; initial: ChatState; ready: boolean }) {
  const [state, setState] = useState(initial);
  const [message, setMessage] = useState("");
  const [saving, setSaving] = useState(false);
  const [title, setTitle] = useState("");
  const [feature, setFeature] = useState("");
  const [pending, start] = useTransition();
  const logRef = useRef<HTMLOListElement>(null);

  useEffect(() => {
    if (!state.working) return;
    const id = setInterval(async () => {
      const res = await agentState(slug);
      if (res.ok && res.data) setState(res.data);
    }, POLL_MS);
    return () => clearInterval(id);
  }, [state.working, slug]);

  useEffect(() => {
    logRef.current?.scrollTo({ top: logRef.current.scrollHeight });
  }, [state.log.length]);

  function send() {
    const text = message.trim();
    if (!text || state.working) return;
    start(async () => {
      const res = await agentSend(slug, text);
      if (!res.ok || !res.data) {
        toast.error(res.error ?? "Could not reach the agent.");
        return;
      }
      setMessage("");
      setState(res.data);
    });
  }

  function save() {
    start(async () => {
      const res = await agentSave(slug, { title: title.trim(), feature: feature.trim() });
      if (!res.ok) {
        toast.error(Object.values(res.fieldErrors ?? {})[0] ?? res.error ?? "Could not save the test.");
        return;
      }
      toast.success("Saved as a test");
      setSaving(false);
      setTitle("");
      const next = await agentState(slug);
      if (next.ok && next.data) setState(next.data);
    });
  }

  function close() {
    start(async () => {
      const res = await agentClose(slug);
      if (res.ok && res.data) setState(res.data);
      else toast.error(res.error ?? "Could not close the browser.");
    });
  }

  const status = state.working ? "Working" : state.open ? "Ready" : "Closed";
  return (
    <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_22rem]">
      <section aria-labelledby="live-view" className="card-base flex min-w-0 flex-col gap-3 p-3">
        <h2 id="live-view" className="sr-only">
          Live view
        </h2>
        <div className="flex min-h-10 items-center gap-2 rounded-md border border-border bg-muted px-3 font-mono text-sm">
          <Globe aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          <span className="truncate">{state.url || "about:blank"}</span>
        </div>
        <div className="relative aspect-[16/10] overflow-hidden rounded-md border border-border bg-muted">
          {state.shot ? (
            // A JPEG frame from the agent's headless browser; next/image cannot optimise a per-user API image.
            // eslint-disable-next-line @next/next/no-img-element
            <img
              src={`/api/projects/${slug}/qa/agent/screen?t=${state.shot}`}
              alt={`Live view of the agent's browser at ${state.url}`}
              className="size-full object-contain object-top"
            />
          ) : (
            <p className="absolute inset-0 flex items-center justify-center p-6 text-center text-sm text-muted-foreground">
              {state.open ? "Waiting for the first frame…" : "Tell the agent what to test. The browser shows up here."}
            </p>
          )}
        </div>
        {saving ? (
          <form
            className="flex flex-col gap-2 sm:flex-row"
            onSubmit={(e) => {
              e.preventDefault();
              save();
            }}
          >
            <Input aria-label="Test title" placeholder="Test title, e.g. Search and open a product" value={title} onChange={(e) => setTitle(e.target.value)} maxLength={200} required />
            <Input aria-label="Feature" placeholder="Feature, e.g. Search" value={feature} onChange={(e) => setFeature(e.target.value)} maxLength={60} required className="sm:w-40" />
            <Button type="submit" disabled={pending || !title.trim() || !feature.trim()}>
              Save
            </Button>
            <Button type="button" variant="ghost" onClick={() => setSaving(false)}>
              Cancel
            </Button>
          </form>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="outline" disabled={pending || state.working || state.steps === 0} onClick={() => setSaving(true)}>
              <Save aria-hidden />
              Save as test{state.steps ? ` (${state.steps} steps)` : ""}
            </Button>
            <Button variant="ghost" className="ml-auto" disabled={pending || !state.open || state.working} onClick={close}>
              <Power aria-hidden />
              Close browser
            </Button>
          </div>
        )}
      </section>

      <section aria-labelledby="agent-chat" className="card-base flex max-h-[40rem] min-h-[24rem] flex-col">
        <div className="card-header">
          <h2 id="agent-chat">Chat</h2>
          <span className={`chip ${state.working ? "chip-primary" : state.open ? "chip-success" : "chip-muted"}`}>
            <span aria-hidden className={`size-1.5 rounded-pill bg-current ${state.working ? "animate-pulse" : ""}`} />
            {status}
          </span>
        </div>
        <ol ref={logRef} aria-live="polite" className="flex flex-1 flex-col gap-2 overflow-y-auto p-3 text-sm">
          {state.log.length === 0 ? (
            <li className="m-auto max-w-60 text-center text-muted-foreground">Describe a flow in plain words, e.g. &ldquo;Search for shoes and open the second result.&rdquo;</li>
          ) : (
            state.log.map((e, i) => (
              <li key={i} className={`whitespace-pre-wrap break-words ${ENTRY[e.role]}`}>
                {e.text}
              </li>
            ))
          )}
          {state.working ? <li className="text-xs text-muted-foreground">Working…</li> : null}
        </ol>
        <form
          className="flex flex-col gap-2 border-t border-border p-3"
          onSubmit={(e) => {
            e.preventDefault();
            send();
          }}
        >
          <Textarea
            aria-label="Message to the agent"
            placeholder={ready ? "Tell the agent what to test…" : "Add your Anthropic key in Settings → AI testing first."}
            rows={3}
            value={message}
            maxLength={4000}
            disabled={!ready}
            onChange={(e) => setMessage(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey) {
                e.preventDefault();
                send();
              }
            }}
          />
          <Button type="submit" className="self-end" disabled={!ready || pending || state.working || !message.trim()}>
            <Send aria-hidden />
            Send
          </Button>
        </form>
      </section>
    </div>
  );
}
