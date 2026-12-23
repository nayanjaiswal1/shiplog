"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { Plus, X } from "lucide-react";
import { useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { PasswordInput } from "@nayanjaiswal1/kit/ui/password-input";
import { saveSecret } from "./actions";
import { SECRET_NAME, secretValueError } from "./names";

const schema = z.object({
  name: z.string().trim().regex(SECRET_NAME, "Use capital letters, digits and _, starting with a letter (100 at most)."),
  value: z.string().superRefine((v, ctx) => {
    const message = secretValueError(v);
    if (message) ctx.addIssue({ code: "custom", message });
  }),
});
type Values = z.infer<typeof schema>;

/** Add secret (no name) or Replace (a fixed name): a button and its dialog. */
export function SecretForm({ slug, name }: { slug: string; name?: string }) {
  const dialog = useRef<HTMLDialogElement>(null);
  // Shown inside the dialog: a modal <dialog> sits in the top layer, above any toast.
  const [submitError, setSubmitError] = useState("");
  const form = useForm<Values>({ resolver: zodResolver(schema), defaultValues: { name: name ?? "", value: "" } });
  const { errors, isSubmitting } = form.formState;
  const titleId = name ? `replace-${name}-title` : "add-secret-title";

  function close() {
    dialog.current?.close();
    form.reset();
    setSubmitError("");
  }

  async function onSubmit(values: Values) {
    setSubmitError("");
    const res = await saveSecret(slug, values.name, values.value);
    if (res.ok) {
      close();
      toast.success(name ? `${values.name} replaced` : `${values.name} added`);
      return;
    }
    const fields = res.fieldErrors ?? {};
    if (fields.name && !name) form.setError("name", { message: fields.name }, { shouldFocus: true });
    else if (fields.value) form.setError("value", { message: fields.value }, { shouldFocus: true });
    else setSubmitError(res.error ?? "Could not save the secret.");
  }

  return (
    <>
      {name ? (
        <Button variant="outline" size="sm" aria-label={`Replace ${name}`} onClick={() => dialog.current?.showModal()}>
          Replace
        </Button>
      ) : (
        <Button onClick={() => dialog.current?.showModal()}>
          <Plus aria-hidden />
          Add secret
        </Button>
      )}
      <dialog
        ref={dialog}
        aria-labelledby={titleId}
        onClose={() => {
          form.reset();
          setSubmitError("");
        }}
        className="m-auto max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] max-w-lg overflow-y-auto overscroll-contain rounded-lg border border-border bg-card p-0 text-card-foreground shadow-raised backdrop:bg-foreground/40"
      >
        <div className="card-header">
          <h2 id={titleId} className="min-w-0 truncate">
            {name ? (
              <>
                Replace <span className="font-mono">{name}</span>
              </>
            ) : (
              "Add secret"
            )}
          </h2>
          <Button type="button" variant="ghost" size="icon" aria-label="Close" onClick={() => close()}>
            <X aria-hidden />
          </Button>
        </div>
        <form noValidate onSubmit={(e) => void form.handleSubmit(onSubmit)(e)} className="flex flex-col gap-4 p-4">
          {name ? null : (
            <Field id="secret-name" label="Name" hint="Capital letters, digits and _. Used as ${secrets.NAME}." error={errors.name?.message}>
              {(a) => (
                <Input
                  {...a}
                  {...form.register("name", { setValueAs: (v: string) => v.trim().toUpperCase() })}
                  placeholder="KIT_READ_TOKEN…"
                  autoComplete="off"
                  autoCapitalize="characters"
                  spellCheck={false}
                  className="font-mono"
                />
              )}
            </Field>
          )}
          <Field
            id={name ? `secret-value-${name}` : "secret-value"}
            label="Value"
            hint="Stored encrypted. It cannot be read back: to change it, replace it."
            error={errors.value?.message}
          >
            {(a) => <PasswordInput {...a} {...form.register("value")} autoComplete="new-password" spellCheck={false} className="font-mono" />}
          </Field>
          {submitError ? (
            <p role="alert" className="alert-error break-words">
              {submitError}
            </p>
          ) : null}
          <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
            <Button type="button" variant="outline" onClick={() => close()}>
              Cancel
            </Button>
            <Button type="submit" disabled={isSubmitting}>
              {isSubmitting ? "Saving…" : name ? "Replace secret" : "Add secret"}
            </Button>
          </div>
        </form>
      </dialog>
    </>
  );
}
