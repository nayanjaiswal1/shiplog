"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { GitPullRequest, LoaderCircle, RotateCcw, Upload } from "lucide-react";
import Link from "next/link";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { useEffect, useRef, useState, useTransition } from "react";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import { cn } from "@nayanjaiswal1/kit/lib/utils";
import { Modal } from "@/components/modal";
import type { Push } from "@/lib/types";
import { createPullRequest, pullRequestDraft, pushTask } from "../actions";
import {
  BODY_ERROR,
  BRANCH_ERROR,
  defaultBranch,
  MAX_PR_BODY_BYTES,
  MAX_PR_TITLE,
  pushActive,
  pushStatusText,
  TITLE_ERROR,
  validBranch,
  isBaseBranch,
  baseBranchError,
} from "../pull-request";

/** ?pr=new opens the Create PR dialog: the push status line's Try again links there. */
const OPEN_PARAM = "pr";
const ACTIVE_REASON = "A push is running. Wait for it to finish.";

const schema = z.object({
  branch: z.string().trim().refine(validBranch, BRANCH_ERROR),
  title: z.string().trim().min(1, TITLE_ERROR).max(MAX_PR_TITLE, TITLE_ERROR),
  body: z.string().refine((v) => new TextEncoder().encode(v).length <= MAX_PR_BODY_BYTES, BODY_ERROR),
  draft: z.boolean(),
});
type Values = z.infer<typeof schema>;

type TaskRef = { id: string; number: number; title: string; branch: string; push: Push | null };

/**
 * Create PR: a button (when showButton) and its dialog. branchLocked: a push already went to task.branch, so the
 * API refuses another name. The dialog's fields start from the draft endpoint; if it fails, from the same defaults.
 */
export function CreatePullRequest({ task, showButton, branchLocked }: { task: TaskRef; showButton: boolean; branchLocked: boolean }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const router = useRouter();
  const pathname = usePathname();
  const params = useSearchParams();
  const [draft, setDraft] = useState<{ loading: boolean; base: string; error: string }>({ loading: false, base: "", error: "" });
  const [submitError, setSubmitError] = useState("");
  const form = useForm<Values>({ resolver: zodResolver(schema), defaultValues: { branch: "", title: "", body: "", draft: false } });
  const { errors, isSubmitting } = form.formState;
  const active = pushActive(task.push);

  async function open() {
    setSubmitError("");
    const fallbackBranch = task.branch || defaultBranch(task.number, task.title);
    form.reset({ branch: fallbackBranch, title: task.title, body: "", draft: false });
    setDraft({ loading: true, base: "", error: "" });
    dialog.current?.showModal();
    const res = await pullRequestDraft(task.id);
    if (!res.ok || !res.data) {
      setDraft({ loading: false, base: "", error: res.error ?? "Could not load the drafted description." });
      return;
    }
    const d = res.data;
    // Fields typed into while the draft loaded keep what was typed.
    form.reset(
      { branch: branchLocked && task.branch ? task.branch : d.branch || fallbackBranch, title: d.title || task.title, body: d.body, draft: false },
      { keepDirtyValues: true },
    );
    setDraft({ loading: false, base: d.base, error: "" });
  }

  // Opened from Try again (?pr=new); the param is dropped so a refresh does not reopen it.
  const wanted = params.get(OPEN_PARAM) === "new";
  useEffect(() => {
    if (!wanted) return;
    const next = new URLSearchParams(params);
    next.delete(OPEN_PARAM);
    router.replace(next.size ? `${pathname}?${next}` : pathname, { scroll: false });
    if (!active) void open();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs once per ?pr=new
  }, [wanted]);

  async function onSubmit(values: Values) {
    setSubmitError("");
    if (isBaseBranch(values.branch, draft.base)) {
      form.setError("branch", { message: baseBranchError(draft.base) }, { shouldFocus: true });
      return;
    }
    const res = await createPullRequest(task.id, values);
    if (res.ok) {
      dialog.current?.close();
      toast.success(`Pushing to ${res.data?.branch ?? values.branch}. The PR opens when the push is done.`);
      return;
    }
    const fields = res.fieldErrors ?? {};
    const field = (["branch", "title", "body"] as const).find((f) => fields[f]);
    if (field) form.setError(field, { message: fields[field] }, { shouldFocus: true });
    else setSubmitError(res.error ?? "Could not create the PR.");
  }

  return (
    <>
      {showButton ? (
        <Button disabled={active} title={active ? ACTIVE_REASON : undefined} onClick={() => void open()}>
          <GitPullRequest aria-hidden />
          Create PR
        </Button>
      ) : null}
      <Modal dialogRef={dialog} id="create-pr" title="Create PR">
        <form noValidate onSubmit={(e) => void form.handleSubmit(onSubmit)(e)} className="flex flex-col gap-4 p-4" aria-busy={draft.loading}>
          <p className="text-sm text-muted-foreground">
            shiplog pushes the agent&rsquo;s work to this branch on GitHub, then opens the PR{draft.base ? <> into <code className="break-all">{draft.base}</code></> : null}. It never force-pushes.
          </p>
          {draft.error ? <p className="alert-warning break-words">{draft.error} The fields start from the task instead.</p> : null}
          <Field
            id="pr-branch"
            label="Branch"
            hint={branchLocked ? "Fixed: the work was already pushed to this branch." : "A new branch on GitHub; any later push goes here too."}
            error={errors.branch?.message}
          >
            {(a) => (
              <Input {...a} {...form.register("branch")} readOnly={branchLocked} autoComplete="off" autoCapitalize="none" spellCheck={false} className="font-mono" />
            )}
          </Field>
          <Field id="pr-title" label="Title" error={errors.title?.message}>
            {(a) => <Input {...a} {...form.register("title")} autoComplete="off" />}
          </Field>
          <Field id="pr-body" label="Description" hint="Markdown. Starts from the agent's last reply." error={errors.body?.message}>
            {(a) =>
              draft.loading ? (
                <Skeleton className="h-40 w-full" />
              ) : (
                <Textarea {...a} {...form.register("body")} rows={8} className="max-h-[50dvh] font-mono text-sm" />
              )
            }
          </Field>
          <label className="flex min-h-11 cursor-pointer items-start gap-3 text-sm">
            <input type="checkbox" {...form.register("draft")} className="mt-0.5 size-5 shrink-0 accent-primary" />
            <span className="flex flex-col gap-0.5">
              <span className="font-medium">Open as draft</span>
              <span className="text-muted-foreground">Reviewers see it is not ready yet.</span>
            </span>
          </label>
          {submitError ? (
            <p role="alert" className="alert-error break-words">
              {submitError}
            </p>
          ) : null}
          <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
            <Button type="button" variant="outline" onClick={() => dialog.current?.close()}>
              Cancel
            </Button>
            <Button type="submit" disabled={isSubmitting || draft.loading}>
              {isSubmitting ? "Creating…" : "Push and create PR"}
            </Button>
          </div>
        </form>
      </Modal>
    </>
  );
}

/** Push changes: sends new work to the task's branch; its PR updates by itself. */
export function PushChangesButton({ taskId, push }: { taskId: string; push: Push | null }) {
  const [pending, start] = useTransition();
  const active = pushActive(push);
  return (
    <Button variant="outline" disabled={active || pending} title={active ? ACTIVE_REASON : undefined} onClick={() => start(() => runPush(taskId))}>
      <Upload aria-hidden />
      {pending ? "Pushing…" : "Push changes"}
    </Button>
  );
}

async function runPush(taskId: string) {
  const res = await pushTask(taskId);
  if (res.ok) toast.success(`Pushing to ${res.data?.branch ?? "the task's branch"}.`);
  else toast.error(res.error ?? "Could not push.");
}

/**
 * The line under the header about the latest push (contract m5 §8). retryOpensDialog: the failed push was to open
 * a PR that does not exist yet, so Try again reopens Create PR; otherwise it pushes again.
 */
export function PushStatus({ taskId, push, canRetry, retryOpensDialog }: { taskId: string; push: Push | null; canRetry: boolean; retryOpensDialog: boolean }) {
  const [pending, start] = useTransition();
  const text = pushStatusText(push);
  if (!push || !text) return null;
  const failed = push.status === "failed";
  return (
    <div aria-live="polite" className={cn("flex flex-wrap items-center gap-x-3 gap-y-2", failed ? "alert-error" : "text-sm text-muted-foreground")}>
      {failed ? null : <LoaderCircle aria-hidden className="size-4 shrink-0 motion-safe:animate-spin" />}
      <span className="min-w-0 flex-1 break-words">
        {failed ? text : (
          <>
            Pushing to <code className="break-all">{push.branch}</code>…
          </>
        )}
      </span>
      {failed && canRetry ? (
        retryOpensDialog ? (
          <Button asChild variant="outline" size="sm">
            <Link href={`?${OPEN_PARAM}=new`} scroll={false} className="hover:no-underline">
              <RotateCcw aria-hidden />
              Try again
            </Link>
          </Button>
        ) : (
          <Button variant="outline" size="sm" disabled={pending} onClick={() => start(() => runPush(taskId))}>
            <RotateCcw aria-hidden />
            {pending ? "Pushing…" : "Try again"}
          </Button>
        )
      ) : null}
    </div>
  );
}
