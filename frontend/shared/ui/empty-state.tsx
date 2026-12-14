import type * as React from "react";
import { cn } from "@/shared/lib/utils";

/** Empty list or screen: icon, title, one sentence, and the next action. */
export function EmptyState({
  icon,
  title,
  children,
  action,
  className,
}: {
  icon: React.ReactNode;
  title: string;
  children?: React.ReactNode;
  action?: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("empty-state", className)}>
      <span aria-hidden className="empty-state-icon [&_svg]:size-5">
        {icon}
      </span>
      <h2 className="text-base">{title}</h2>
      {children ? <div className="max-w-sm text-sm text-muted-foreground">{children}</div> : null}
      {action ? <div className="mt-2 flex flex-wrap justify-center gap-2">{action}</div> : null}
    </div>
  );
}
