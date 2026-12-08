import * as React from "react";
import { cn } from "../../lib/utils";

/**
 * A checkbox rendered as a track-and-thumb switch. Backed by a real
 * <input type="checkbox"> so form semantics, labels and keyboard handling
 * come for free -- only the visuals are custom.
 */
export function Switch({
  checked,
  onCheckedChange,
  label,
  description,
  trailing = false,
  className,
  disabled,
}: {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  label: React.ReactNode;
  // A line under the label, aligned with the label's text rather than the
  // track, as a settings row reads.
  description?: React.ReactNode;
  // In a settings row the switch sits at the end and the words fill the row.
  trailing?: boolean;
  className?: string;
  disabled?: boolean;
}) {
  return (
    <label
      className={cn(
        "group inline-flex min-h-11 cursor-pointer gap-3 text-small text-foreground",
        description && "py-2.5",
        description && !trailing ? "items-start" : "items-center",
        trailing && "w-full flex-row-reverse justify-between gap-6",
        className,
      )}
    >
      <span className="relative inline-flex h-[22px] w-[38px] shrink-0 items-center">
        <input
          type="checkbox"
          checked={checked}
          disabled={disabled}
          onChange={(event) => onCheckedChange(event.target.checked)}
          className="peer sr-only"
        />
        <span
          className={cn(
            "h-[22px] w-[38px] rounded-full bg-neutral-300 transition-colors",
            "peer-checked:bg-primary peer-disabled:opacity-50",
            "peer-focus-visible:ring-2 peer-focus-visible:ring-ring/40 peer-focus-visible:ring-offset-2 peer-focus-visible:ring-offset-background",
          )}
        />
        <span
          className={cn(
            "pointer-events-none absolute left-[2px] h-[18px] w-[18px] rounded-full bg-neutral-100 shadow-subtle transition-transform",
            checked && "translate-x-4",
          )}
        />
      </span>
      {description ? (
        <span className="flex select-none flex-col gap-0.5 pt-0.5">
          <span>{label}</span>
          <span className="text-caption text-neutral-700">{description}</span>
        </span>
      ) : (
        <span className="select-none">{label}</span>
      )}
    </label>
  );
}
