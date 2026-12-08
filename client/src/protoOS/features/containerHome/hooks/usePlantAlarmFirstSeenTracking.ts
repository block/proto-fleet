import { useEffect } from "react";
import { recordAlarmsSeen } from "../utils/alarmFirstSeen";
import { selectPlant } from "./usePlantAlarmOutcome";
import useMinerStore from "@/protoOS/store/useMinerStore";

/** Keeps alarm first-seen times current on every page, not only while the alarms list is open. */
export const usePlantAlarmFirstSeenTracking = () =>
  useEffect(
    () =>
      useMinerStore.subscribe(
        (state) => ({ deviceId: state.systemInfo.data?.identity.deviceId, plant: selectPlant(state) }),
        ({ deviceId, plant }) => {
          if (deviceId && plant?.alarms) recordAlarmsSeen(deviceId, plant.alarms);
        },
        { equalityFn: (a, b) => a.deviceId === b.deviceId && a.plant === b.plant, fireImmediately: true },
      ),
    [],
  );
