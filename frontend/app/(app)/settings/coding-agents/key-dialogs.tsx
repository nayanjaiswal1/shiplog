"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { KeyRound, Pencil, Plus, RefreshCw } from "lucide-react";
import { useRef, useState } from "react";
import { Controller, useForm, useWatch, type FieldPath } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { PasswordInput } from "@nayanjaiswal1/kit/ui/password-input";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { TagInput } from "@nayanjaiswal1/kit/ui/tag-input";
import type { ActionResult } from "@nayanjaiswal1/kit/api/server";
import { Modal } from "@/components/modal";
import type { AgentKey } from "@/lib/types";
import { addKey, editKey, replaceKeyValue } from "./actions";
import { keyNameSchema, keyValueSchema, limitsSchema, MAX_KEY_PROJECTS, MAX_RPM, MAX_TOKENS, type KeySettings } from "./rules";

const UNREACHABLE = "Could not reach Anthropic to check the key.";

const whole = (max: number) =>
  z
    .string()
    .trim()
    .regex(/^\d*$/, "Use a whole number, or leave it empty for no limit.")
    .refine((s) => Number(s || 0) <= max, `Use at most ${max.toLocaleString("en")}.`);

const formSchema = z
  .object({
    name: keyNameSchema,
    scope: z.enum(["workspace", "personal"]),
    value: z.string(),
    task_tokens: whole(MAX_TOKENS),
    day_tokens: whole(MAX_TOKENS),
    requests_per_minute: whole(MAX_RPM),
    models: limitsSchema.shape.models,
    all_projects: z.boolean(),
    projects: z.array(z.string()),
  })
  .superRefine((v, ctx) => {
    if (!v.all_projects && v.projects.length === 0) ctx.addIssue({ code: "custom", path: ["projects"], message: "Pick at least one project, or allow all." });
    if (!v.all_projects && v.projects.length > MAX_KEY_PROJECTS) ctx.addIssue({ code: "custom", path: ["projects"], message: `At most ${MAX_KEY_PROJECTS} projects.` });
  });
type Values = z.infer<typeof formSchema>;

// Adding also checks the value; editing never sends one.
const addSchema = formSchema.superRefine((v, ctx) => {
  const r = keyValueSchema.safeParse(v.value);
  if (!r.success) ctx.addIssue({ code: "custom", path: ["value"], message: r.error.issues[0]?.message ?? "Paste the whole key." });
});

type ProjectOption = { slug: string; name: string };

function settingsOf(v: Values): KeySettings {
  return {
    name: v.name,
    limits: {
      task_tokens: Number(v.task_tokens || 0),
      day_tokens: Number(v.day_tokens || 0),
      requests_per_minute: Number(v.requests_per_minute || 0),
      models: v.models,
    },
    projects: v.all_projects ? null : v.projects,
  };
}

function defaults(key: AgentKey | undefined, canWorkspace: boolean): Values {
  const num = (n: number | undefined) => (n ? String(n) : "");
  return {
    name: key?.name ?? "",
    scope: key?.scope ?? (canWorkspace ? "workspace" : "personal"),
    value: "",
    task_tokens: num(key?.limits.task_tokens),
    day_tokens: num(key?.limits.day_tokens),
    requests_per_minute: num(key?.limits.requests_per_minute),
    models: key?.limits.models ?? [],
    all_projects: !key?.projects,
    projects: key?.projects?.map((p) => p.slug) ?? [],
  };
}

// API field names (contracts §4.1) to form fields.
const FIELD: Record<string, FieldPath<Values>> = {
  name: "name",
  scope: "scope",
  value: "value",
  limits: "task_tokens",
  "limits.task_tokens": "task_tokens",
  "limits.day_tokens": "day_tokens",
  "limits.requests_per_minute": "requests_per_minute",
  "limits.models": "models",
  projects: "projects",
};

/**
 * Add key (no key) or Edit (a key): name, scope and value when adding; limits and projects in both.
 * Projects outside the first page the caller can see still stay selected when editing.
 */
export function KeyDialog({
  agentKey,
  scope,
  canWorkspace,
  projects,
}: {
  agentKey?: AgentKey;
  /** Adding: the scope picked first (each Add button on a page passes its own, which also keeps ids apart). */
  scope?: AgentKey["scope"];
  canWorkspace: boolean;
  projects: ProjectOption[];
}) {
  const adding = !agentKey;
  const fid = adding ? `add-${scope ?? "key"}` : `edit-${agentKey.id}`;
  const initial = () => {
    const d = defaults(agentKey, canWorkspace);
    return scope && (scope === "personal" || canWorkspace) ? { ...d, scope } : d;
  };
  const dialog = useRef<HTMLDialogElement>(null);
  const [submitError, setSubmitError] = useState<SubmitErr>(null);
  const form = useForm<Values>({
    resolver: zodResolver(adding ? addSchema : formSchema),
    defaultValues: initial(),
  });
  const { errors, isSubmitting } = form.formState;
  const allProjects = useWatch({ control: form.control, name: "all_projects" });
  const scopeValue = useWatch({ control: form.control, name: "scope" });
  // Projects the key already has, even when they are past the first page of the picker.
  const options = [...projects, ...(agentKey?.projects ?? []).filter((p) => !projects.some((o) => o.slug === p.slug))];

  function open() {
    form.reset(initial());
    setSubmitError(null);
    dialog.current?.showModal();
  }

  async function onSubmit(v: Values) {
    setSubmitError(null);
    const res: ActionResult<AgentKey> = adding ? await addKey({ ...settingsOf(v), scope: v.scope, value: v.value.trim() }) : await editKey(agentKey.id, settingsOf(v));
    if (res.ok) {
      dialog.current?.close();
      toast.success(adding ? `Added ${v.name.trim()}` : `Saved ${v.name.trim()}`);
      return;
    }
    if (res.status === 502) {
      setSubmitError({ text: `${UNREACHABLE} Try again.`, retry: true });
      return;
    }
    let focused = false;
    for (const [apiField, message] of Object.entries(res.fieldErrors ?? {})) {
      const name = FIELD[apiField];
      if (!name) continue;
      form.setError(name, { message }, { shouldFocus: !focused });
      focused = true;
    }
    if (!focused) setSubmitError({ text: res.error ?? (adding ? "Could not add the key." : "Could not save the key."), retry: false });
  }

  const submit = () => form.handleSubmit(onSubmit)();
  const title = adding ? "Add Claude API key" : `Edit ${agentKey.name}`;

  return (
    <>
      {adding ? (
        <Button onClick={open}>
          <Plus aria-hidden />
          Add key
        </Button>
      ) : (
        <Button variant="outline" size="sm" onClick={open}>
          <Pencil aria-hidden />
          Edit
        </Button>
      )}
      <Modal dialogRef={dialog} id={fid} title={title}>
        <form
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }} className="flex flex-col gap-4 p-4">
          <Field id={`${fid}-name`} label="Name" hint="Shown on tasks and in usage. For example: team key." error={errors.name?.message}>
            {(a) => <Input {...a} {...form.register("name")} placeholder="team key…" autoComplete="off" maxLength={100} />}
          </Field>

          {adding ? (
            <fieldset className="flex flex-col gap-2">
              <legend className="mb-2 text-sm font-medium">Who can use it</legend>
              <Controller
                control={form.control}
                name="scope"
                render={({ field }) => (
                  <Segmented
                    ariaLabel="Who can use it"
                    showLabels
                    itemWidth="9rem"
                    value={field.value}
                    onChange={field.onChange}
                    options={canWorkspace ? [{ value: "workspace", label: "Whole workspace" }, { value: "personal", label: "Only me" }] : [{ value: "personal", label: "Only me" }]}
                  />
                )}
              />
              <p className="text-sm text-muted-foreground">
                {scopeValue === "workspace"
                  ? "Every member's tasks can use it. Owners and admins manage it."
                  : canWorkspace
                    ? "Only your tasks use it, and only you see it."
                    : "Only your tasks use it, and only you see it. Owners and admins add workspace keys."}
              </p>
            </fieldset>
          ) : null}

          {adding ? (
            <Field id={`${fid}-value`} label="API key" hint="Stored encrypted. Only the last 4 characters are shown again." error={errors.value?.message}>
              {(a) => <PasswordInput {...a} {...form.register("value")} placeholder="sk-ant-…" autoComplete="off" spellCheck={false} autoCapitalize="none" className="font-mono" />}
            </Field>
          ) : null}

          <details className="group rounded-md border border-border" open={!adding || undefined}>
            <summary className="flex min-h-11 cursor-pointer items-center px-3 text-sm font-medium">Limits (optional)</summary>
            <div className="flex flex-col gap-4 border-t border-border p-3">
              <div className="grid gap-4 sm:grid-cols-2">
                <Field id={`${fid}-tt`} label="Tokens per task" error={errors.task_tokens?.message}>
                  {(a) => <Input {...a} {...form.register("task_tokens")} inputMode="numeric" placeholder="No limit" autoComplete="off" />}
                </Field>
                <Field id={`${fid}-dt`} label="Tokens per day" error={errors.day_tokens?.message}>
                  {(a) => <Input {...a} {...form.register("day_tokens")} inputMode="numeric" placeholder="No limit" autoComplete="off" />}
                </Field>
              </div>
              <Field id={`${fid}-rpm`} label="Requests per minute" error={errors.requests_per_minute?.message}>
                {(a) => <Input {...a} {...form.register("requests_per_minute")} inputMode="numeric" placeholder="No limit" autoComplete="off" className="sm:w-48" />}
              </Field>
              <Field id={`${fid}-models`} label="Models" hint="Press Enter after each. Empty allows any model." error={errors.models?.message ?? errors.models?.[0]?.message}>
                {(a) => (
                  <Controller
                    control={form.control}
                    name="models"
                    render={({ field }) => <TagInput {...a} value={field.value} onChange={field.onChange} placeholder="claude-sonnet-4-5…" />}
                  />
                )}
              </Field>
            </div>
          </details>

          <fieldset className="flex flex-col gap-2">
            <legend className="mb-2 text-sm font-medium">Projects</legend>
            <label className="flex min-h-11 cursor-pointer items-center gap-2 text-sm lg:min-h-9">
              <input type="radio" checked={allProjects} onChange={() => form.setValue("all_projects", true)} className="size-4 accent-primary" />
              All projects, including new ones
            </label>
            <label className="flex min-h-11 cursor-pointer items-center gap-2 text-sm lg:min-h-9">
              <input type="radio" checked={!allProjects} onChange={() => form.setValue("all_projects", false)} className="size-4 accent-primary" disabled={options.length === 0} />
              Only these projects
            </label>
            {!allProjects ? (
              <Controller
                control={form.control}
                name="projects"
                render={({ field }) => (
                  <div className="flex max-h-48 flex-col overflow-y-auto overscroll-contain rounded-md border border-border px-3 py-1" aria-describedby={errors.projects ? `${fid}-projects-error` : undefined}>
                    {options.map((p) => (
                      <label key={p.slug} className="flex min-h-11 min-w-0 cursor-pointer items-center gap-2 text-sm lg:min-h-9">
                        <input
                          type="checkbox"
                          className="size-4 shrink-0 accent-primary"
                          checked={field.value.includes(p.slug)}
                          onChange={(e) => field.onChange(e.target.checked ? [...field.value, p.slug] : field.value.filter((s) => s !== p.slug))}
                        />
                        <span className="truncate">{p.name}</span>
                      </label>
                    ))}
                  </div>
                )}
              />
            ) : null}
            {errors.projects?.message ? (
              <p id={`${fid}-projects-error`} role="alert" className="text-sm text-destructive">
                {errors.projects.message}
              </p>
            ) : null}
          </fieldset>

          <SubmitError error={submitError} pending={isSubmitting} retry={() => void submit()} />
          <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
            <Button type="button" variant="outline" onClick={() => dialog.current?.close()}>
              Cancel
            </Button>
            <Button type="submit" disabled={isSubmitting}>
              {isSubmitting ? (adding ? "Checking key…" : "Saving…") : adding ? "Add key" : "Save key"}
            </Button>
          </div>
        </form>
      </Modal>
    </>
  );
}

type SubmitErr = { text: string; retry: boolean } | null;

/** The dialog's own error line; a 502 from the key check offers Retry. */
function SubmitError({ error, pending, retry }: { error: SubmitErr; pending: boolean; retry: () => void }) {
  if (!error) return null;
  return (
    <div role="alert" className="alert-error flex-wrap items-center justify-between break-words">
      <span className="min-w-0">{error.text}</span>
      {error.retry ? (
        <Button type="button" variant="outline" size="sm" disabled={pending} onClick={retry}>
          <RefreshCw aria-hidden />
          Retry
        </Button>
      ) : null}
    </div>
  );
}

const replaceSchema = z.object({ value: keyValueSchema });

/** Replace: a new value for the same key; limits, projects and tasks stay. */
export function ReplaceDialog({ agentKey }: { agentKey: AgentKey }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [submitError, setSubmitError] = useState<SubmitErr>(null);
  const form = useForm<{ value: string }>({ resolver: zodResolver(replaceSchema), defaultValues: { value: "" } });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit({ value }: { value: string }) {
    setSubmitError(null);
    const res = await replaceKeyValue(agentKey.id, value.trim());
    if (res.ok) {
      dialog.current?.close();
      toast.success(`Replaced the value of ${agentKey.name}`);
      return;
    }
    if (res.status === 502) setSubmitError({ text: `${UNREACHABLE} Try again.`, retry: true });
    else if (res.fieldErrors?.value) form.setError("value", { message: res.fieldErrors.value }, { shouldFocus: true });
    else setSubmitError({ text: res.error ?? "Could not replace the key.", retry: false });
  }
  const submit = () => form.handleSubmit(onSubmit)();

  return (
    <>
      <Button
        variant="outline"
        size="sm"
        onClick={() => {
          form.reset({ value: "" });
          setSubmitError(null);
          dialog.current?.showModal();
        }}
      >
        <KeyRound aria-hidden />
        Replace
      </Button>
      <Modal dialogRef={dialog} id={`replace-${agentKey.id}`} title={`Replace ${agentKey.name}`}>
        <form
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }} className="flex flex-col gap-4 p-4">
          <p className="text-sm text-muted-foreground">
            The current value ends in <span className="font-mono">…{agentKey.last4}</span>. Tasks using this key switch to the new value with their next request.
          </p>
          <Field id={`replace-${agentKey.id}-value`} label="New API key" hint="Stored encrypted. Only the last 4 characters are shown again." error={errors.value?.message}>
            {(a) => <PasswordInput {...a} {...form.register("value")} placeholder="sk-ant-…" autoComplete="off" spellCheck={false} autoCapitalize="none" className="font-mono" />}
          </Field>
          <SubmitError error={submitError} pending={isSubmitting} retry={() => void submit()} />
          <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
            <Button type="button" variant="outline" onClick={() => dialog.current?.close()}>
              Cancel
            </Button>
            <Button type="submit" disabled={isSubmitting}>
              {isSubmitting ? "Checking key…" : "Replace key"}
            </Button>
          </div>
        </form>
      </Modal>
    </>
  );
}
