import type { ReactNode } from "react";


// The heading every settings card and setup section opens with. One place
// for the type scale, so the cards stay a set rather than nineteen copies.
export function CardHeader({
  title,
  description,
  className,
}: {
  title: ReactNode;
  description?: ReactNode;
  className?: string;
}) {
  return (
    <div className={className}>
      <h3 className="text-body font-semibold tracking-tight">{title}</h3>
      {description && <p className="mt-1 max-w-[620px] text-small text-neutral-700">{description}</p>}
    </div>
  );
}
