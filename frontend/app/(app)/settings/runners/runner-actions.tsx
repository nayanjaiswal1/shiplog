"use client";

import { Pause, Pencil, Play } from "lucide-react";
import { useRef, useState, useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Modal } from "@/components/modal";
import type { Runner } from "@/lib/types";
import { updateRunner } from "../../tasks/actions";
import { LabelsInput } from "../../tasks/task-settings";

/** "Stop new tasks" drains a runner (it keeps its tasks); "Take new tasks" lets it claim again. */
export function AcceptingButton({ runner }: { runner: Pick<Runner, "id" | "name" | "accepting"> }) {
  const [pending, start] = useTransition();
  const next = !runner.accepting;
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await updateRunner(runner.id, { accepting: next });
          if (res.ok) toast.success(next ? `${runner.name} takes new tasks again` : `${runner.name} takes no new tasks; its tasks keep running`);
          else toast.error(res.error ?? "Could not change the runner.");
        })
      }
    >
      {next ? <Play aria-hidden /> : <Pause aria-hidden />}
      {pending ? "Saving…" : next ? "Take new tasks" : "Stop new tasks"}
    </Button>
  );
}

/** Rename a runner and set its labels. */
export function EditRunnerDialog({ runner, suggestions }: { runner: Pick<Runner, "id" | "name" | "labels">; suggestions: string[] }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [name, setName] = useState(runner.name);
  const [labels, setLabels] = useState(runner.labels ?? []);
  const [errors, setErrors] = useState<{ name?: string; labels?: string; form?: string }>({});
  const [pending, start] = useTransition();

  function open() {
    setName(runner.name);
    setLabels(runner.labels ?? []);
    setErrors({});
    dialog.current?.showModal();
  }

  function save(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim() || name.trim().length > 100) {
      setErrors({ name: "Name it in 1 to 100 characters." });
      return;
    }
    start(async () => {
      const res = await updateRunner(runner.id, { name, labels });
      if (res.ok) {
        toast.success(`Saved ${name.trim()}`);
        dialog.current?.close();
        return;
      }
      const f = res.fieldErrors ?? {};
      setErrors({ name: f.name, labels: f.labels, form: f.name || f.labels ? undefined : (res.error ?? "Could not save the runner.") });
    });
  }

  return (
    <>
      <Button variant="outline" size="sm" onClick={open}>
        <Pencil aria-hidden />
        Edit
      </Button>
      <Modal dialogRef={dialog} id={`runner-${runner.id}`} title={`Edit ${runner.name}`}>
        <form onSubmit={save} noValidate className="flex flex-col gap-4 p-4 text-left">
          <Field id={`runner-${runner.id}-name`} label="Name" error={errors.name}>
            {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />}
          </Field>
          <LabelsInput
            id={`runner-${runner.id}-labels`}
            legend="Labels"
            hint="A task with labels runs only on a runner that has all of them. Tasks already here stay."
            value={labels}
            suggestions={suggestions}
            error={errors.labels}
            onChange={setLabels}
          />
          {errors.form ? (
            <p role="alert" className="alert-error break-words">
              {errors.form}
            </p>
          ) : null}
          <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
            <Button type="button" variant="outline" onClick={() => dialog.current?.close()}>
              Cancel
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? "Saving…" : "Save runner"}
            </Button>
          </div>
        </form>
      </Modal>
    </>
  );
}
