import type * as React from "react";
import { cn } from "@/shared/lib/utils";

/** Surface for a group of content; `as` keeps the right landmark (section, article, li). */
export function Card({
  className,
  as: Comp = "div",
  ...props
}: React.HTMLAttributes<HTMLElement> & { as?: "div" | "section" | "article" | "li" }) {
  return <Comp className={cn("card-base", className)} {...props} />;
}
