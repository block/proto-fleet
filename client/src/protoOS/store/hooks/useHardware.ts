import { useMemo } from "react";
import { useShallow } from "zustand/react/shallow";
import type { HashboardHardwareData } from "../types";
import useMinerStore from "../useMinerStore";

// TODO: This should come from the API when available
const SLOTS_PER_BAY = 3;

// Stable empty result so the hook returns the same reference while the hashboard
// group is unpopulated (avoids churning downstream memos during loading).
const NO_HASHBOARDS: HashboardHardwareData[] = [];

// =============================================================================
// Hardware Convenience Hooks
// =============================================================================

// Miner hooks
export const useMinerHardware = () => {
  const hardware = useMinerStore((state) => state.hardware);
  return useMemo(() => hardware.getMiner(), [hardware]);
};

// Subscribe to the specific sub-maps (hashboards + topology) rather than the whole
// `state.hardware` object, so a write to a different sub-map (immer replaces
// `state.hardware` on any nested change) doesn't re-render these hooks.
// getHashboard draws identity/firmware from `hashboards` and slot/bay/asicIds from
// `topology`, so both are dependencies.

// Hashboard hooks
export const useHashboardsHardware = () => {
  const hashboards = useMinerStore((state) => state.hardware.hashboards);
  const topology = useMinerStore((state) => state.hardware.topology);
  return useMemo(() => {
    if (hashboards.size === 0 && !topology) return NO_HASHBOARDS;
    const hardware = useMinerStore.getState().hardware;
    return [...hashboards.values()]
      .map((board) => hardware.getHashboard(board.identity.value))
      .filter((board) => board !== undefined);
  }, [hashboards, topology]);
};

/**
 * Returns hashboard serials grouped by bay, with null for empty slots
 * @returns Object with bay indices as keys, arrays of serials (or null) as values
 * @example
 * // For a miner with 2 bays, 3 slots per bay, with one missing hashboard:
 * // Returns: { 1: ["serial1", "serial2", "serial3"], 2: ["serial4", null, "serial6"] }
 */
export const useHashboardSerialsByBay = () => {
  const hashboards = useHashboardsHardware();
  const maxBayIndex = useMinerStore((state) => state.hardware.getBayCount());

  return useMemo(() => {
    const hashboardsArray = hashboards;
    const hashboardsByBay: Record<number, (string | null)[]> = {};

    // Bay indices are 1-based, so iterate from 1 to maxBayIndex
    for (let bay = 1; bay <= maxBayIndex; bay++) {
      // Filter hashboards that belong to this bay
      // If bay property is not set, try to derive it from slot
      const hashboardsInBay = hashboardsArray.filter((hb) => {
        if (hb.bay !== undefined) {
          return hb.bay === bay;
        }
        // Fallback: calculate bay from slot if bay is not set
        // Convert the 1-based slot to a 0-based offset before deriving the 1-based bay.
        if (hb.slot !== undefined) {
          const calculatedBay = Math.floor((hb.slot - 1) / SLOTS_PER_BAY) + 1;
          return calculatedBay === bay;
        }
        return false;
      });

      // Initialize array with nulls for all slots in the bay
      const serialsArray: (string | null)[] = Array(SLOTS_PER_BAY).fill(null);

      // Fill in the serials at their slot positions
      hashboardsInBay.forEach((hb) => {
        // Calculate slot index within the bay from slot number
        // Slots are 1-based, so subtract 1 to get 0-based index within the bay
        const slotIndex = hb.slot !== undefined ? (hb.slot - 1) % SLOTS_PER_BAY : 0;

        if (slotIndex < SLOTS_PER_BAY) {
          serialsArray[slotIndex] = hb.serial;
        }
      });

      hashboardsByBay[bay] = serialsArray;
    }

    return hashboardsByBay;
  }, [hashboards, maxBayIndex]);
};

export const useHashboardHardware = (serial: string) => {
  const hashboards = useMinerStore((state) => state.hardware.hashboards);
  const topology = useMinerStore((state) => state.hardware.topology);
  return useMemo(() => {
    if (hashboards.size === 0 && !topology) return undefined;
    return useMinerStore.getState().hardware.getHashboard(serial);
  }, [hashboards, topology, serial]);
};

export const useSlotsPerBay = () => {
  // TODO: This should come from the API when available
  return SLOTS_PER_BAY;
};

export const useBayCount = () => useMinerStore((state) => state.hardware.getBayCount());

export const useHashboardSlot = (serial: string) => useMinerStore((state) => state.hardware.getSlotByHbSn(serial));

// Controlboard hooks
// Subscribe to the `controlBoards` sub-map so writes to other hardware sub-maps
// don't re-render the card. The `size === 0` guard both references the subscribed
// map (so the getState() read stays honest to react-hooks/exhaustive-deps) and
// returns null while no control board is known.
export const useControlBoard = () => {
  const controlBoards = useMinerStore((state) => state.hardware.controlBoards);
  return useMemo(
    () => (controlBoards.size === 0 ? null : useMinerStore.getState().hardware.getControlBoard()),
    [controlBoards],
  );
};

// PSU hooks
export const usePsuIds = () => useMinerStore(useShallow((state) => state.hardware.getAllPsus().map((psu) => psu.id)));

// Fan hooks
export const useFanIds = () => useMinerStore(useShallow((state) => state.hardware.getAllFans().map((fan) => fan.slot)));
