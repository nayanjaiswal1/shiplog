"use client";

import { X } from "lucide-react";
import type { RefObject } from "react";
import { Button } from "@nayanjaiswal1/kit/ui/button";

/**
 * A native modal <dialog> with the card header and a Close button. The caller keeps the ref and calls
 * showModal(); Escape and Close shut it. Errors inside belong in the dialog: it sits above any toast.
 */
export function Modal({
  dialogRef,
  id,
  title,
  children,
}: {
  dialogRef: RefObject<HTMLDialogElement | null>;
  /** Prefix for the title id. */
  id: string;
  title: string;
  children: React.ReactNode;
}) {
  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={`${id}-title`}
      className="m-auto max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] max-w-lg overflow-y-auto overscroll-contain rounded-lg border border-border bg-card p-0 text-card-foreground shadow-raised backdrop:bg-foreground/40"
    >
      <div className="card-header">
        <h2 id={`${id}-title`} className="min-w-0 truncate">
          {title}
        </h2>
        <Button type="button" variant="ghost" size="icon" aria-label="Close" onClick={() => dialogRef.current?.close()}>
          <X aria-hidden />
        </Button>
      </div>
      {children}
    </dialog>
  );
}
