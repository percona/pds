import { UserPlus } from "lucide-react";
import { useState } from "react";
import { PageHeader } from "@/components/layout/page-header";
import { Button } from "@/components/ui/button";
import { useSession } from "@/features/auth";
import {
  InvitationList,
  InviteDialog,
  IssuedLinks,
  MemberList,
  useInviteOutcomes,
} from "@/features/users";

export function UsersPage() {
  const [inviting, setInviting] = useState(false);
  const { outcomes, add, addIssued, dismiss } = useInviteOutcomes();
  const organization = useSession().data?.organization ?? "your organization";

  return (
    <div className="space-y-6">
      <PageHeader
        title="Users"
        description={`Invite people to ${organization} and see who belongs to it. A user works in one Team, and an admin also manages the organization.`}
        actions={
          <Button type="button" onClick={() => setInviting(true)}>
            <UserPlus className="size-4" strokeWidth={1.5} aria-hidden="true" />
            Invite people
          </Button>
        }
      />

      <InviteDialog open={inviting} onOpenChange={setInviting} onSent={add} />

      <IssuedLinks outcomes={outcomes} onDismiss={dismiss} />

      <InvitationList onIssued={addIssued} />

      <MemberList />
    </div>
  );
}
