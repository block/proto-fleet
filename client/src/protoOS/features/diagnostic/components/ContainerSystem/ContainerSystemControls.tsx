import { type ReactNode, useEffect, useState } from "react";
import clsx from "clsx";
import { type ContainerControlsForm, useSharedContainerControls } from "./containerControlsContext";
import ContainerFanReversal from "./ContainerFanReversal";
import { DryCoolerManageModal, type Setpoint, SetpointManageModal } from "./ContainerManageModals";
import { MAIN_BREAKER, setpointLabel, useContainerControlWrites } from "./useContainerControlWrites";
import type { ContainerSettings } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { recordFanReversalReadback } from "@/protoOS/features/containerHome/hooks/useFanReversalOutcome";
import { toFanReversalReadback, useDryCoolerHold } from "@/protoOS/features/containerHome/hooks/useFanReversalReadback";
import { useTemperatureUnit } from "@/protoOS/store/hooks/useUI";
import useMinerStore from "@/protoOS/store/useMinerStore";
import Button, { variants } from "@/shared/components/Button";
import Dialog from "@/shared/components/Dialog";
import Stat from "@/shared/components/Stat";
import Switch from "@/shared/components/Switch";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { isCelsiusUnit } from "@/shared/utils/telemetryFormat";

export type ControlSection = "breaker" | "pump" | "cooler" | "fanReversal" | "airConditioners" | "lights";
const ALL_SECTIONS: ControlSection[] = ["breaker", "pump", "cooler", "fanReversal", "airConditioners", "lights"];

const panel = "rounded-xl bg-surface-elevated-base p-6 shadow-100";

interface ContainerSystemControlsProps {
  settings: ContainerSettings;
  settingsRequestedAtMs: number;
  /** The store's request sequence number of `settings`, which orders reads against telemetry polls. */
  settingsRequestId?: number;
  /** Which equipment to show; everything by default. */
  sections?: ControlSection[];
  /** Each confirmed read of the controls, so the host's `settings` stay current across remounts. */
  onRead?: (settings: ContainerSettings, requestedAtMs: number, requestId?: number) => void;
}

/**
 * The container plant controls: one card per piece of equipment with its switch and current
 * setting, edited through a Manage modal. The cards join the host's grid. Changes save as they are
 * made; each write is confirmed by re-reading the controller before the next one is sent. Under a
 * `ContainerControlsContext` provider the cards use the page's shared form, so every section's
 * writes go through one queue; otherwise this runs its own.
 */
export default function ContainerSystemControls(props: ContainerSystemControlsProps) {
  const shared = useSharedContainerControls();
  return shared ? <ContainerSystemControlCards {...props} form={shared} /> : <OwnedControls {...props} />;
}

const OwnedControls = ({ onRead, ...props }: ContainerSystemControlsProps) => {
  const form = useContainerControlWrites({ ...props, onRead });
  return <ContainerSystemControlCards {...props} form={form} />;
};

function ContainerSystemControlCards({
  settings,
  settingsRequestedAtMs,
  sections = ALL_SECTIONS,
  form,
}: Omit<ContainerSystemControlsProps, "onRead"> & { form: ContainerControlsForm }) {
  const { adapter, isFleetHosted } = useMinerHosting();
  const unit = useTemperatureUnit();
  const {
    controls,
    values,
    errors,
    setErrors,
    pending,
    controlPending,
    stale,
    automatic,
    coolerTarget,
    coolerSetpoints,
    save,
    saveSetpoint,
    saveControl,
    refresh,
    fanReversalSettled,
  } = form;
  // Which card's Manage modal is open: a setpoint name, or "dry_cooler" for mode and its setting.
  const [managing, setManaging] = useState<string>();
  const tracksReversal = sections.includes("cooler") || sections.includes("fanReversal");
  const showsReversal =
    sections.includes("fanReversal") &&
    settings.dryCoolerFanReversal &&
    (!isFleetHosted || adapter?.runDryCoolerFanReversal);
  useEffect(() => {
    if (!tracksReversal || !settings.dryCoolerFanReversal) return;
    recordFanReversalReadback(
      useMinerStore.getState().connectionGeneration,
      toFanReversalReadback(settings, settingsRequestedAtMs),
    );
  }, [settings, settingsRequestedAtMs, tracksReversal]);
  // The PLC runs the reversal on the dry cooler; its settings stay as they are until it ends.
  const coolerHold = useDryCoolerHold({ enabled: tracksReversal, waitForState: Boolean(showsReversal) });
  const coolerLocked = coolerHold !== undefined;
  const [powerConfirmation, setPowerConfirmation] = useState<{
    name: string;
    value: boolean;
    title: string;
    subtitle?: string;
    action: string;
    label: string;
    generation: number;
  }>();
  const hasControl = (name: string) => settings.controls.some((item) => item.name === name);
  const hasSetpoint = (name: string) => settings.setpoints.some((item) => item.name === name);
  const show = (section: ControlSection) => sections.includes(section);
  const hasBreaker = show("breaker") && settings.mainCircuitBreaker !== undefined;
  const hasPump = show("pump") && (hasControl("coolant_pump") || hasSetpoint("coolant_pump_speed_hz"));
  const hasCooler =
    show("cooler") && (hasControl("dry_cooler") || hasControl("dry_cooler_auto") || coolerSetpoints.length > 0);
  const airConditioners = show("airConditioners")
    ? [1, 2].filter(
        (number) => hasControl(`air_conditioner_${number}`) || hasSetpoint(`air_conditioner_${number}_temp_c`),
      )
    : [];
  const hasLights = show("lights") && hasControl("tank_led_light");
  const powerSwitch = (name: string, equipment: string, label = "Power") =>
    hasControl(name) ? (
      <Switch
        ariaLabel={label === "Power" ? `${equipment} power` : label}
        checked={controls[name] === true}
        disabled={
          controlPending ||
          controls[name] === undefined ||
          !adapter?.setContainerControl ||
          (name === "dry_cooler" && coolerLocked)
        }
        setChecked={() =>
          setPowerConfirmation({
            name,
            value: !controls[name],
            title: `${controls[name] ? "Turn off" : "Turn on"} ${equipment}?`,
            action: controls[name] ? "Turn off" : "Turn on",
            label: label === "Power" ? `${equipment} power` : label,
            generation: useMinerStore.getState().connectionGeneration,
          })
        }
      />
    ) : null;
  const errorLine = (name: string) =>
    errors[name] ? (
      <p key={name} role="alert" className="text-200 text-text-critical">
        {errors[name]}
      </p>
    ) : null;
  // A failed confirming read leaves a switch unknown and locked; a read on its own recovers it.
  const unknownAfterFailedRead = (names: string[]) =>
    stale
      ? names.find((name) => (name === MAIN_BREAKER ? hasBreaker : hasControl(name)) && controls[name] === undefined)
      : undefined;
  const breakerClosed = controls[MAIN_BREAKER];
  const breakerSwitch = (
    <div className="flex items-center gap-4">
      <span className="text-text-primary-70">
        {breakerClosed === undefined ? "Unavailable" : breakerClosed ? "Closed" : "Open"}
      </span>
      <Switch
        ariaLabel="Main circuit breaker closed"
        checked={breakerClosed === true}
        disabled={controlPending || breakerClosed === undefined || !adapter?.setMainCircuitBreakerState}
        setChecked={() =>
          setPowerConfirmation({
            name: MAIN_BREAKER,
            value: !breakerClosed,
            title: `${breakerClosed ? "Open" : "Close"} the main circuit breaker?`,
            subtitle: "This changes power for the whole container, not a single tank or module.",
            action: breakerClosed ? "Open breaker" : "Close breaker",
            label: "Main circuit breaker",
            generation: useMinerStore.getState().connectionGeneration,
          })
        }
      />
    </div>
  );
  // A confirmed procedure like the alarm commands, so it gets its own card, not a cooler setting.
  const fanReversalCard = showsReversal ? (
    <ContainerFanReversal
      settingsPending={pending}
      dryCoolerAuto={controls.dry_cooler_auto}
      onSettled={fanReversalSettled}
    />
  ) : null;
  const setpoint = (name: string) => settings.setpoints.find((item) => item.name === name);
  const suffixFor = (item: Setpoint) => (isCelsiusUnit(item.unit) ? `°${unit}` : item.unit);
  const fieldLabel = (item: Setpoint) => {
    const suffix = suffixFor(item);
    return `${setpointLabel(item.name)}${suffix ? ` (${suffix})` : ""}`;
  };
  const confirmation = powerConfirmation ? (
    <Dialog
      title={powerConfirmation.title}
      subtitle={powerConfirmation.subtitle}
      manageFocus
      preventScroll
      onDismiss={() => setPowerConfirmation(undefined)}
      buttons={[
        { text: "Cancel", variant: variants.secondary, onClick: () => setPowerConfirmation(undefined) },
        {
          text: powerConfirmation.action,
          variant:
            powerConfirmation.name === MAIN_BREAKER && !powerConfirmation.value ? variants.danger : variants.primary,
          disabled: controlPending || (coolerLocked && powerConfirmation.name.startsWith("dry_cooler")),
          onClick: () => {
            setPowerConfirmation(undefined);
            if (useMinerStore.getState().connectionGeneration === powerConfirmation.generation) {
              saveControl(powerConfirmation.name, powerConfirmation.value, powerConfirmation.label);
            }
          },
        },
      ]}
    />
  ) : null;

  const canManage = Boolean(adapter?.setContainerSetpoint);
  const settingText = (name: string | undefined) => {
    const item = name ? setpoint(name) : undefined;
    if (!item) return undefined;
    const text = values[item.name];
    const suffix = suffixFor(item);
    if (!text) return INACTIVE_PLACEHOLDER;
    return !suffix ? text : /^[°%]/.test(suffix) ? `${text}${suffix}` : `${text} ${suffix}`;
  };
  const clearError = (name: string) => setErrors((previous) => ({ ...previous, [name]: undefined }));
  const openManage = (name: string, ...related: string[]) => {
    for (const key of [name, ...related]) clearError(key);
    setManaging(name);
  };
  const card = (
    label: string,
    names: string[],
    body: {
      setting?: { label: string; value?: string; manage?: () => void; manageDisabled?: boolean };
      note?: string;
      action: ReactNode;
    },
  ) => (
    <section key={label} aria-label={`${label} controls`} className={clsx(panel, "min-w-0 space-y-4")}>
      <div className="flex items-center justify-between gap-5">
        <span className="text-emphasis-300">{label}</span>
        {body.action}
      </div>
      {body.setting ? (
        <div className="flex items-end justify-between gap-5">
          <div className="min-w-0">
            <Stat
              size="small"
              headingLevel={4}
              label={body.setting.label}
              value={body.setting.value ?? INACTIVE_PLACEHOLDER}
              preformatted
              valueClassName="tabular-nums"
            />
          </div>
          {body.setting.manage ? (
            <Button
              variant="textOnly"
              text="Manage"
              ariaLabel={`Manage ${label.toLowerCase()}`}
              ariaHasPopup="dialog"
              disabled={body.setting.manageDisabled}
              onClick={body.setting.manage}
            />
          ) : null}
        </div>
      ) : null}
      {body.note ? <p className="text-200 text-text-primary-70">{body.note}</p> : null}
      {names.map(errorLine)}
      {unknownAfterFailedRead(names) ? (
        <Button
          variant="textOnly"
          text="Refresh"
          ariaLabel={`Refresh ${label.toLowerCase()}`}
          disabled={pending}
          onClick={() => refresh(unknownAfterFailedRead(names)!)}
        />
      ) : null}
    </section>
  );
  const pumpSpeed = setpoint("coolant_pump_speed_hz");
  const coolerSetpoint = coolerTarget ? setpoint(coolerTarget) : undefined;
  const modeText =
    automatic === undefined
      ? hasControl("dry_cooler_auto")
        ? INACTIVE_PLACEHOLDER
        : undefined
      : [automatic ? "Auto" : "Manual", settingText(coolerTarget)].filter(Boolean).join(" · ");
  const coolerManageable = (hasControl("dry_cooler_auto") || coolerSetpoint) && automatic !== undefined;
  const saveCooler = async (auto: boolean, item: Setpoint | undefined, text: string | undefined) => {
    // The mode follows only a confirmed target; an accepted but unread save keeps the modal open.
    // A failed save here reports that the mode command was not sent.
    const modeChange = hasControl("dry_cooler_auto") && auto !== automatic;
    if (item && text !== undefined && !(await saveSetpoint(item, text, undefined, { modeChange }))) return false;
    // Always offered to `save`: it compares against the latest read, which the setpoint's confirming
    // read may just have changed, where this closure still holds the mode from before the save.
    return hasControl("dry_cooler_auto") ? save("dry_cooler_auto", auto, "Mode") : true;
  };
  const manageModal =
    managing === "dry_cooler" ? (
      <DryCoolerManageModal
        initialAuto={automatic === true}
        setpoints={{ auto: setpoint("dry_cooler_auto_temp_c"), manual: setpoint("dry_cooler_manual_speed_percent") }}
        initialValues={values}
        labelFor={fieldLabel}
        errors={errors}
        pending={pending}
        hold={coolerHold}
        onChange={clearError}
        onSave={saveCooler}
        onDismiss={() => setManaging(undefined)}
      />
    ) : managing ? (
      (() => {
        const item = setpoint(managing);
        if (!item) return null;
        const airConditioner = managing.match(/^air_conditioner_(\d)/)?.[1];
        return (
          <SetpointManageModal
            title={
              airConditioner
                ? `Manage air conditioner ${airConditioner} settings`
                : `Manage ${setpointLabel(managing).toLowerCase()} settings`
            }
            item={item}
            label={fieldLabel(item)}
            initialValue={values[managing] ?? ""}
            error={errors[managing]}
            pending={pending}
            onChange={() => clearError(managing)}
            onSave={(text) =>
              saveSetpoint(
                item,
                text,
                airConditioner ? `Air conditioner ${airConditioner} target temperature` : undefined,
              )
            }
            onDismiss={() => setManaging(undefined)}
          />
        );
      })()
    ) : null;
  return (
    <>
      {/* `contents`: the cards lay out in the host's grid beside its own cards. */}
      <div className="contents" aria-busy={pending}>
        {hasBreaker
          ? card("Main circuit breaker", [MAIN_BREAKER], {
              note: [
                "Affects the whole container.",
                // A host policy removes the command when the caller cannot send it.
                adapter?.setMainCircuitBreakerState ? undefined : "This connection cannot change the breaker.",
              ]
                .filter(Boolean)
                .join(" "),
              action: breakerSwitch,
            })
          : null}
        {hasPump
          ? card("Coolant pump", ["coolant_pump", "coolant_pump_speed_hz"], {
              setting: pumpSpeed
                ? {
                    label: "Speed",
                    value: settingText("coolant_pump_speed_hz"),
                    manage: canManage ? () => openManage("coolant_pump_speed_hz") : undefined,
                  }
                : undefined,
              action: powerSwitch("coolant_pump", "Coolant pump"),
            })
          : null}
        {hasCooler
          ? card("Dry cooler", ["dry_cooler", "dry_cooler_auto", ...(coolerTarget ? [coolerTarget] : [])], {
              setting: modeText
                ? {
                    label: "Mode",
                    value: modeText,
                    manage:
                      coolerManageable && (canManage || adapter?.setContainerControl)
                        ? () => openManage("dry_cooler", "dry_cooler_auto", ...(coolerTarget ? [coolerTarget] : []))
                        : undefined,
                    manageDisabled: coolerLocked,
                  }
                : undefined,
              note: coolerLocked ? coolerHold : undefined,
              action: powerSwitch("dry_cooler", "Dry cooler"),
            })
          : null}
        {fanReversalCard ? <div className={clsx(panel, "min-w-0")}>{fanReversalCard}</div> : null}
        {airConditioners.map((number) =>
          card(`Air conditioner ${number}`, [`air_conditioner_${number}`, `air_conditioner_${number}_temp_c`], {
            setting: setpoint(`air_conditioner_${number}_temp_c`)
              ? {
                  label: "Target temperature",
                  value: settingText(`air_conditioner_${number}_temp_c`),
                  manage: canManage ? () => openManage(`air_conditioner_${number}_temp_c`) : undefined,
                }
              : undefined,
            action: powerSwitch(`air_conditioner_${number}`, `Air conditioner ${number}`),
          }),
        )}
        {hasLights
          ? card("Tank lights", ["tank_led_light"], {
              action: powerSwitch("tank_led_light", "Tank lights", "Tank lights"),
            })
          : null}
      </div>
      {manageModal}
      {confirmation}
    </>
  );
}
