import { PageHeader } from "@/components/layout/page-header";
import { SendFeedbackButton } from "@/features/feedback";
import { ContactSupportButton, TicketList, useSupportAvailability } from "@/features/support";

export function SupportPage() {
  const support = useSupportAvailability();

  return (
    <div className="space-y-6">
      <PageHeader
        title="Support"
        description="Your cases with Percona support, from ServiceNow."
        actions={
          <>
            <SendFeedbackButton />
            {support.connected ? <ContactSupportButton variant="default" /> : null}
          </>
        }
      />

      <TicketList />
    </div>
  );
}
