import { beforeEach, describe, expect, test } from "vitest";

import { seedHashboards } from "./seedMinerStore";
import useMinerStore from "@/protoOS/store/useMinerStore";

describe("seedHashboards", () => {
  beforeEach(() => useMinerStore.getState().resetDeviceData());

  test("replaces all hashboards", () => {
    seedHashboards([{ serial: "HB-1", slot: 1 }]);
    seedHashboards([{ serial: "HB-2", slot: 2 }]);

    const { hardware } = useMinerStore.getState();
    expect(hardware.getHashboard("HB-1")).toBeUndefined();
    expect(hardware.getHashboard("HB-2")?.slot).toBe(2);
    expect(hardware.topology?.hashboards.size).toBe(1);
  });

  test("makes an empty topology for an empty list", () => {
    expect(useMinerStore.getState().hardware.topology).toBeUndefined();

    seedHashboards([]);

    const { hashboards, topology } = useMinerStore.getState().hardware;
    expect(hashboards.size).toBe(0);
    expect(topology?.hashboards.size).toBe(0);
  });
});
