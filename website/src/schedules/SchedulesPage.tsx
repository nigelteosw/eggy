import { PageShell } from "../components/ui/page-shell";
import { PageHeader } from "../components/ui/page-header";
import { buttonVariants } from "../components/ui/button";
import { SchedulesCard } from "./SchedulesCard";

// The Scheduled destination. Schedules are created by asking Eggy in chat, so
// this page lists what is pending, lets the owner cancel one, and offers a
// shortcut to start a schedule in chat.
export function SchedulesPage({
  onOpenSidebar,
  onNewSchedule,
}: {
  onOpenSidebar?: () => void;
  onNewSchedule?: () => void;
}) {
  return (
    <PageShell>
        <PageHeader
          title="Scheduled"
          description="Everything Eggy will do on a timer, soonest first. Ask in chat to create one; cancel it here."
          onOpenSidebar={onOpenSidebar}
          action={
            onNewSchedule ? (
              <button type="button" onClick={onNewSchedule} className={buttonVariants({ size: "sm" })}>
                New schedule in chat
              </button>
            ) : undefined
          }
          className="pb-1"
        />

        <SchedulesCard />
    </PageShell>
  );
}
