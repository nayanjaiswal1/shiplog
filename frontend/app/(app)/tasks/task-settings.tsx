"use client";

import { Check, ChevronRight, CircleAlert, FileCode2, Plus, Trash2, TriangleAlert } from "lucide-react";
import { useId, useState } from "react";
import { useFieldArray, useWatch, type FieldErrors, type UseFormReturn } from "react-hook-form";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import type { ResolveResult, TaskSettings, TaskSources, TemplateRef } from "@/lib/types";
import { AGENT_LABEL, DATA_LABEL, formatMiB, formatMinutes, modeLabel, SERVICE_LABEL, sourceLabel, TYPE_LABEL } from "./labels";
import { AGENTS, idleMinutes, LABEL, MAX_ENV, MAX_IDLE_MINUTES, MAX_LABELS, MAX_RULES, MIN_IDLE_MINUTES, type InheritedRule, type Instance, type SettingsValues } from "./settings-form";

export const SELECT =
  "h-11 w-full rounded-md border border-input bg-background px-3 text-sm shadow-card aria-invalid:border-destructive disabled:opacity-50 lg:h-10";

type WithSettings = { settings: SettingsValues };

const TYPES = [
  { value: "full", label: TYPE_LABEL.full },
  { value: "ui", label: TYPE_LABEL.ui },
] as const;
const NOT_SET = { value: "", label: "Not set" } as const;
const AGENT_OPTIONS = AGENTS.map((a) => ({ value: a, label: AGENT_LABEL[a] }));

const SERVICES = [
  { name: "postgres", label: "Postgres", choices: ["auto", "shared", "container"] },
  { name: "redis", label: "Redis", choices: ["auto", "container"] },
  { name: "minio", label: "MinIO", choices: ["auto", "shared", "container"] },
] as const;

function FormError({ id, message }: { id?: string; message?: string }) {
  if (!message) return null;
  return (
    <p id={id} role="alert" className="text-sm text-destructive">
      {message}
    </p>
  );
}

/**
 * The collapsed Settings section: type, data per service, memory, disk, extra env, agent, model, rules, the text
 * around the prompt and runner labels. mode "task" (Start dialog) starts at what the template brings; mode "layer"
 * (template dialog) offers "Not set" and sends only what is set.
 */
export function SettingsSection<T extends WithSettings>({
  form: anyForm,
  instance,
  open,
  onOpenChange,
  mode = "task",
  base,
  inheritedRules = [],
  runnerLabels = [],
}: {
  form: UseFormReturn<T>;
  instance?: Instance;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mode?: "task" | "layer";
  /** What the template and the project's default bring (Start dialog): fields still at it say so. */
  base?: SettingsValues;
  inheritedRules?: InheritedRule[];
  /** Labels of the runners this workspace may use. */
  runnerLabels?: string[];
}) {
  // The section only touches the settings part; narrowing the generic keeps paths checked.
  const form = anyForm as unknown as UseFormReturn<WithSettings>;
  const errors = (form.formState.errors as FieldErrors<WithSettings>).settings;
  const [type, agent, labels, before, after, model, idle] = useWatch({
    control: form.control,
    name: ["settings.type", "settings.agent", "settings.labels", "settings.prompt_before", "settings.prompt_after", "settings.model", "settings.idle_minutes"],
  });
  const env = useFieldArray({ control: form.control, name: "settings.env" });
  const rules = useFieldArray({ control: form.control, name: "settings.rules" });
  const envError = errors?.env?.message ?? errors?.env?.root?.message;
  const rulesError = errors?.rules?.message ?? errors?.rules?.root?.message;
  const changed = Boolean(form.formState.dirtyFields.settings);
  const layer = mode === "layer";
  const fromTemplate = (v: string, b: string | undefined) => (b && v.trim() === b.trim() ? "From the template or the project's default. Change it to override it for this task." : undefined);

  return (
    <details open={open} onToggle={(e) => onOpenChange(e.currentTarget.open)} className="group rounded-md border border-border">
      <summary className="flex min-h-11 cursor-pointer list-none items-center gap-2 px-3 text-sm font-medium [&::-webkit-details-marker]:hidden">
        <ChevronRight aria-hidden className="size-4 transition-transform duration-200 group-open:rotate-90 motion-reduce:transition-none" />
        Settings
        <span className="ml-auto text-xs font-normal text-muted-foreground">
          {type ? TYPE_LABEL[type] : "Type not set"}
          {changed ? ", changed" : layer ? "" : ", defaults"}
        </span>
      </summary>
      <div className="flex flex-col gap-4 border-t border-border p-3">
        <FormError message={errors?.message ?? errors?.root?.message} />
        <div className="flex flex-col gap-2">
          <span id="sp-type-label" className="text-sm font-medium">
            Type
          </span>
          <Segmented<SettingsValues["type"]>
            ariaLabel="Type"
            options={layer ? [NOT_SET, ...TYPES] : TYPES}
            value={type}
            showLabels
            itemWidth="7rem"
            className="self-start"
            onChange={(v) => form.setValue("settings.type", v, { shouldDirty: true })}
          />
          <p className="text-sm text-muted-foreground">
            {type === "ui"
              ? "Runs only the UI services and the agent; the API and data come from the project's shared backend. It becomes full stack once the agent changes a backend file."
              : type === "full"
                ? "Runs every service of the config with its own data."
                : "The task, the project's default template or the built-in Full stack decides."}
          </p>
          <FormError message={errors?.type?.message} />
        </div>

        {type !== "ui" ? (
          <fieldset className="flex flex-col gap-3">
            <legend className="mb-2 text-sm font-medium">Data</legend>
            <div className="grid gap-3 sm:grid-cols-3">
              {SERVICES.map((s) => (
                <Field key={s.name} id={`sp-data-${s.name}`} label={s.label} error={errors?.data?.[s.name]?.message}>
                  {(a) => (
                    <select {...a} {...form.register(`settings.data.${s.name}`)} className={SELECT}>
                      {layer ? <option value="">Not set</option> : null}
                      {s.choices.map((c) => (
                        <option key={c} value={c}>
                          {DATA_LABEL[c]}
                        </option>
                      ))}
                    </select>
                  )}
                </Field>
              ))}
            </div>
            <FormError message={errors?.data?.message ?? errors?.data?.root?.message} />
          </fieldset>
        ) : (
          <FormError message={errors?.data?.message} />
        )}

        <div className="grid gap-3 sm:grid-cols-2">
          <Field
            id="sp-memory"
            label="Memory (MiB)"
            hint={instance ? `Default ${formatMiB(instance.default_memory_mib)}, at most ${formatMiB(instance.max_memory_mib)}.` : layer ? "Empty is not set." : "Empty uses the default."}
            error={errors?.memory_mib?.message}
          >
            {(a) => (
              <Input
                {...a}
                {...form.register("settings.memory_mib")}
                type="number"
                inputMode="numeric"
                min={256}
                max={instance?.max_memory_mib}
                step={256}
                placeholder={instance ? String(instance.default_memory_mib) : "Default"}
                className="font-mono tabular-nums"
              />
            )}
          </Field>
          <Field
            id="sp-disk"
            label="Disk (MiB)"
            hint={instance ? `Default ${formatMiB(instance.default_disk_mib)}, at most ${formatMiB(instance.max_disk_mib)}.` : layer ? "Empty is not set." : "Empty uses the default."}
            error={errors?.disk_mib?.message}
          >
            {(a) => (
              <Input
                {...a}
                {...form.register("settings.disk_mib")}
                type="number"
                inputMode="numeric"
                min={1024}
                max={instance?.max_disk_mib}
                step={1024}
                placeholder={instance ? String(instance.default_disk_mib) : "Default"}
                className="font-mono tabular-nums"
              />
            )}
          </Field>
          <Field
            id="sp-idle"
            label="Sleep after (minutes)"
            hint={
              fromTemplate(idle, base?.idle_minutes) ??
              `It sleeps after this long without a visit; opening it wakes it. ${MIN_IDLE_MINUTES} to ${MAX_IDLE_MINUTES}; empty ${layer ? "is not set" : "uses the default"}.`
            }
            error={errors?.idle_minutes?.message}
          >
            {(a) => (
              <Input
                {...a}
                {...form.register("settings.idle_minutes")}
                type="number"
                inputMode="numeric"
                min={MIN_IDLE_MINUTES}
                max={MAX_IDLE_MINUTES}
                step={5}
                placeholder="Default"
                className="font-mono tabular-nums"
              />
            )}
          </Field>
        </div>

        <fieldset className="flex min-w-0 flex-col gap-2">
          <legend className="mb-1 text-sm font-medium">Extra environment</legend>
          <p className="text-sm text-muted-foreground">Set on every service of the config after its own values. Written as is; nothing is expanded.</p>
          {env.fields.map((f, i) => {
            const rowErr = errors?.env?.[i];
            return (
              <div key={f.id} className="flex flex-col gap-1">
                <div className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto] items-start gap-2">
                  <Input
                    {...form.register(`settings.env.${i}.name`)}
                    aria-label={`Name ${i + 1}`}
                    aria-invalid={Boolean(rowErr?.name)}
                    placeholder="FEATURE_FLAG…"
                    autoComplete="off"
                    autoCapitalize="none"
                    spellCheck={false}
                    className="font-mono"
                  />
                  <Input
                    {...form.register(`settings.env.${i}.value`)}
                    aria-label={`Value ${i + 1}`}
                    aria-invalid={Boolean(rowErr?.value)}
                    placeholder="on…"
                    autoComplete="off"
                    spellCheck={false}
                    className="font-mono"
                  />
                  <Button type="button" variant="ghost" size="icon" aria-label={`Remove value ${i + 1}`} onClick={() => env.remove(i)}>
                    <Trash2 aria-hidden />
                  </Button>
                </div>
                <FormError message={rowErr?.name?.message ?? rowErr?.value?.message} />
              </div>
            );
          })}
          <FormError message={envError} />
          <div className="flex items-center gap-3">
            <Button type="button" variant="outline" size="sm" disabled={env.fields.length >= MAX_ENV} onClick={() => env.append({ name: "", value: "" })}>
              <Plus aria-hidden />
              Add value
            </Button>
            {env.fields.length >= MAX_ENV ? <span className="text-xs text-muted-foreground">At most {MAX_ENV} values.</span> : null}
          </div>
        </fieldset>

        <div className="grid gap-4 sm:grid-cols-2">
          <div className="flex flex-col gap-2">
            <span className="text-sm font-medium">Agent</span>
            <Segmented<SettingsValues["agent"]>
              ariaLabel="Agent"
              options={layer ? [NOT_SET, ...AGENT_OPTIONS] : AGENT_OPTIONS}
              value={agent}
              showLabels
              className="self-start"
              onChange={(v) => form.setValue("settings.agent", v, { shouldDirty: true })}
            />
            <FormError message={errors?.agent?.message} />
          </div>
          <Field
            id="sp-model"
            label="Model"
            hint={fromTemplate(model, base?.model) ?? (layer ? "Empty is not set." : "Empty uses the agent's default.")}
            error={errors?.model?.message}
          >
            {(a) => (
              <Input {...a} {...form.register("settings.model")} placeholder="Agent's default" autoComplete="off" autoCapitalize="none" spellCheck={false} className="font-mono" />
            )}
          </Field>
        </div>

        <fieldset className="flex min-w-0 flex-col gap-2">
          <legend className="mb-1 text-sm font-medium">Rules</legend>
          <p className="text-sm text-muted-foreground">
            The agent gets these with every message. {layer ? "They come after the project's default template's rules." : "Yours come after the ones below."}
          </p>
          {inheritedRules.length ? (
            <ul aria-label="Rules from templates" className="flex flex-col gap-1.5">
              {inheritedRules.map((r, i) => (
                <li key={`${r.source}-${i}`} className="flex min-w-0 items-start gap-2 rounded-md bg-muted/40 px-3 py-2 text-sm">
                  <span className="min-w-0 flex-1 whitespace-pre-wrap break-words">{r.text}</span>
                  <span className="shrink-0 text-xs text-muted-foreground">{r.source === "project" ? "Project default" : "Template"}</span>
                </li>
              ))}
            </ul>
          ) : null}
          {rules.fields.map((f, i) => {
            const rowErr = errors?.rules?.[i]?.text?.message;
            return (
              <div key={f.id} className="flex flex-col gap-1">
                <div className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-2">
                  <Textarea
                    {...form.register(`settings.rules.${i}.text`)}
                    aria-label={`Rule ${i + 1}`}
                    aria-invalid={Boolean(rowErr)}
                    rows={2}
                    placeholder="Write a failing test first…"
                    className="min-h-11 resize-y text-base sm:text-sm"
                  />
                  <Button type="button" variant="ghost" size="icon" aria-label={`Remove rule ${i + 1}`} onClick={() => rules.remove(i)}>
                    <Trash2 aria-hidden />
                  </Button>
                </div>
                <FormError message={rowErr} />
              </div>
            );
          })}
          <FormError message={rulesError} />
          <div className="flex items-center gap-3">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={inheritedRules.length + rules.fields.length >= MAX_RULES}
              onClick={() => rules.append({ text: "" })}
            >
              <Plus aria-hidden />
              Add rule
            </Button>
            {inheritedRules.length + rules.fields.length >= MAX_RULES ? (
              <span className="text-xs text-muted-foreground">At most {MAX_RULES} rules in all.</span>
            ) : null}
          </div>
        </fieldset>

        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            id="sp-before"
            label="Text before the prompt"
            hint={fromTemplate(before, base?.prompt_before) ?? "Added before the first message, with a blank line."}
            error={errors?.prompt_before?.message}
          >
            {(a) => <Textarea {...a} {...form.register("settings.prompt_before")} rows={2} className="resize-y text-base sm:text-sm" />}
          </Field>
          <Field
            id="sp-after"
            label="Text after the prompt"
            hint={fromTemplate(after, base?.prompt_after) ?? "Added after the first message, with a blank line."}
            error={errors?.prompt_after?.message}
          >
            {(a) => <Textarea {...a} {...form.register("settings.prompt_after")} rows={2} className="resize-y text-base sm:text-sm" />}
          </Field>
        </div>

        <LabelsInput
          id="sp-labels"
          legend="Runner labels"
          hint={
            layer
              ? "A task runs only on a runner with all of them. None selected is not set."
              : "The task runs only on a runner with all of them; it waits while those runners are busy or stopped."
          }
          value={labels}
          suggestions={runnerLabels}
          error={errors?.labels?.message ?? errors?.labels?.root?.message}
          onChange={(v) => form.setValue("settings.labels", v, { shouldDirty: true })}
        />
      </div>
    </details>
  );
}

/**
 * Runner labels as toggle chips: the suggestions (labels runners have) and the picked ones, plus a box to add a
 * new one. Used by the settings section and the runner dialog.
 */
export function LabelsInput({
  id,
  legend,
  hint,
  value,
  suggestions,
  error,
  onChange,
}: {
  id: string;
  legend: string;
  hint?: string;
  value: string[];
  suggestions: string[];
  error?: string;
  onChange: (labels: string[]) => void;
}) {
  const [draft, setDraft] = useState("");
  const [draftError, setDraftError] = useState("");
  const hintId = useId();
  const all = [...new Set([...suggestions, ...value])].sort();
  const full = value.length >= MAX_LABELS;

  function add() {
    const label = draft.trim().toLowerCase();
    if (!label) return;
    if (!LABEL.test(label)) {
      setDraftError("Use lower-case letters, digits and -, at most 40, starting and ending with a letter or digit.");
      return;
    }
    setDraftError("");
    setDraft("");
    if (!value.includes(label) && !full) onChange([...value, label].sort());
  }

  return (
    <fieldset className="flex min-w-0 flex-col gap-2" aria-describedby={hint ? hintId : undefined}>
      <legend className="mb-1 text-sm font-medium">{legend}</legend>
      {hint ? (
        <p id={hintId} className="text-sm text-muted-foreground">
          {hint}
        </p>
      ) : null}
      {all.length ? (
        <ul className="flex flex-wrap gap-2">
          {all.map((l) => {
            const on = value.includes(l);
            return (
              <li key={l}>
                <button
                  type="button"
                  aria-pressed={on}
                  disabled={!on && full}
                  onClick={() => onChange(on ? value.filter((x) => x !== l) : [...value, l].sort())}
                  className={`chip touch-target min-h-9 cursor-pointer font-mono transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${on ? "chip-primary" : "chip-muted"}`}
                >
                  {on ? <Check aria-hidden className="size-3" /> : <Plus aria-hidden className="size-3" />}
                  {l}
                </button>
              </li>
            );
          })}
        </ul>
      ) : (
        <p className="text-sm text-muted-foreground">No runner has labels yet.</p>
      )}
      <div className="flex gap-2">
        <Input
          id={id}
          value={draft}
          aria-label={`New ${legend.toLowerCase()}`}
          aria-invalid={Boolean(draftError)}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              add();
            }
          }}
          disabled={full}
          placeholder="gpu…"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          className="font-mono"
        />
        <Button type="button" variant="outline" onClick={add} disabled={full || !draft.trim()}>
          Add
        </Button>
      </div>
      <FormError message={draftError || error} />
      {full ? <span className="text-xs text-muted-foreground">At most {MAX_LABELS} labels.</span> : null}
    </fieldset>
  );
}

/** Names for the "Template" and "Project" sources, when known. */
type SourceNames = { template?: TemplateRef | null; project?: TemplateRef | null };

/** One final setting with where it came from. */
export function SettingRows({ settings, sources, names }: { settings: TaskSettings; sources: TaskSources; names?: SourceNames }) {
  const src = (k: string) => sourceLabel(sources[k], names);
  const rows: [string, string, string][] = [
    ["Type", TYPE_LABEL[settings.type], src("type")],
    ...(settings.type === "full"
      ? (["postgres", "redis", "minio"] as const).map((s): [string, string, string] => [SERVICE_LABEL[s], DATA_LABEL[settings.data[s]], src(`data.${s}`)])
      : []),
    ["Memory", formatMiB(settings.memory_mib), src("memory_mib")],
    ["Disk", formatMiB(settings.disk_mib), src("disk_mib")],
    ["Sleep after", formatMinutes(idleMinutes(settings)), src("idle_minutes")],
    // Rows stored before milestone 4 are normalized by the API; the fallbacks only guard a missing field.
    ["Agent", AGENT_LABEL[settings.agent] ?? settings.agent ?? AGENT_LABEL.claude, src("agent")],
    ["Model", settings.model || "Agent's default", src("model")],
    ["Labels", settings.labels?.length ? settings.labels.join(", ") : "Any runner", src("labels")],
  ];
  const texts = (["prompt_before", "prompt_after"] as const).filter((k) => settings[k]);
  const env = Object.keys(settings.env ?? {}).sort();
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-3 gap-y-1.5 text-sm">
      {rows.map(([label, value, source]) => (
        <div key={label} className="contents">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="min-w-0 truncate">{value}</dd>
          <dd className="text-xs text-muted-foreground">{source}</dd>
        </div>
      ))}
      {env.map((name) => (
        <div key={name} className="contents">
          <dt className="text-muted-foreground">Env</dt>
          <dd className="min-w-0 truncate font-mono text-xs" title={name}>
            {name}
          </dd>
          <dd className="text-xs text-muted-foreground">{src(`env.${name}`)}</dd>
        </div>
      ))}
      {texts.map((k) => (
        <div key={k} className="contents">
          <dt className="text-muted-foreground">{k === "prompt_before" ? "Before prompt" : "After prompt"}</dt>
          <dd className="min-w-0 truncate" title={settings[k]}>
            {settings[k]}
          </dd>
          <dd className="text-xs text-muted-foreground">{src(k)}</dd>
        </div>
      ))}
      {(settings.rules ?? []).map((rule, i) => (
        <div key={`rule-${i}`} className="contents">
          <dt className="text-muted-foreground">Rule {i + 1}</dt>
          <dd className="min-w-0 whitespace-pre-wrap break-words">{rule}</dd>
          <dd className="text-xs text-muted-foreground">{src(`rules.${i}`)}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Choices of plan.Data with their reasons. */
export function ChoiceList({ choices }: { choices: ResolveResult["choices"] }) {
  return (
    <ul className="flex flex-col gap-2 text-sm">
      {choices.map((c) => (
        <li key={c.service} className="flex min-w-0 flex-col">
          <span>
            <span className="font-medium">{SERVICE_LABEL[c.service]}</span>
            <span className="text-muted-foreground">: </span>
            {modeLabel(c)}
          </span>
          <span className="break-words text-muted-foreground">{c.reason}</span>
        </li>
      ))}
    </ul>
  );
}

/** "What will be created": the resolve answer, its loading and its failure. */
export function WhatWillBeCreated({ state }: { state: { status: "idle" } | { status: "loading" } | { status: "error"; message: string } | { status: "ok"; result: ResolveResult } }) {
  return (
    <section aria-labelledby="sp-created" aria-live="polite" aria-busy={state.status === "loading"} className="flex flex-col gap-3 rounded-md border border-border bg-muted/40 p-3">
      <h3 id="sp-created" className="text-sm font-medium">
        What will be created
      </h3>
      {state.status === "idle" ? (
        <p className="text-sm text-muted-foreground">Pick a repo and a branch to see the final settings and data before you start.</p>
      ) : state.status === "loading" ? (
        <div className="flex flex-col gap-2" aria-label="Checking">
          <Skeleton className="h-4 w-3/4" />
          <Skeleton className="h-4 w-1/2" />
          <Skeleton className="h-4 w-2/3" />
        </div>
      ) : state.status === "error" ? (
        <p className="flex items-start gap-2 text-sm text-destructive">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          {state.message}
        </p>
      ) : (
        <ResolveView result={state.result} />
      )}
    </section>
  );
}

function ResolveView({ result }: { result: ResolveResult }) {
  const { config } = result;
  return (
    <>
      <p className="flex min-w-0 items-center gap-2 text-sm">
        <FileCode2 aria-hidden className="size-4 shrink-0 text-muted-foreground" />
        {config.found ? (
          <>
            <span className="truncate">.shiplog/preview.yml found</span>
            <span className={`chip ${config.approved ? "chip-success" : "chip-warning"}`}>{config.approved ? "Approved" : "Needs approval"}</span>
          </>
        ) : (
          <span className="text-muted-foreground">No .shiplog/preview.yml at this branch.</span>
        )}
      </p>
      {result.problems.length ? (
        <ul className="flex flex-col gap-2">
          {result.problems.map((p) => (
            <li key={p} className="alert-warning break-words">
              <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
              {p}
            </li>
          ))}
        </ul>
      ) : null}
      {result.choices.length ? <ChoiceList choices={result.choices} /> : null}
      {result.template || result.project_default ? (
        <p className="min-w-0 break-words text-sm text-muted-foreground">
          {result.template ? (
            <>
              Template <span className="font-medium text-foreground">{result.template.name}</span>
            </>
          ) : null}
          {result.template && result.project_default ? ", over " : null}
          {result.project_default ? (
            <>
              {result.template ? "the" : "The"} project default <span className="font-medium text-foreground">{result.project_default.name}</span>
            </>
          ) : null}
          .
        </p>
      ) : null}
      <SettingRows settings={result.settings} sources={result.sources} names={{ template: result.template, project: result.project_default }} />
    </>
  );
}
