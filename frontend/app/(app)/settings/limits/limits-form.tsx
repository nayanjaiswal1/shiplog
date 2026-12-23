"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { Pencil, UserPlus } from "lucide-react";
import { useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Modal } from "@/components/modal";
import type { TaskLimits } from "@/lib/types";
import { saveLimits } from "./actions";
import { limitsSchema, limitsValues, type LimitsValues } from "./limits";

const SELECT = "h-11 w-full rounded-md border border-input bg-background px-3 font-mono text-sm shadow-card aria-invalid:border-destructive lg:h-10";

type Member = { id: string; login: string };

/** The three limit inputs; "" is no limit. With members, a member select comes first (add a person). */
function LimitsForm({
  idPrefix,
  userId,
  members,
  initial,
  hints,
  submitLabel,
  onSaved,
  onCancel,
}: {
  idPrefix: string;
  userId?: string;
  members?: Member[];
  initial?: TaskLimits;
  hints: { running: string; memory: string; queued: string };
  submitLabel: string;
  onSaved?: () => void;
  onCancel?: () => void;
}) {
  const [member, setMember] = useState(members?.[0]?.id ?? "");
  const [userError, setUserError] = useState("");
  const [formError, setFormError] = useState("");
  const form = useForm<LimitsValues>({ resolver: zodResolver(limitsSchema), defaultValues: limitsValues(initial) });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit(values: LimitsValues) {
    setFormError("");
    setUserError("");
    const res = await saveLimits(members ? member : (userId ?? ""), values);
    if (res.ok) {
      toast.success("Limits saved");
      form.reset(values);
      onSaved?.();
      return;
    }
    const fields = res.fieldErrors ?? {};
    let placed = false;
    for (const name of ["max_running", "max_memory_mib", "max_queued"] as const) {
      if (!fields[name]) continue;
      form.setError(name, { message: fields[name] }, { shouldFocus: !placed });
      placed = true;
    }
    if (fields.user_id) {
      setUserError(fields.user_id);
      placed = true;
    }
    if (!placed) setFormError(res.error ?? "Could not save the limits.");
  }

  const number = { type: "number", inputMode: "numeric", min: 0, placeholder: "No limit", className: "font-mono tabular-nums" } as const;
  return (
    <form noValidate onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-4">
      {members ? (
        <Field id={`${idPrefix}-member`} label="Member" error={userError || undefined}>
          {(a) => (
            <select {...a} value={member} onChange={(e) => setMember(e.target.value)} className={SELECT}>
              {members.map((m) => (
                <option key={m.id} value={m.id}>
                  @{m.login}
                </option>
              ))}
            </select>
          )}
        </Field>
      ) : null}
      <div className="grid gap-4 sm:grid-cols-3">
        <Field id={`${idPrefix}-running`} label="Running tasks" hint={hints.running} error={errors.max_running?.message}>
          {(a) => <Input {...a} {...form.register("max_running")} {...number} max={1000} />}
        </Field>
        <Field id={`${idPrefix}-memory`} label="Memory (MiB)" hint={hints.memory} error={errors.max_memory_mib?.message}>
          {(a) => <Input {...a} {...form.register("max_memory_mib")} {...number} step={1024} />}
        </Field>
        <Field id={`${idPrefix}-queued`} label="Queued tasks" hint={hints.queued} error={errors.max_queued?.message}>
          {(a) => <Input {...a} {...form.register("max_queued")} {...number} max={1000} />}
        </Field>
      </div>
      {formError ? (
        <p role="alert" className="alert-error break-words">
          {formError}
        </p>
      ) : null}
      <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
        {onCancel ? (
          <Button type="button" variant="outline" onClick={onCancel}>
            Cancel
          </Button>
        ) : null}
        <Button type="submit" disabled={isSubmitting || (members !== undefined && !member)}>
          {isSubmitting ? "Saving…" : submitLabel}
        </Button>
      </div>
    </form>
  );
}

const PERSON_HINTS = { running: "Empty: only the workspace's limit.", memory: "Empty: only the workspace's limit.", queued: "Empty: the workspace's default." };

/** The workspace row: running and memory for the whole workspace, queued as the default per person. */
export function WorkspaceLimitsForm({ initial, instanceQueued }: { initial: TaskLimits; instanceQueued: number }) {
  return (
    <LimitsForm
      idPrefix="ws"
      userId=""
      initial={initial}
      submitLabel="Save workspace limits"
      hints={{
        running: "Started tasks of the whole workspace, shared backends included.",
        memory: "Their memory together.",
        queued: `Waiting tasks per person. Empty: ${instanceQueued}.`,
      }}
    />
  );
}

/** Add a person (members given) or edit one (userId given), in a dialog. */
export function PersonLimitsDialog(props: { members: Member[]; login?: undefined; userId?: undefined; initial?: undefined } | { userId: string; login: string; initial: TaskLimits; members?: undefined }) {
  const dialog = useRef<HTMLDialogElement>(null);
  // A new form per opening, so an edit starts from the saved values.
  const [opened, setOpened] = useState(0);
  const adding = props.members !== undefined;
  const title = adding ? "Add a person's limits" : `Limits of @${props.login}`;
  return (
    <>
      {adding ? (
        <Button
          disabled={props.members.length === 0}
          title={props.members.length === 0 ? "Every member already has limits." : undefined}
          onClick={() => {
            setOpened((n) => n + 1);
            dialog.current?.showModal();
          }}
        >
          <UserPlus aria-hidden />
          Add person
        </Button>
      ) : (
        <Button
          variant="outline"
          size="sm"
          aria-label={`Edit @${props.login}'s limits`}
          onClick={() => {
            setOpened((n) => n + 1);
            dialog.current?.showModal();
          }}
        >
          <Pencil aria-hidden />
          Edit
        </Button>
      )}
      <Modal dialogRef={dialog} id={adding ? "add-person" : `person-${props.userId}`} title={title}>
        <div className="p-4">
          {opened ? (
            <LimitsForm
              key={opened}
              idPrefix={adding ? "add" : `p-${props.userId}`}
              members={props.members}
              userId={props.userId}
              initial={props.initial}
              hints={PERSON_HINTS}
              submitLabel={adding ? "Add limits" : "Save limits"}
              onSaved={() => dialog.current?.close()}
              onCancel={() => dialog.current?.close()}
            />
          ) : null}
        </div>
      </Modal>
    </>
  );
}
