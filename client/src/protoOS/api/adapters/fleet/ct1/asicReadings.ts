import type { HashboardStatus } from "../../types";
import type { FleetBoardASICFrame } from "../source";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import { containerAsicPlacement } from "@/shared/utils/containerAsicLayout";

export const toFleetHashboardStatus = (identifier: string, frame: FleetBoardASICFrame): HashboardStatus => {
  const boardId = getHashboardId(identifier);
  const id = (index: number) => `${boardId}:asic:${index}`;
  const place = containerAsicPlacement(
    frame.asics.flatMap((asic) => (asic.position ? [asic.position] : [])),
    frame.asicsPerStack,
  );
  return {
    serial: identifier,
    layoutCleared: frame.layoutCleared,
    observedAt: frame.observedAt,
    asicIds: frame.asics.map((asic) => id(asic.index)),
    asics: frame.asics.map((asic) => ({
      id: id(asic.index),
      hashboardSerial: identifier,
      index: asic.index,
      ...place(asic.position),
    })),
    asicTelemetry: frame.asics.map((asic) => ({
      asicId: id(asic.index),
      temperature: { value: asic.temperatureC, units: "°C" },
      hashrate: { value: asic.hashrateGhs, units: "GH/s" },
      voltage: { value: asic.voltageV, units: "V" },
      frequency: { value: asic.frequencyMhz, units: "MHz" },
      passRate: { value: asic.passRatePercent, units: "%" },
    })),
  };
};
