"use client";

import { useState, useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import type { ReleaseNoteSettings } from "@/lib/types";
import { saveReleaseNoteSettings } from "../../../actions";

const OPTIONS = [
  {
    key: "publish_on_tag",
    label: "Publish on tag",
    hint: "When a new tag is synced, publish its notes as the GitHub Release. Needs the GitHub App with Contents: write.",
  },
  {
    key: "overwrite",
    label: "Replace hand-written releases",
    hint: "Off: a release a person wrote is left alone. shiplog always updates the releases it wrote.",
  },
] as const;

export function NotesSettingsForm({ slug, settings, manage }: { slug: string; settings: ReleaseNoteSettings; manage: boolean }) {
  const [values, setValues] = useState(settings);
  const [pending, start] = useTransition();
  const dirty = OPTIONS.some((o) => values[o.key] !== settings[o.key]);

  return (
    <section aria-labelledby="publishing" className="card-base h-fit">
      <div className="card-header">
        <h2 id="publishing">Publishing</h2>
      </div>
      <form
        className="flex flex-col gap-4 p-4"
        onSubmit={(e) => {
          e.preventDefault();
          start(async () => {
            const res = await saveReleaseNoteSettings(slug, values);
            if (!res.ok) {
              toast.error(res.error ?? "Could not save the settings.");
              return;
            }
            toast.success("Publishing settings saved");
          });
        }}
      >
        {OPTIONS.map((o) => (
          <div key={o.key} className="flex gap-3">
            <input
              type="checkbox"
              id={`notes-${o.key}`}
              name={o.key}
              aria-describedby={`notes-${o.key}-hint`}
              checked={values[o.key]}
              disabled={!manage || pending}
              onChange={(e) => setValues((v) => ({ ...v, [o.key]: e.target.checked }))}
              className="mt-0.5 size-5 shrink-0 accent-primary"
            />
            <div className="flex flex-col gap-0.5">
              <label htmlFor={`notes-${o.key}`} className="cursor-pointer text-sm font-medium">
                {o.label}
              </label>
              <p id={`notes-${o.key}-hint`} className="text-xs text-muted-foreground">
                {o.hint}
              </p>
            </div>
          </div>
        ))}
        {manage ? (
          <Button type="submit" variant="outline" disabled={pending || !dirty} className="self-start">
            {pending ? "Saving…" : "Save"}
          </Button>
        ) : (
          <p className="text-xs text-muted-foreground">Owners and admins change these.</p>
        )}
      </form>
    </section>
  );
}
