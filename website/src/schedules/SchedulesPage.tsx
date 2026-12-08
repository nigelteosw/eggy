import { PageShell } from "../components/ui/page-shell";
import { PageHeader } from "../components/ui/page-header";
import { SchedulesCard } from "./SchedulesCard";

// The Scheduled destination. Schedules are created by asking Eggy in chat, so
// this page only lists what is pending and lets the owner cancel one. The
// page header says so once; the list under it has no heading of its own,
// which only repeated the page's title.
export function SchedulesPage({ onSessionExpired, onOpenSidebar }: { onSessionExpired: () => void; onOpenSidebar?: () => void }) {
  return (
    <PageShell>
        <PageHeader
          title="Scheduled"
          description="Everything Eggy will do on a timer, soonest first. Ask in chat to create one; cancel it here."
          onOpenSidebar={onOpenSidebar}
          className="pb-1"
        />

        <SchedulesCard onSessionExpired={onSessionExpired} />
    </PageShell>
  );
}
