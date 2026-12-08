import type { ReactNode } from "react";
import { cn } from "../../lib/utils";

// Group is a settings list: related rows in one tinted container, a hairline
// between each, as a phone's settings app draws them. It replaces a stack of
// separate tinted boxes, one per toggle or option, which gave every control
// the same weight and no grouping. A row is at least 52 px, so a switch or
// radio in it is a comfortable target; a section of the page is one or more
// groups under a CardHeader, and sections sit well apart (ConfigPage, the
// Customize tabs).
export function Group({ children, className, label }: { children: ReactNode; className?: string; label?: string }) {
  return (
    <div role={label ? "group" : undefined} aria-label={label} className={cn("flex flex-col overflow-hidden rounded-control bg-neutral-100", className)}>
      {children}
    </div>
  );
}

// The divider is an inset shadow rather than a border, so it adds no height
// and the first row needs none.
export const GROUP_ROW = "flex min-h-[52px] items-center gap-3 px-4 py-2 shadow-[inset_0_1px_0_var(--hairline)] first:shadow-none";

export function GroupRow({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn(GROUP_ROW, className)}>{children}</div>;
}

// A <details> as a row of a Group: the summary is the row, and the opened
// content sits under it inside the same container.
export const GROUP_DISCLOSURE = "px-4 open:pb-4 shadow-[inset_0_1px_0_var(--hairline)] first:shadow-none";
