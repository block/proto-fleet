import { type RefObject, useId, useRef, useState } from "react";
import PerformanceResults from "./PerformanceResults";
import {
  INLET_TARGET_CELSIUS,
  isValidTarget,
  isValidTestDuration,
  type PerformanceTest,
  type PerformanceTests,
  type PerformanceTestTarget,
  POWER_TARGET_WATTS,
  targetCountError,
} from "@/protoOS/api/adapters/performanceTests";
import Button from "@/shared/components/Button";
import Input from "@/shared/components/Input";
import { usePolledRead } from "@/shared/features/controllerLogs/usePolledRead";
import { errorMessage } from "@/shared/utils/errorMessage";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";

function readTargets(text: string, range: readonly [number, number], label: string) {
  const values = text.trim() ? text.split(",").map((v) => (v.trim() ? Number(v) : NaN)) : [];
  if (values.some((v) => !isValidTarget(v, range))) {
    const [low, high] = range;
    return { values, error: `Enter ${label} from ${low} to ${high}. Separate values with commas.` };
  }
  return { values };
}

type Props = PerformanceTestTarget & { service: PerformanceTests };

function RunCard({
  run,
  serial,
  service,
  open,
  busy,
  cancelError,
  onCancel,
}: {
  run: PerformanceTest;
  serial: string;
  service: PerformanceTests;
  open: boolean;
  busy: boolean;
  cancelError?: string;
  onCancel: (id: string) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const [finished, setFinished] = useState<PerformanceTest>();
  const read =
    open && run.active && !finished
      ? async (current: PerformanceTest, signal: AbortSignal) => {
          const latest = await service.getRun(serial, current.id, signal);
          if (!latest.active && !signal.aborted) setFinished(latest);
          return latest;
        }
      : undefined;
  const status = usePolledRead(run, read, { pollIntervalMs: 10000 });
  const current = run.active ? (finished ?? status.data ?? run) : run;
  const cancelRequested = run.cancelRequested || current.cancelRequested;

  return (
    <article
      data-testid={`performance-run-${run.id}`}
      aria-label={current.state + " performance test"}
      className="flex w-full flex-col items-start gap-2 border-t border-border-10 pt-3"
    >
      <h4 className="text-emphasis-300">
        {current.requestedAt ? formatActivityTimestamp(current.requestedAt.getTime() / 1000) : current.name} ·{" "}
        <span aria-live="polite">{current.state}</span>
      </h4>
      {current.progress ? <p aria-live="polite">{current.progress}</p> : null}
      {status.error && current.active ? (
        <p role="alert" className="text-text-critical">
          Could not refresh this test. {status.error}
        </p>
      ) : null}
      {current.active ? (
        <Button
          variant="secondary"
          size="compact"
          text={cancelRequested ? "Cancel requested" : "Cancel test"}
          disabled={busy || cancelRequested}
          onClick={() => onCancel(run.id)}
        />
      ) : (
        <Button
          variant="secondary"
          size="compact"
          text={expanded ? "Hide measurements" : "Compare measurements"}
          ariaExpanded={expanded}
          onClick={() => setExpanded(!expanded)}
        />
      )}
      {cancelError && current.active && !cancelRequested ? (
        <p role="alert" className="text-text-critical">
          {cancelError}
        </p>
      ) : null}
      {open && expanded ? <PerformanceResults service={service} run={current} /> : null}
    </article>
  );
}

function TestControls({ mac, serial, service, open }: Props & { open: boolean }) {
  const history = usePolledRead(serial, open ? service.list : undefined);
  const inputId = useId();
  const powerInput = useRef<HTMLInputElement>(null) as RefObject<HTMLInputElement>;
  const [watts, setWatts] = useState("");
  const [temperatures, setTemperatures] = useState("");
  const [minutes, setMinutes] = useState("5");
  const [showValidation, setShowValidation] = useState(false);
  const [error, setError] = useState<{ message: string; cancelId?: string }>();
  const [busy, setBusy] = useState(false);
  const [startAttempt, setStartAttempt] = useState<{ id: string; error: string }>();
  const [confirmedRun, setConfirmedRun] = useState<PerformanceTest>();
  const runs = history.data?.runs ?? [];
  const listed = runs.some((run) => run.id === confirmedRun?.id);
  const visibleRuns = confirmedRun && !listed ? [confirmedRun, ...runs] : runs;

  if (listed) setConfirmedRun(undefined);
  if (startAttempt && runs.some((run) => run.definitionId === startAttempt.id)) {
    setStartAttempt(undefined);
  }

  const act = async (command: () => Promise<void>, fallback: string, cancelId?: string) => {
    setBusy(true);
    setError(undefined);
    try {
      await command();
    } catch (e) {
      setError({ message: errorMessage(e, fallback), cancelId });
    } finally {
      history.refresh();
      setBusy(false);
    }
  };

  const requestStart = async (id: string) => {
    // Reusing this ID lets the controller deduplicate a start whose reply was lost.
    try {
      setConfirmedRun(await service.start(id, { mac, serial }));
      setStartAttempt(undefined);
    } catch (e) {
      setStartAttempt({ id, error: errorMessage(e, "The controller did not confirm the start.") });
    }
  };

  const startSaved = (id: string) => void act(() => requestStart(id), "Could not confirm the start.");

  const discard = (id: string) =>
    void act(async () => {
      await service.discard(id, serial);
      if (startAttempt?.id === id) setStartAttempt(undefined);
      powerInput.current?.focus();
    }, "Could not discard the saved settings.");

  const cancel = (id: string) =>
    void act(() => service.cancel(id), "Could not confirm the cancellation. Check the test status.", id);

  const powers = readTargets(watts, POWER_TARGET_WATTS, "power targets in watts");
  const inlets = readTargets(temperatures, INLET_TARGET_CELSIUS, "inlet targets in °C");
  const duration = Number(minutes);
  const countError = targetCountError(powers.values, inlets.values);
  const fieldErrors = {
    power: powers.error ?? (countError?.field === "power" ? countError.message : undefined),
    temperature: inlets.error ?? (countError?.field === "temperature" ? countError.message : undefined),
    duration: isValidTestDuration(duration) ? undefined : "Enter a duration from 1 to 10,080 whole minutes.",
  };
  const start = () => {
    setError(undefined);
    setShowValidation(true);
    for (const [field, message] of Object.entries(fieldErrors)) {
      if (message) {
        document.getElementById(`${inputId}-${field}`)?.focus();
        return;
      }
    }
    if (countError) return;
    setShowValidation(false);
    const settings = { mac, serial, watts: powers.values, temperatures: inlets.values, minutes: duration };
    void act(async () => requestStart(await service.prepare(settings)), "Could not save the test settings.");
  };

  const unavailable = busy || history.reading || !!history.error;
  const startBlocked = unavailable || !!history.data?.startUnavailable;
  const attemptIsSaved = history.data?.prepared.some((d) => d.id === startAttempt?.id);
  return (
    <div className="flex flex-col items-start gap-4 pt-4 text-300">
      {history.loading ? <p role="status">Loading tests…</p> : null}
      {history.error ? (
        <p role="alert" className="text-text-critical">
          {history.error} {history.data ? "Showing the last test list received." : null}
        </p>
      ) : null}
      {history.data?.historyAtLimit ? (
        <p role="status">The controller lists up to 1,000 tests across all hashboards. Older tests can be missing.</p>
      ) : null}
      {history.data || history.error ? (
        <Button
          variant="secondary"
          size="compact"
          text="Refresh tests"
          loading={history.reading}
          onClick={history.refresh}
        />
      ) : null}
      {history.data ? (
        <>
          <p>Hashboard {serial} leaves normal mining during the test. Separate multiple targets with commas.</p>
          <div className="grid w-full gap-3 tablet:grid-cols-3">
            <Input
              id={`${inputId}-power`}
              error={showValidation ? fieldErrors.power : undefined}
              label="Power targets (W)"
              initValue={watts}
              onChange={setWatts}
              inputRef={powerInput}
              required
            />
            <Input
              id={`${inputId}-temperature`}
              error={showValidation ? fieldErrors.temperature : undefined}
              label="Inlet targets (°C, optional)"
              initValue={temperatures}
              onChange={setTemperatures}
            />
            <Input
              id={`${inputId}-duration`}
              error={showValidation ? fieldErrors.duration : undefined}
              label="Minutes per point"
              inputMode="numeric"
              initValue={minutes}
              onChange={setMinutes}
              required
            />
          </div>
          {showValidation && countError?.field === "combinations" ? (
            <p role="alert" className="text-text-critical">
              {countError.message}
            </p>
          ) : null}
          {temperatures.trim() || history.data.prepared.some((d) => d.changesCooling) ? (
            <p>Each inlet target changes cooling for the entire container.</p>
          ) : null}
          {history.data.startUnavailable ? <p role="status">{history.data.startUnavailable}</p> : null}
          <Button
            variant="primary"
            text="Start test"
            disabled={startBlocked || !!startAttempt || !watts.trim() || !minutes.trim()}
            onClick={start}
          />
          {error && !error.cancelId ? (
            <p role="alert" className="text-text-critical">
              {error.message}
            </p>
          ) : null}
          {startAttempt && !busy ? (
            <div className="flex flex-col items-start gap-2">
              <p role="alert" className="text-text-critical">
                {startAttempt.error}
              </p>
              <div className="flex flex-wrap gap-2">
                <Button
                  variant="secondary"
                  size="compact"
                  text="Retry start"
                  disabled={startBlocked}
                  onClick={() => startSaved(startAttempt.id)}
                />
                <Button
                  variant="secondary"
                  size="compact"
                  text={attemptIsSaved ? "Discard saved settings" : "Back to settings"}
                  disabled={unavailable}
                  onClick={() => {
                    if (attemptIsSaved) return discard(startAttempt.id);
                    setStartAttempt(undefined);
                    powerInput.current?.focus();
                  }}
                />
              </div>
            </div>
          ) : null}
          {history.data.prepared
            .filter((d) => d.id !== startAttempt?.id && d.id !== confirmedRun?.definitionId)
            .map((d) => (
              <div key={d.id} className="flex flex-wrap items-center gap-3">
                <span>{d.name} · Ready to start</span>
                <Button
                  variant="secondary"
                  size="compact"
                  text="Start saved test"
                  disabled={startBlocked || !!startAttempt}
                  onClick={() => startSaved(d.id)}
                />
                <Button
                  variant="secondary"
                  size="compact"
                  text="Discard saved settings"
                  disabled={unavailable}
                  onClick={() => discard(d.id)}
                />
              </div>
            ))}
          {visibleRuns.map((run) => (
            <RunCard
              key={run.id}
              run={run}
              serial={serial}
              service={service}
              open={open}
              busy={busy}
              cancelError={error?.cancelId === run.id ? error.message : undefined}
              onCancel={cancel}
            />
          ))}
        </>
      ) : null}
      {error?.cancelId && !visibleRuns.some((run) => run.id === error.cancelId) ? (
        <p role="alert" className="text-text-critical">
          {error.message}
        </p>
      ) : null}
    </div>
  );
}

export default function PerformanceTestsPanel({ mac, serial, service }: Props) {
  const [open, setOpen] = useState(false);
  return (
    <details onToggle={(e) => setOpen(e.currentTarget.open)} className="mt-8 min-w-0 first:mt-0">
      <summary className="min-h-11 cursor-pointer py-2.5 text-heading-200">Performance tests</summary>
      <TestControls key={`${mac}:${serial}`} mac={mac} serial={serial} service={service} open={open} />
    </details>
  );
}
