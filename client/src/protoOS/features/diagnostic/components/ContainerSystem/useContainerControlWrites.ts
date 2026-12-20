import { useEffect, useRef, useState } from "react";
import { hasControlSurface } from "./containerSettings";
import { BREAKER_OUTCOME_UNKNOWN } from "@/protoOS/api/adapters/breakerMessages";
import type { AdapterRequestOptions, ContainerSettings } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { dryCoolerWriteHold } from "@/protoOS/features/containerHome/hooks/useFanReversalOutcome";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { useTemperatureUnit } from "@/protoOS/store/hooks/useUI";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { pushToast } from "@/shared/features/toaster";
import { convertCtoF, convertFtoC, isCelsiusUnit } from "@/shared/utils/telemetryFormat";
import { withDeadline } from "@/shared/utils/withDeadline";

const message = (error: unknown) =>
  error instanceof Error
    ? error.message
    : ((error as { error?: { message?: string } })?.error?.message ?? "The request did not complete.");
export const MAIN_BREAKER = "main_circuit_breaker";
// The dedicated breaker is tracked with the boolean controls but never written through them.
const controlStates = (settings: ContainerSettings) => {
  const states = settings.controls.map((item): [string, boolean | undefined] => [item.name, item.enabled]);
  if (settings.mainCircuitBreaker) states.push([MAIN_BREAKER, settings.mainCircuitBreaker.closed]);
  return states;
};
const isTimeout = (error: unknown) => error instanceof DOMException && error.name === "TimeoutError";
export const setpointLabel = (name: string) => {
  if (name === "coolant_pump_speed_hz") return "Pump speed";
  if (name === "dry_cooler_manual_speed_percent") return "Fan speed";
  if (name === "dry_cooler_auto_temp_c") return "Target inlet temperature";
  return "Target temperature";
};

interface ContainerControlWritesOptions {
  settings: ContainerSettings;
  /** When `settings` was requested. A newer read than this form's last one is adopted. */
  settingsRequestedAtMs: number;
  /** The store's request sequence number of `settings`; when given, it orders reads instead of time. */
  settingsRequestId?: number;
  /**
   * Each confirmed read of the controls, so the host's `settings` stay current across remounts.
   * `requestId` is the store's request sequence number taken when the read was sent.
   */
  onRead?: (settings: ContainerSettings, requestedAtMs: number, requestId?: number) => void;
}

/**
 * The container plant controls' write queue. Changes save as they are made; each write is
 * confirmed by re-reading the controller before the next one is sent, and a failed re-read makes
 * the next change re-read first instead of writing blind. Form state seeds from `settings` and
 * then follows the controller's reads, including reads another form on the page hands back
 * through `onRead`, so two forms over one controller never show it in two states.
 */
export function useContainerControlWrites({
  settings,
  settingsRequestedAtMs,
  settingsRequestId,
  onRead,
}: ContainerControlWritesOptions) {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const unit = useTemperatureUnit();
  const [controls, setControls] = useState<Record<string, boolean | undefined>>(() =>
    Object.fromEntries(controlStates(settings)),
  );
  const saved = useRef<Record<string, boolean | number | undefined>>(
    Object.fromEntries([...controlStates(settings), ...settings.setpoints.map((item) => [item.name, item.value])]),
  );
  const display = (value: number, settingUnit?: string) =>
    isCelsiusUnit(settingUnit) && unit === "F" ? convertCtoF(value) : value;
  /** The documented range is validation only; it is spelled out when a value falls outside it. */
  const unitSuffix = (item: ContainerSettings["setpoints"][number]) =>
    isCelsiusUnit(item.unit) ? ` °${unit}` : item.unit ? ` ${item.unit}` : "";
  const rangeMessage = (item: ContainerSettings["setpoints"][number]) => {
    const suffix = unitSuffix(item);
    const min = item.min === undefined ? undefined : display(item.min, item.unit);
    const max = item.max === undefined ? undefined : display(item.max, item.unit);
    if (min !== undefined && max !== undefined) return `Enter a value from ${min}–${max}${suffix}.`;
    if (min !== undefined) return `Enter a value of at least ${min}${suffix}.`;
    return `Enter a value of at most ${max}${suffix}.`;
  };
  const outsideRange = (item: ContainerSettings["setpoints"][number], value: number) =>
    (item.min !== undefined && value < item.min) || (item.max !== undefined && value > item.max);
  /** A value the controller reports outside its range, which a mode must not start on. */
  const reportedOutsideRange = (item: ContainerSettings["setpoints"][number], reported: number) =>
    `The controller reports ${display(reported, item.unit)}${unitSuffix(item)}, which is outside its range. ${rangeMessage(item)}`;
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(
      settings.setpoints.map((item) => [
        item.name,
        item.value === undefined ? "" : String(display(item.value, item.unit)),
      ]),
    ),
  );
  const [pending, setPending] = useState(false);
  const [controlPending, setControlPending] = useState(false);
  /** A confirming read failed, so the states shown may be behind the controller. */
  const [stale, setStale] = useState(false);
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const dirty = useRef(new Set<string>());
  const queue = useRef<Promise<boolean>>(Promise.resolve(true));
  const pendingWrites = useRef(new Map<string, { value: boolean | number; result: Promise<boolean> }>());
  const pendingCount = useRef(0);
  const pendingControlCount = useRef(0);
  const requests = useRef(new Set<AbortController>());
  const needsRefresh = useRef(false);
  const lastRead = useRef({ atMs: settingsRequestedAtMs, requestId: settingsRequestId });
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    const activeRequests = requests.current;
    return () => {
      mounted.current = false;
      activeRequests.forEach((controller) => controller.abort());
    };
  }, []);
  const automatic = controls.dry_cooler_auto ?? saved.current.dry_cooler_auto;
  const coolerTarget =
    automatic === true ? "dry_cooler_auto_temp_c" : automatic === false ? "dry_cooler_manual_speed_percent" : undefined;
  const coolerSetpoints = settings.setpoints.filter((item) => item.name === coolerTarget);
  /** Shows a read of the controller, keeping edits that have not been saved yet. */
  const adopt = (current: ContainerSettings, requestedAtMs: number, requestId?: number) => {
    lastRead.current = { atMs: requestedAtMs, requestId };
    saved.current = Object.fromEntries([
      ...controlStates(current),
      ...current.setpoints.map((item) => [item.name, item.value]),
    ]);
    setControls(Object.fromEntries(controlStates(current)));
    setValues((previous) => ({
      ...previous,
      ...Object.fromEntries(
        current.setpoints
          .filter((item) => !dirty.current.has(item.name))
          .map((item) => [item.name, item.value === undefined ? "" : String(display(item.value, item.unit))]),
      ),
    }));
    needsRefresh.current = false;
    setStale(false);
  };
  const applyRead = (current: ContainerSettings, requestedAtMs: number, requestId?: number) => {
    onRead?.(current, requestedAtMs, requestId);
    adopt(current, requestedAtMs, requestId);
  };
  // A newer reading from elsewhere on the page (another form's confirming read, a telemetry poll,
  // or a remount's fresh load) is adopted between writes; during a write, the queue re-reads
  // before writing. Readings are ordered by request sequence when they carry one, else by time.
  useEffect(() => {
    const { atMs, requestId } = lastRead.current;
    const newer =
      settingsRequestId !== undefined && requestId !== undefined
        ? settingsRequestId > requestId
        : settingsRequestedAtMs > atMs;
    if (!newer) return;
    if (pendingCount.current === 0) adopt(settings, settingsRequestedAtMs, settingsRequestId);
    else needsRefresh.current = true;
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `settings` travels with its sequence and time.
  }, [settingsRequestedAtMs, settingsRequestId]);
  // The PLC owned the dry cooler during the run, so show what it reads now. A change still being
  // saved re-reads on its own; without a usable read, the next change re-reads before writing.
  const fanReversalSettled = (current: ContainerSettings | undefined, requestedAtMs: number) => {
    if (!mounted.current) return;
    if (current && hasControlSurface(current) && pendingCount.current === 0) applyRead(current, requestedAtMs);
    else needsRefresh.current = true;
  };
  const matches = (name: string, value: boolean | number) => {
    const observed = saved.current[name];
    return typeof value === "number" && typeof observed === "number"
      ? Math.fround(observed) === Math.fround(value)
      : observed === value;
  };

  /** Requests bound to the connection that started them; a connection change discards them. */
  const session = () => {
    const generation = useMinerStore.getState().connectionGeneration;
    const isCurrent = () => mounted.current && useMinerStore.getState().connectionGeneration === generation;
    const request = async <T>(run: (params: AdapterRequestOptions) => Promise<T>, timeoutMs = 15_000) => {
      const controller = new AbortController();
      requests.current.add(controller);
      let result: T | undefined;
      let failure: unknown;
      const canRequest = () => isCurrent() && !controller.signal.aborted;
      try {
        await withDeadline(
          () =>
            authRetry({
              signal: controller.signal,
              shouldRetry: canRequest,
              request: (params) => (canRequest() ? run(params) : Promise.resolve(undefined)),
              onSuccess: (value) => {
                if (canRequest()) result = value;
              },
              onError: (error) => {
                if (canRequest()) failure = error;
              },
            }),
          controller,
          timeoutMs,
        );
        if (failure) throw failure;
        return result;
      } finally {
        requests.current.delete(controller);
      }
    };
    const refreshSettings = async () => {
      try {
        // Sequenced with the telemetry polls, so the host can tell which reading is newer.
        const { requestId } = useMinerStore.getState().beginStoreWrite();
        const requestedAtMs = Date.now();
        const current = await request((params) => adapter!.getContainerSettings!(params));
        if (!isCurrent()) return;
        if (!current || !hasControlSurface(current)) throw new Error("Controls are unavailable on this container.");
        applyRead(current, requestedAtMs, requestId);
      } catch (error) {
        if (isCurrent()) {
          needsRefresh.current = true;
          setStale(true);
          setControls((previous) => Object.fromEntries(Object.keys(previous).map((key) => [key, undefined])));
        }
        throw Object.assign(new Error(`Could not refresh settings: ${message(error)}`), { cause: error });
      }
    };
    return { isCurrent, request, refreshSettings };
  };
  /** Runs `work` after the queued writes, holding the form while it runs. */
  const enqueue = (holdsControls: boolean, work: () => Promise<boolean>) => {
    pendingCount.current++;
    setPending(true);
    if (holdsControls) {
      pendingControlCount.current++;
      setControlPending(true);
    }
    const result = queue.current.then(work).finally(() => {
      pendingCount.current--;
      if (holdsControls) pendingControlCount.current--;
      // The counts are refs, so a write that outlived its connection must still release the form.
      if (mounted.current) {
        setPending(pendingCount.current > 0);
        setControlPending(pendingControlCount.current > 0);
      }
    });
    queue.current = result;
    return result;
  };

  /**
   * Re-reads the controller without sending anything, for a state left unknown by a failed
   * confirming read. A failure is reported against `name`.
   */
  const refresh = (name: string) => {
    const { isCurrent, refreshSettings } = session();
    setErrors((previous) => ({ ...previous, [name]: undefined }));
    return enqueue(true, async () => {
      try {
        if (!isCurrent()) return false;
        await refreshSettings();
        return isCurrent();
      } catch (error) {
        if (isCurrent()) setErrors((previous) => ({ ...previous, [name]: message(error) }));
        return false;
      }
    });
  };

  /** Resolves `true` only once the controller has confirmed the value; an accepted write whose
   * confirming read failed resolves `false` with the outcome shown against `name`. `failureNote`
   * ends that outcome with what the failure left undone. */
  const save = (
    name: string,
    value: boolean | number,
    label: string,
    prerequisite?: Promise<boolean>,
    failureNote = "",
  ) => {
    const existing = pendingWrites.current.get(name);
    if (existing?.value === value) return existing.result;
    if (!needsRefresh.current && !existing && matches(name, value)) {
      dirty.current.delete(name);
      setErrors((previous) => ({ ...previous, [name]: undefined }));
      return Promise.resolve(true);
    }
    // An unchanged value can still close the editor while a reversal holds the dry cooler.
    const held = dryCoolerWriteHold(name);
    if (held) {
      setErrors((previous) => ({ ...previous, [name]: held }));
      return Promise.resolve(false);
    }
    const { isCurrent, request, refreshSettings } = session();
    setErrors((previous) => ({ ...previous, [name]: undefined }));

    const result = enqueue(typeof value === "boolean", async () => {
      try {
        if (!isCurrent()) return false;
        if (prerequisite && !(await prerequisite)) throw new Error("Save the current setting before changing mode.");
        if (!isCurrent()) return false;
        if (needsRefresh.current) await refreshSettings();
        if (!isCurrent()) return false;
        if (!matches(name, value)) {
          // A controller reading can report a run while this write waits in the queue.
          const holdAtSend = dryCoolerWriteHold(name);
          if (holdAtSend) throw new Error(holdAtSend);
          if (name === "dry_cooler_auto") {
            // Checked against the read this write is based on: the form may have decided on a mode
            // and a setting that a failed read left stale.
            const targetName = value ? "dry_cooler_auto_temp_c" : "dry_cooler_manual_speed_percent";
            const target = settings.setpoints.find((item) => item.name === targetName);
            const reported = saved.current[targetName];
            if (target && typeof reported === "number" && outsideRange(target, reported)) {
              throw new Error(`${reportedOutsideRange(target, reported)} The mode command was not sent.`);
            }
          }
          let writeError: unknown;
          try {
            await request(
              (params) =>
                typeof value !== "boolean"
                  ? adapter!.setContainerSetpoint!(name, value, params)
                  : name === MAIN_BREAKER
                    ? adapter!.setMainCircuitBreakerState!(value, params)
                    : adapter!.setContainerControl!(name, value, params),
              30_000,
            );
          } catch (error) {
            writeError =
              name === MAIN_BREAKER && isTimeout(error)
                ? Object.assign(new Error(BREAKER_OUTCOME_UNKNOWN), { cause: error })
                : error;
          }
          if (!isCurrent()) return false;
          // Read separately so a failed read can never replay the write. A failed read leaves
          // needsRefresh set, so the next change re-reads first instead of writing blind, and
          // the write's own outcome stays visible instead of being reported as a failed save.
          let rereadError: unknown;
          try {
            await refreshSettings();
          } catch (error) {
            rereadError = error;
          }
          if (!isCurrent()) return false;
          if (writeError) {
            // A timed-out write may still have applied after this read.
            needsRefresh.current = true;
            if (!rereadError) throw writeError;
            throw Object.assign(new Error(`${message(writeError)} The current state could not be re-read.`), {
              cause: writeError,
            });
          }
          if (rereadError) {
            // Accepted is not confirmed: a change that depends on this one must not follow it.
            const detail = "The controller accepted the change, but the current state could not be re-read.";
            setErrors((previous) => ({
              ...previous,
              [name]: `${detail} Check it before changing it again.${failureNote}`,
            }));
            pushToast({ message: `${label}: ${detail}${failureNote}`, status: "error" });
            return false;
          }
          if (!matches(name, value)) throw new Error("The device did not confirm the requested value.");
        }
        if (typeof value === "number") {
          dirty.current.delete(name);
          const setting = settings.setpoints.find((item) => item.name === name);
          const observed = saved.current[name] as number;
          setValues((previous) => ({ ...previous, [name]: String(display(observed, setting?.unit)) }));
        }
        let refreshFailed = false;
        try {
          const accept = beginStoreWrite("telemetry:current:hashboard,miner");
          const telemetry = await request((params) => adapter!.getCurrentTelemetry(["miner", "hashboard"], params));
          if (isCurrent() && telemetry && accept())
            useMinerStore.getState().telemetry.mergeTelemetry(telemetry, accept.requestId);
        } catch {
          refreshFailed = true;
        }
        if (!isCurrent()) return false;
        const success =
          typeof value !== "boolean"
            ? `${label} saved.`
            : name === "dry_cooler_auto"
              ? `Mode set to ${value ? "Auto" : "Manual"}.`
              : name === MAIN_BREAKER
                ? `${label} ${value ? "closed" : "opened"}.`
                : `${label} turned ${value ? "on" : "off"}.`;
        pushToast({
          message: refreshFailed ? `${success} Live readings could not be refreshed.` : success,
          status: refreshFailed ? "error" : "success",
        });
        return true;
      } catch (error) {
        if (isCurrent()) {
          const detail = `${message(error)}${failureNote}`;
          setErrors((previous) => ({ ...previous, [name]: detail }));
          pushToast({ message: `Could not save ${label.toLowerCase()}: ${detail}`, status: "error" });
        }
        return false;
      } finally {
        if (pendingWrites.current.get(name)?.result === result) pendingWrites.current.delete(name);
      }
    });
    pendingWrites.current.set(name, { value, result });
    return result;
  };

  /**
   * `modeChange` marks a save the dry cooler mode change waits on: the mode is written only after
   * this setting is confirmed, so a failure here says the mode command was not sent.
   */
  const saveSetpoint = (
    item: ContainerSettings["setpoints"][number],
    text: string,
    label = setpointLabel(item.name),
    { modeChange = false }: { modeChange?: boolean } = {},
  ) => {
    // Only what this save did: the mode now on the controller is for a read to say.
    const modeHeld = modeChange ? " The mode command was not sent." : "";
    const value = isCelsiusUnit(item.unit) && unit === "F" ? convertFtoC(Number(text)) : Number(text);
    const invalid = !text.trim() || !Number.isFinite(Math.fround(value));
    const outOfRange = outsideRange(item, value);
    const reported = saved.current[item.name];
    const shown = typeof reported === "number" ? String(display(reported, item.unit)) : undefined;
    // The controller's own value, left as it was shown: there is nothing to validate or to write,
    // even when the controller reports it outside its range.
    if (outOfRange && text.trim() === shown && !pendingWrites.current.has(item.name)) {
      if (!modeChange) {
        dirty.current.delete(item.name);
        setErrors((previous) => ({ ...previous, [item.name]: undefined }));
        return Promise.resolve(true);
      }
      // The new mode would run on this value, so it needs a valid one first.
      const detail = `${reportedOutsideRange(item, reported as number)}${modeHeld}`;
      setErrors((previous) => ({ ...previous, [item.name]: detail }));
      return Promise.resolve(false);
    }
    if (invalid || outOfRange) {
      setErrors((previous) => ({ ...previous, [item.name]: invalid ? "Enter a valid number." : rangeMessage(item) }));
      return Promise.resolve(false);
    }
    return save(item.name, value, label, undefined, modeHeld);
  };
  const saveControl = (name: string, value: boolean, label: string) => {
    const prerequisite =
      name === "dry_cooler_auto"
        ? Promise.all(
            coolerSetpoints
              .filter((item) => dirty.current.has(item.name))
              .map((item) => saveSetpoint(item, values[item.name])),
          ).then((results) => results.every(Boolean))
        : undefined;
    void save(name, value, label, prerequisite);
  };
  return {
    controls,
    values,
    setValues,
    errors,
    setErrors,
    pending,
    controlPending,
    stale,
    dirty,
    automatic,
    coolerTarget,
    coolerSetpoints,
    save,
    saveSetpoint,
    saveControl,
    refresh,
    fanReversalSettled,
  };
}
