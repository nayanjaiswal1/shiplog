"use client";

import { Toaster as Sonner, type ToasterProps } from "sonner";

/** App toast surface, mounted once in the root layout with the chosen theme. */
export function Toaster(props: ToasterProps) {
  return <Sonner closeButton richColors className="toaster group" position="bottom-right" {...props} />;
}
