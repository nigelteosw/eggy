// Class strings the settings forms share for their fields: the flatter,
// tinted variant of the Input primitive. Buttons are not here: every button
// is the Button primitive, or buttonVariants on an element that cannot be one.

// An input sitting on a neutral-100 card: no border, a one-pixel inset ring.
export const FIELD = "rounded-control border-0 bg-background shadow-[inset_0_0_0_1px_var(--hairline)]";

// A labelled input in a compact grid, where the Input primitive's height and
// ring are replaced wholesale rather than layered.
export const FIELD_COMPACT =
  "h-11 w-full rounded-control border border-neutral-200 bg-background px-3.5 text-field text-foreground sm:text-small caret-accent-600 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-600/30";

export const FIELD_LABEL = "text-caption font-normal text-neutral-700";
