import { databasePods, fitsPods, memberCpuMillis, withSpare } from "@/features/environments";
import type { EnvironmentCapacity, NodeCapacity, NodeRoom, Pod } from "@/features/environments";
import type { ProfileId } from "@/features/profiles";
import type { DatabaseEngine } from "./types";

const bytesPerMiB = 1024 * 1024;

export type FitInput = {
  engine: DatabaseEngine;
  profile: ProfileId;
  /** The CPU override of each member, when the form holds a valid one. */
  cpuCores?: number;
  /** The memory override of each member, in GB, when the form holds a valid one. */
  memoryGb?: number;
};

/**
 * Why a database does not fit, in the terms a person can act on: add nodes,
 * add CPU or memory, or free room on the nodes that exist.
 */
export type FitShortfall =
  /** There are fewer nodes than members, and a database's members need one node each. */
  | { kind: "nodes"; needed: number; have: number }
  /** The nodes' free room adds up to less than the database needs. Zero means that one is enough. */
  | { kind: "room"; cpuMillis: number; memoryMiB: number }
  /** The totals add up, but too few nodes have room for a member in one piece. */
  | {
      kind: "members";
      members: number;
      cpuMillis: number;
      memoryMiB: number;
      nodesWithRoom: number;
    }
  /** Every member has a node and the totals add up, but the rest does not pack. */
  | { kind: "split" };

/** What databases may take of a node: its allocatable, less what is requested and the spare. */
function nodeRoom(node: NodeCapacity): NodeRoom {
  return withSpare({
    cpuMillis: node.allocatableCpuMillis - node.requestedCpuMillis,
    memoryMiB: (node.allocatableMemoryBytes - node.requestedMemoryBytes) / bytesPerMiB,
  });
}

/** The pods of the database being created. Only members take the overrides; a proxy does not. */
function newDatabasePods(input: FitInput): Pod[] {
  return databasePods(input.engine, input.profile, "new").map((pod) =>
    pod.spread === undefined
      ? pod
      : {
          spread: pod.spread,
          cpuMillis:
            input.cpuCores === undefined
              ? pod.cpuMillis
              : memberCpuMillis(input.engine, input.cpuCores),
          memoryMiB: input.memoryGb === undefined ? pod.memoryMiB : input.memoryGb * 1024,
        },
  );
}

function sum(values: number[]): number {
  return values.reduce((total, value) => total + value, 0);
}

/**
 * What a new database is short of on the nodes an environment reported, next
 * to what already runs there. Undefined when it fits, and when the environment
 * reported nothing: an environment that reports no capacity is not checked.
 */
export function fitShortfall(
  capacity: EnvironmentCapacity | undefined,
  input: FitInput,
): FitShortfall | undefined {
  if (!capacity) {
    return undefined;
  }

  const rooms = capacity.nodes.map(nodeRoom);
  const pods = newDatabasePods(input);
  if (fitsPods(rooms, pods)) {
    return undefined;
  }

  const members = pods.filter((pod) => pod.spread !== undefined);
  if (rooms.length < members.length) {
    return { kind: "nodes", needed: members.length, have: rooms.length };
  }

  const cpuMillis = Math.max(
    sum(pods.map((pod) => pod.cpuMillis)) - sum(rooms.map((room) => room.cpuMillis)),
    0,
  );
  const memoryMiB = Math.max(
    sum(pods.map((pod) => pod.memoryMiB)) - sum(rooms.map((room) => room.memoryMiB)),
    0,
  );
  if (cpuMillis > 0 || memoryMiB > 0) {
    return { kind: "room", cpuMillis, memoryMiB };
  }

  const [member] = members;
  if (member) {
    const nodesWithRoom = rooms.filter(
      (room) => room.cpuMillis >= member.cpuMillis && room.memoryMiB >= member.memoryMiB,
    ).length;
    if (nodesWithRoom < members.length) {
      return {
        kind: "members",
        members: members.length,
        cpuMillis: member.cpuMillis,
        memoryMiB: member.memoryMiB,
        nodesWithRoom,
      };
    }
  }

  return { kind: "split" };
}
