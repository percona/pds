import { engines, type DatabaseEngine } from "@/features/databases";
import { findProfile, profiles, type ProfileId } from "@/features/profiles";
import { nodeAllocatable, type NodeRoom } from "./node-specs";
import type { SizeChoice } from "./environment-size";

/**
 * How many databases of each profile and engine a plan holds. A cell left out
 * is zero.
 */
export type Counts = Partial<Record<ProfileId, Partial<Record<DatabaseEngine, number>>>>;

/**
 * One pod to place. Pods that share a `spread` key go on different nodes,
 * which is how a database's members stay apart.
 */
export type Pod = {
  cpuMillis: number;
  memoryMiB: number;
  spread?: string;
};

/**
 * The platform's total on one environment, measured at the top of its range:
 * 0.52 vCPU fixed plus 0.18 vCPU per node in kube-system, and 1.16 vCPU of
 * OpenEverest, monitoring and Flux; 2.28 GiB of memory.
 */
const platformCpuFixedMillis = 520 + 1160;
const platformCpuPerNodeMillis = 180;
const platformMemoryMiB = Math.round(2.28 * 1024);

/** A PostgreSQL proxy replica reserves this much; a MySQL proxy reserves nothing. */
const postgresqlProxy = { cpuMillis: 210, memoryMiB: Math.round(0.13 * 1024) };

/**
 * A MongoDB member also runs its backup agent: a Dev member with backup needs
 * about 1.3 vCPU where the profile says 1, and the memory rounds to the same
 * 2 GiB. It is not measured for the other profiles, so every member gets it.
 */
const mongodbBackupAgentCpuMillis = 300;

/** What one member reserves of CPU: the cores asked for, plus its engine's sidecars. */
export function memberCpuMillis(engine: DatabaseEngine, cpuCores: number): number {
  return cpuCores * 1000 + (engine === "mongodb" ? mongodbBackupAgentCpuMillis : 0);
}

/** The share of a node's free room kept spare for uneven placement. */
const spareShare = 0.1;

/** The platform's share of one node: its total, split evenly across the nodes. */
export function platformShare(nodeCount: number): NodeRoom {
  return {
    cpuMillis: (platformCpuFixedMillis + platformCpuPerNodeMillis * nodeCount) / nodeCount,
    memoryMiB: platformMemoryMiB / nodeCount,
  };
}

/** What databases may take of a node's free room: all but the spare. */
export function withSpare(free: NodeRoom): NodeRoom {
  return {
    cpuMillis: Math.max(Math.floor(free.cpuMillis * (1 - spareShare)), 0),
    memoryMiB: Math.max(Math.floor(free.memoryMiB * (1 - spareShare)), 0),
  };
}

/** One room per node of a size: what the node can schedule, less the platform and the spare. */
export function planningRooms(size: Pick<SizeChoice, "nodeType" | "nodeCount">): NodeRoom[] {
  const allocatable = nodeAllocatable(size.nodeType);
  const share = platformShare(size.nodeCount);
  const room = withSpare({
    cpuMillis: allocatable.cpuMillis - share.cpuMillis,
    memoryMiB: allocatable.memoryMiB - share.memoryMiB,
  });

  return Array.from({ length: size.nodeCount }, () => ({ ...room }));
}

/** The pods of one database. `key` tells its members apart from another database's. */
export function databasePods(engine: DatabaseEngine, profileId: ProfileId, key: string): Pod[] {
  const profile = findProfile(profileId);
  const members: Pod[] = Array.from({ length: profile.members }, () => ({
    cpuMillis: memberCpuMillis(engine, profile.cpuCores),
    memoryMiB: profile.memoryGb * 1024,
    spread: key,
  }));
  if (engine !== "postgresql") {
    return members;
  }
  const proxies: Pod[] = members.map(() => ({ ...postgresqlProxy }));

  return [...members, ...proxies];
}

/**
 * Whether every pod fits, biggest first, each on the node with the most CPU
 * left. It is an estimate for planning: the scheduler may place them
 * differently.
 */
export function fitsPods(rooms: NodeRoom[], pods: Pod[]): boolean {
  const free = rooms.map((room) => ({ ...room, spreads: new Set<string>() }));
  const ordered = [...pods].sort((a, b) => b.cpuMillis - a.cpuMillis || b.memoryMiB - a.memoryMiB);

  for (const pod of ordered) {
    let best: (typeof free)[number] | undefined;
    for (const node of free) {
      const room = node.cpuMillis >= pod.cpuMillis && node.memoryMiB >= pod.memoryMiB;
      const apart = pod.spread === undefined || !node.spreads.has(pod.spread);
      if (room && apart && (best === undefined || node.cpuMillis > best.cpuMillis)) {
        best = node;
      }
    }
    if (best === undefined) {
      return false;
    }
    best.cpuMillis -= pod.cpuMillis;
    best.memoryMiB -= pod.memoryMiB;
    if (pod.spread !== undefined) {
      best.spreads.add(pod.spread);
    }
  }

  return true;
}

function countOf(counts: Counts, profile: ProfileId, engine: DatabaseEngine): number {
  return counts[profile]?.[engine] ?? 0;
}

function podsOfCounts(counts: Counts): Pod[] {
  const pods: Pod[] = [];
  for (const profile of profiles) {
    for (const engine of engines) {
      for (let index = 0; index < countOf(counts, profile.id, engine.id); index += 1) {
        pods.push(...databasePods(engine.id, profile.id, `${profile.id}-${engine.id}-${index}`));
      }
    }
  }

  return pods;
}

export function fitsCounts(rooms: NodeRoom[], counts: Counts): boolean {
  return fitsPods(rooms, podsOfCounts(counts));
}

/** Whether the plan still fits with one more database of this profile and engine. */
export function canAddOne(
  rooms: NodeRoom[],
  counts: Counts,
  profile: ProfileId,
  engine: DatabaseEngine,
): boolean {
  return fitsCounts(
    rooms,
    withCount(counts, profile, engine, countOf(counts, profile, engine) + 1),
  );
}

export function withCount(
  counts: Counts,
  profile: ProfileId,
  engine: DatabaseEngine,
  count: number,
): Counts {
  return { ...counts, [profile]: { ...counts[profile], [engine]: count } };
}

export type Removal = { profile: ProfileId; engine: DatabaseEngine; count: number };

/**
 * Removes databases, the one that needs most first, until what is left fits.
 * Of two kinds that need the same CPU, the one with more memory goes first.
 */
export function trimToFit(
  rooms: NodeRoom[],
  counts: Counts,
): { counts: Counts; removed: Removal[] } {
  let kept = counts;
  const removed: Removal[] = [];

  while (!fitsCounts(rooms, kept)) {
    const biggest = biggestKind(kept);
    if (biggest === undefined) {
      break;
    }
    kept = withCount(
      kept,
      biggest.profile,
      biggest.engine,
      countOf(kept, biggest.profile, biggest.engine) - 1,
    );
    const earlier = removed.find(
      (item) => item.profile === biggest.profile && item.engine === biggest.engine,
    );
    if (earlier) {
      earlier.count += 1;
    } else {
      removed.push({ profile: biggest.profile, engine: biggest.engine, count: 1 });
    }
  }

  return { counts: kept, removed };
}

function biggestKind(counts: Counts): { profile: ProfileId; engine: DatabaseEngine } | undefined {
  let best: { profile: ProfileId; engine: DatabaseEngine; cpu: number; memory: number } | undefined;
  for (const profile of profiles) {
    for (const engine of engines) {
      if (countOf(counts, profile.id, engine.id) === 0) {
        continue;
      }
      const pods = databasePods(engine.id, profile.id, "kind");
      const cpu = pods.reduce((sum, pod) => sum + pod.cpuMillis, 0);
      const memory = pods.reduce((sum, pod) => sum + pod.memoryMiB, 0);
      if (best === undefined || cpu > best.cpu || (cpu === best.cpu && memory > best.memory)) {
        best = { profile: profile.id, engine: engine.id, cpu, memory };
      }
    }
  }

  return best && { profile: best.profile, engine: best.engine };
}

/** What a trim took out, in one sentence. Empty when it took nothing. */
export function removedSentence(removed: Removal[]): string {
  if (removed.length === 0) {
    return "";
  }
  const parts = removed.map((item) => {
    const profile = findProfile(item.profile).label;
    const engine = engines.find((candidate) => candidate.id === item.engine)?.label ?? item.engine;

    return `${item.count} ${profile} ${engine} ${item.count === 1 ? "database" : "databases"}`;
  });
  const listed =
    parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}` : parts[0];

  return `Removed ${listed} because the new size has less room.`;
}
