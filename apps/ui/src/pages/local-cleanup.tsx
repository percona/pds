import { TriangleAlert } from "lucide-react";
import { PageHeader } from "@/components/layout/page-header";
import {
  CommandBlock,
  GuideRefusal,
  Mono,
  Step,
  onSavedContext,
  useGuideTarget,
} from "@/features/environments";

/**
 * How to remove what a --local join installed. Nothing in AWS belongs to such an
 * environment, and disconnecting leaves its Kubernetes cluster as it is. It renders
 * from the route alone because the environment is usually gone from the
 * environments list by the time anyone reads it.
 */
export function LocalCleanupPage() {
  const { name, namespace, problem } = useGuideTarget();

  if (problem) {
    return <GuideRefusal title="Remove a local environment" problem={problem} />;
  }

  return (
    <div className="space-y-6">
      <PageHeader
        title="Remove a local environment"
        description={`Disconnecting ${name} leaves PDS and its databases on your local Kubernetes cluster. The join created nothing in AWS, so there is nothing to delete there.`}
      />

      <Step title="What is lost">
        <p className="flex items-center gap-2 text-sm font-medium text-destructive">
          <TriangleAlert className="size-4" strokeWidth={1.5} aria-hidden="true" />
          <span>Irreversible</span>
        </p>
        <p className="text-sm text-muted-foreground">
          Both ways below delete every database on {name} and every backup. Backups are stored on
          the same Kubernetes cluster, so nothing can bring them back.
        </p>
      </Step>

      <Step title="Delete the whole Kubernetes cluster">
        <p className="text-sm text-muted-foreground">
          This is the simplest way when you made the Kubernetes cluster only to try PDS. It deletes
          everything else on it too. With kind, find its name, then delete it:
        </p>
        <CommandBlock command="kind get clusters" />
        <CommandBlock
          command={
            "printf 'Name to delete: '; read -r KIND_CLUSTER; kind delete cluster --name \"${KIND_CLUSTER:?}\""
          }
        />
        <p className="text-sm text-muted-foreground">
          If kind runs no other Kubernetes cluster here, remove the load balancer as well:
        </p>
        <CommandBlock command="docker rm -f cloud-provider-kind" />
        <p className="text-sm text-muted-foreground">
          With Docker Desktop, open Settings, then Kubernetes, and reset the Kubernetes cluster.
        </p>
      </Step>

      <Step title="Or keep the Kubernetes cluster and remove PDS">
        <p className="text-sm text-muted-foreground">
          Point kubectl at the Kubernetes cluster of <Mono>{name}</Mono>, then run this. It saves
          the context and prints it: check that it is the right one. The commands below stop unless
          kubectl is still on it.
        </p>
        <CommandBlock
          command={`export CONTEXT="$(kubectl config current-context)"; echo "$CONTEXT"`}
        />
        <p className="text-sm text-muted-foreground">
          Delete the databases and backups first, and wait until this finishes: the software that
          cleans up after them has to be running still. If a backup is running, let it end before
          you start.
        </p>
        <CommandBlock
          command={[
            `${onSavedContext} &&`,
            "kubectl delete kustomizations.kustomize.toolkit.fluxcd.io instances platform --namespace flux-system --ignore-not-found &&",
            "kubectl delete gitrepositories.source.toolkit.fluxcd.io hub --namespace flux-system --ignore-not-found &&",
            `kubectl delete instances.core.openeverest.io --all --namespace ${namespace} &&`,
            `kubectl delete perconaxtradbclusters.pxc.percona.com,perconapgclusters.pgv2.percona.com,perconaservermongodbs.psmdb.percona.com --all --namespace ${namespace} &&`,
            `kubectl delete backups.backup.openeverest.io --all --namespace ${namespace} &&`,
            `kubectl delete backupstorages.backup.openeverest.io --all --namespace ${namespace}`,
          ].join("\n")}
        />
        <p className="text-sm text-muted-foreground">
          Then remove PDS and the namespaces the join made. Leave out <Mono>flux-system</Mono> if
          you used it before the join.
        </p>
        <CommandBlock
          command={[
            `${onSavedContext} &&`,
            "helm uninstall pds --namespace everest-system &&",
            "kubectl delete validatingwebhookconfigurations percona-xtradbcluster-webhook --ignore-not-found &&",
            "kubectl delete clusterrolebindings,clusterroles pds-support-agent pds-support-proxy pds-support-read pds-support-admin --ignore-not-found &&",
            `kubectl delete namespace ${namespace} pds-support everest-system flux-system`,
          ].join("\n")}
        />
      </Step>

      <Step title="Disconnect the environment">
        <p className="text-sm text-muted-foreground">
          If you have not yet, open Environments, choose <Mono>{name}</Mono>, then Settings, and
          click Disconnect. That removes it from this control plane.
        </p>
      </Step>
    </div>
  );
}
