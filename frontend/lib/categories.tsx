import { Circle, CircleHelp, Minus, PenLine, Plus, Wrench } from "lucide-react";
import type { Category } from "@/lib/types";

/** Change categories: colour, glyph and word together, never colour alone. */
export const CATEGORIES: Record<Category, { label: string; icon: typeof Plus; text: string; bg: string }> = {
  new: { label: "New", icon: Plus, text: "text-cat-new", bg: "bg-cat-new" },
  changed: { label: "Changed", icon: PenLine, text: "text-cat-changed", bg: "bg-cat-changed" },
  fixed: { label: "Fixed", icon: Wrench, text: "text-cat-fixed", bg: "bg-cat-fixed" },
  removed: { label: "Removed", icon: Minus, text: "text-cat-removed", bg: "bg-cat-removed" },
  other: { label: "Other", icon: Circle, text: "text-cat-other", bg: "bg-cat-other/50" },
  unclassified: { label: "Unclassified", icon: CircleHelp, text: "text-muted-foreground", bg: "bg-muted-foreground/25" },
};

export const CATEGORY_ORDER = ["new", "changed", "fixed", "removed", "other", "unclassified"] as const satisfies readonly Category[];
