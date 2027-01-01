import { useEffect, useRef, useState } from "react";
import { create } from "@bufbuild/protobuf";
import { DiscoverRequestSchema } from "@/protoFleet/api/generated/pairing/v1/pairing_pb";
import { type FleetNodeItem, useFleetNodes } from "@/protoFleet/api/useFleetNodes";
import { discoveryBlocker } from "@/protoFleet/utils/fleetNodeDiscovery";

export interface NodeScan {
  pending: boolean;
  seen: ReadonlySet<string>;
  alreadyPaired: ReadonlySet<string>;
  warnings: readonly string[];
}

// The page owns each stream. Closing the finder must not cancel a scan or
// let a reopened finder pair a container before the stream finishes.
export function useNodeDiscovery() {
  const { discoverOnFleetNode } = useFleetNodes();
  const [scans, setScans] = useState<Record<string, NodeScan>>({});
  const controllers = useRef(new Map<string, AbortController>());

  useEffect(() => {
    const running = controllers.current;
    return () => {
      for (const controller of running.values()) controller.abort();
      running.clear();
    };
  }, []);

  async function runDiscovery(node: FleetNodeItem) {
    const id = node.fleetNodeId;
    if (discoveryBlocker(node) || controllers.current.has(id)) return;
    const controller = new AbortController();
    controllers.current.set(id, controller);
    const seen = new Set<string>();
    const alreadyPaired = new Set<string>();
    const warnings = new Set<string>();
    const publish = (pending: boolean) => {
      if (controller.signal.aborted) return;
      const scan = { pending, seen: new Set(seen), alreadyPaired: new Set(alreadyPaired), warnings: [...warnings] };
      setScans((previous) => ({ ...previous, [id]: scan }));
    };

    publish(true);
    try {
      await discoverOnFleetNode(
        id,
        create(DiscoverRequestSchema, { mode: { case: "networkScan", value: { useFleetNodeLocalSubnet: true } } }),
        (response) => {
          for (const device of response.devices) {
            if (!device.deviceIdentifier) continue;
            seen.add(device.deviceIdentifier);
            if (device.alreadyPaired) alreadyPaired.add(device.deviceIdentifier);
          }
          if (response.warning) warnings.add(response.warning);
          publish(true);
        },
        controller.signal,
      );
    } catch (error) {
      warnings.add(error instanceof Error ? error.message : "Discovery failed.");
    } finally {
      controllers.current.delete(id);
      publish(false);
    }
  }

  return { scans, runDiscovery };
}
