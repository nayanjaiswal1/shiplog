"use client";

import { ChevronRight, CircleAlert, FileCode2, Plus, Trash2, TriangleAlert } from "lucide-react";
import { useFieldArray, useWatch, type FieldErrors, type UseFormReturn } from "react-hook-form";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";
import type { ResolveResult, TaskSettings, TaskSources } from "@/lib/types";
import { DATA_LABEL, formatMiB, modeLabel, SERVICE_LABEL, SOURCE_LABEL, TYPE_LABEL } from "./labels";
import { MAX_ENV, type Instance, type SettingsValues } from "./settings-form";

export const SELECT =
  "h-11 w-full rounded-md border border-input bg-background px-3 text-sm shadow-card aria-invalid:border-destructive disabled:opacity-50 lg:h-10";

type WithSettings = { settings: SettingsValues };

const TYPES = [
  { value: "full", label: TYPE_LABEL.full },
  { value: "ui", label: TYPE_LABEL.ui },
] as const;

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

/** The collapsed Settings section of Start preview: type, data per service, memory, disk and extra env. */
export function SettingsSection<T extends WithSettings>({
  form: anyForm,
  instance,
  open,
  onOpenChange,
}: {
  form: UseFormReturn<T>;
  instance?: Instance;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  // The section only touches the settings part; narrowing the generic keeps paths checked.
  const form = anyForm as unknown as UseFormReturn<WithSettings>;
  const errors = (form.formState.errors as FieldErrors<WithSettings>).settings;
  const type = useWatch({ control: form.control, name: "settings.type" });
  const env = useFieldArray({ control: form.control, name: "settings.env" });
  const envError = errors?.env?.message ?? errors?.env?.root?.message;
  const changed = Boolean(form.formState.dirtyFields.settings);

  return (
    <details open={open} onToggle={(e) => onOpenChange(e.currentTarget.open)} className="group rounded-md border border-border">
      <summary className="flex min-h-11 cursor-pointer list-none items-center gap-2 px-3 text-sm font-medium [&::-webkit-details-marker]:hidden">
        <ChevronRight aria-hidden className="size-4 transition-transform duration-200 group-open:rotate-90 motion-reduce:transition-none" />
        Settings
        <span className="ml-auto text-xs font-normal text-muted-foreground">
          {TYPE_LABEL[type]}
          {changed ? ", changed" : ", defaults"}
        </span>
      </summary>
      <div className="flex flex-col gap-4 border-t border-border p-3">
        <FormError message={errors?.message ?? errors?.root?.message} />
        <div className="flex flex-col gap-2">
          <span id="sp-type-label" className="text-sm font-medium">
            Type
          </span>
          <Segmented
            ariaLabel="Type"
            options={TYPES}
            value={type}
            showLabels
            itemWidth="7rem"
            className="self-start"
            onChange={(v) => form.setValue("settings.type", v, { shouldDirty: true })}
          />
          <p className="text-sm text-muted-foreground">
            {type === "ui"
              ? "Runs only the UI services and the agent; the API and data come from the project's shared backend. It becomes full stack once the agent changes a backend file."
              : "Runs every service of the config with its own data."}
          </p>
          <FormError message={errors?.type?.message} />
        </div>

        {type === "full" ? (
          <fieldset className="flex flex-col gap-3">
            <legend className="mb-2 text-sm font-medium">Data</legend>
            <div className="grid gap-3 sm:grid-cols-3">
              {SERVICES.map((s) => (
                <Field key={s.name} id={`sp-data-${s.name}`} label={s.label} error={errors?.data?.[s.name]?.message}>
                  {(a) => (
                    <select {...a} {...form.register(`settings.data.${s.name}`)} className={SELECT}>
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
            hint={instance ? `Default ${formatMiB(instance.default_memory_mib)}, at most ${formatMiB(instance.max_memory_mib)}.` : "Empty uses the default."}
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
            hint={instance ? `Default ${formatMiB(instance.default_disk_mib)}, at most ${formatMiB(instance.max_disk_mib)}.` : "Empty uses the default."}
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
      </div>
    </details>
  );
}

/** One final setting with where it came from. */
export function SettingRows({ settings, sources }: { settings: TaskSettings; sources: TaskSources }) {
  const src = (k: string) => SOURCE_LABEL[sources[k] ?? "built_in"] ?? sources[k];
  const rows: [string, string, string][] = [
    ["Type", TYPE_LABEL[settings.type], src("type")],
    ...(settings.type === "full"
      ? (["postgres", "redis", "minio"] as const).map((s): [string, string, string] => [SERVICE_LABEL[s], DATA_LABEL[settings.data[s]], src(`data.${s}`)])
      : []),
    ["Memory", formatMiB(settings.memory_mib), src("memory_mib")],
    ["Disk", formatMiB(settings.disk_mib), src("disk_mib")],
  ];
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
      <SettingRows settings={result.settings} sources={result.sources} />
    </>
  );
}
