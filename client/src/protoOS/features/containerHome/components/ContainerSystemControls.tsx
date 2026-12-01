import { type ReactNode, useEffect, useState } from "react";
import clsx from "clsx";
import { useDryCoolerHold } from "../hooks/useFanReversalReadback";
import ContainerFanReversal from "./ContainerFanReversal";
import { DryCoolerManageModal, type Setpoint, SetpointManageModal } from "./ContainerManageModals";
import ContainerPlantAlarms from "./ContainerPlantAlarms";
import { isTemperature, MAIN_BREAKER, setpointLabel, useContainerControlWrites } from "./useContainerControlWrites";
import type { ContainerSettings } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useTemperatureUnit } from "@/protoOS/store/hooks/useUI";
import useMinerStore from "@/protoOS/store/useMinerStore";
import Button, { variants } from "@/shared/components/Button";
import Dialog from "@/shared/components/Dialog";
import Divider from "@/shared/components/Divider";
import Input from "@/shared/components/Input";
import Select from "@/shared/components/Select";
import Stat from "@/shared/components/Stat";
import Switch from "@/shared/components/Switch";

export type ControlSection = "breaker" | "alarms" | "pump" | "cooler" | "fanReversal" | "airConditioners" | "lights";
const ALL_SECTIONS: ControlSection[] = [
  "breaker",
  "alarms",
  "pump",
  "cooler",
  "fanReversal",
  "airConditioners",
  "lights",
];

interface ContainerSystemControlsProps {
  settings: ContainerSettings;
  settingsRequestedAtMs: number;
  /** Which equipment to show; everything by default. */
  sections?: ControlSection[];
  /**
   * `modal` stacks editable sections with dividers; `cards` gives each piece of equipment a card
   * with its switch and current setting, edited through a Manage modal.
   */
  layout?: "modal" | "cards";
  /** True while a change is saving or a confirmation is open, so a host can keep itself open. */
  onBusyChange?: (busy: boolean) => void;
  /** Each confirmed read of the controls, so the host's `settings` stay current across remounts. */
  onRead?: (settings: ContainerSettings, requestedAtMs: number) => void;
}

/**
 * The container plant controls form. Changes save as they are made; each write is confirmed by
 * re-reading the controller before the next one is sent.
 */
export default function ContainerSystemControls({
  settings,
  settingsRequestedAtMs,
  sections = ALL_SECTIONS,
  layout = "modal",
  onBusyChange,
  onRead,
}: ContainerSystemControlsProps) {
  const { adapter, isFleetHosted } = useMinerHosting();
  const unit = useTemperatureUnit();
  const {
    controls,
    values,
    setValues,
    errors,
    setErrors,
    pending,
    controlPending,
    dirty,
    automatic,
    coolerTarget,
    coolerSetpoints,
    save,
    saveSetpoint,
    saveControl,
    fanReversalSettled,
  } = useContainerControlWrites({ settings, onRead });
  // Which card's Manage modal is open: a setpoint name, or "dry_cooler" for mode and its setting.
  const [managing, setManaging] = useState<string>();
  const [alarmBusy, setAlarmBusy] = useState(false);
  const [fanReversalBusy, setFanReversalBusy] = useState(false);
  // The PLC runs the reversal on the dry cooler; its settings stay as they are until it ends.
  const coolerHold = useDryCoolerHold();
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
  const hasPump = show("pump") && (hasControl("coolant_pump") || hasSetpoint("coolant_pump_speed_hz"));
  const hasCooler =
    show("cooler") && (hasControl("dry_cooler") || hasControl("dry_cooler_auto") || coolerSetpoints.length > 0);
  const airConditioners = show("airConditioners")
    ? [1, 2].filter(
        (number) => hasControl(`air_conditioner_${number}`) || hasSetpoint(`air_conditioner_${number}_temp_c`),
      )
    : [];
  const hasLights = show("lights") && hasControl("tank_led_light");
  const busy = pending || alarmBusy || fanReversalBusy || powerConfirmation !== undefined;
  useEffect(() => {
    onBusyChange?.(busy);
  }, [busy, onBusyChange]);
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
  const powerRow = (name: string, equipment: string, label = "Power") =>
    hasControl(name) ? (
      <div className="space-y-2">
        <div className="flex items-center justify-between gap-4">
          <span className="text-emphasis-300">{label}</span>
          <div className="flex items-center gap-4">
            {controls[name] === undefined ? <span className="text-text-primary-70">Unavailable</span> : null}
            {powerSwitch(name, equipment, label)}
          </div>
        </div>
        {errorLine(name)}
      </div>
    ) : null;
  const breakerClosed = controls[MAIN_BREAKER];
  const breakerRow =
    show("breaker") && settings.mainCircuitBreaker ? (
      <section aria-label="Main circuit breaker controls" className="space-y-4">
        <div className="flex items-center justify-between gap-4">
          <div>
            <h2 className="text-heading-100">Main circuit breaker</h2>
            <p className="text-200 text-text-primary-70">Affects the whole container.</p>
            {isFleetHosted ? (
              <p className="text-200 text-text-primary-70">
                Changing the breaker needs a direct connection to the controller.
              </p>
            ) : null}
          </div>
          <div className="flex items-center gap-4">
            <span className="text-text-primary-70">
              {breakerClosed === undefined ? "Unavailable" : breakerClosed ? "Closed" : "Open"}
            </span>
            <Switch
              ariaLabel="Main circuit breaker closed"
              checked={breakerClosed === true}
              disabled={
                controlPending || breakerClosed === undefined || isFleetHosted || !adapter?.setMainCircuitBreakerState
              }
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
        </div>
        {errorLine(MAIN_BREAKER)}
      </section>
    ) : null;
  const alarmsRow =
    show("alarms") && (settings.alarmMute || settings.alarmReset) ? (
      <ContainerPlantAlarms settings={settings} onBusyChange={setAlarmBusy} />
    ) : null;
  // A confirmed procedure like the alarm commands, so it gets its own section, not a cooler setting.
  const fanReversalRow =
    show("fanReversal") && settings.dryCoolerFanReversal ? (
      <ContainerFanReversal
        settings={settings}
        settingsRequestedAtMs={settingsRequestedAtMs}
        settingsPending={pending}
        dryCoolerAuto={controls.dry_cooler_auto}
        onSettled={fanReversalSettled}
        onBusyChange={setFanReversalBusy}
        variant={layout === "cards" ? "card" : "section"}
      />
    ) : null;
  const setpoint = (name: string) => settings.setpoints.find((item) => item.name === name);
  const suffixFor = (item: Setpoint) => (isTemperature(item.unit) ? `°${unit}` : item.unit);
  const fieldLabel = (item: Setpoint) => {
    const suffix = suffixFor(item);
    return `${setpointLabel(item.name)}${suffix ? ` (${suffix})` : ""}`;
  };
  const setpointField = (name: string, saveLabel?: string, locked = false) => {
    const item = setpoint(name);
    if (!item) return null;
    return (
      <div key={name}>
        <Input
          id={`system-${name}`}
          label={fieldLabel(item)}
          initValue={values[name]}
          inputMode="decimal"
          disabled={pending || locked || !adapter?.setContainerSetpoint}
          error={errors[name]}
          onChangeBlur={(value) => void saveSetpoint(item, value, saveLabel)}
          onKeyDown={(key) => {
            if (key === "Enter") void saveSetpoint(item, values[name], saveLabel);
          }}
          onChange={(value) => {
            dirty.current.add(name);
            setValues((previous) => ({ ...previous, [name]: value }));
            setErrors((previous) => ({ ...previous, [name]: undefined }));
          }}
        />
      </div>
    );
  };
  const pumpSection = hasPump ? (
    <section aria-label="Coolant pump controls" className="min-w-0 space-y-4">
      <h2 className="text-heading-100">Coolant pump</h2>
      {powerRow("coolant_pump", "Coolant pump")}
      {setpointField("coolant_pump_speed_hz")}
    </section>
  ) : null;
  const coolerSection = hasCooler ? (
    <section aria-label="Dry cooler controls" className="min-w-0 space-y-4">
      <h2 className="text-heading-100">Dry cooler</h2>
      {powerRow("dry_cooler", "Dry cooler")}
      {hasControl("dry_cooler_auto") ? (
        <Select
          id="system-dry-cooler-mode"
          label="Mode"
          options={[
            { value: "auto", label: "Auto" },
            { value: "manual", label: "Manual" },
          ]}
          value={controls.dry_cooler_auto === undefined ? "" : controls.dry_cooler_auto ? "auto" : "manual"}
          placeholder="Select mode"
          disabled={controlPending || coolerLocked || !adapter?.setContainerControl}
          error={errors.dry_cooler_auto}
          onChange={(value) => saveControl("dry_cooler_auto", value === "auto", "Mode")}
        />
      ) : null}
      {coolerTarget ? setpointField(coolerTarget, undefined, coolerLocked) : null}
      {coolerLocked && (hasControl("dry_cooler") || hasControl("dry_cooler_auto") || coolerTarget) ? (
        <p className="text-200 text-text-primary-70">{coolerHold}</p>
      ) : null}
    </section>
  ) : null;
  const airConditionerSections = airConditioners.map((number) => (
    <section key={number} aria-label={`Air conditioner ${number} controls`} className="min-w-0 space-y-4">
      <h2 className="text-heading-100">Air conditioner {number}</h2>
      {powerRow(`air_conditioner_${number}`, `Air conditioner ${number}`)}
      {setpointField(`air_conditioner_${number}_temp_c`, `Air conditioner ${number} target temperature`)}
    </section>
  ));
  const lightsSection = hasLights ? (
    <section aria-label="Lighting controls" className="min-w-0">
      {powerRow("tank_led_light", "Tank lights", "Tank lights")}
    </section>
  ) : null;
  const empty =
    !breakerRow &&
    !alarmsRow &&
    !pumpSection &&
    !coolerSection &&
    !fanReversalRow &&
    !airConditioners.length &&
    !lightsSection;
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

  if (layout === "cards") {
    const panel = "rounded-xl bg-surface-elevated-base p-6 shadow-100";
    const canManage = Boolean(adapter?.setContainerSetpoint);
    const settingText = (name: string | undefined) => {
      const item = name ? setpoint(name) : undefined;
      if (!item) return undefined;
      const text = values[item.name];
      const suffix = suffixFor(item);
      if (!text) return "—";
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
                value={body.setting.value ?? "—"}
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
      </section>
    );
    const pumpSpeed = setpoint("coolant_pump_speed_hz");
    const coolerSetpoint = coolerTarget ? setpoint(coolerTarget) : undefined;
    const modeText =
      automatic === undefined
        ? hasControl("dry_cooler_auto")
          ? "—"
          : undefined
        : [automatic ? "Auto" : "Manual", settingText(coolerTarget)].filter(Boolean).join(" · ");
    const coolerManageable = (hasControl("dry_cooler_auto") || coolerSetpoint) && automatic !== undefined;
    const saveCooler = async (auto: boolean, item: Setpoint | undefined, text: string | undefined) => {
      if (item && text !== undefined && !(await saveSetpoint(item, text))) return false;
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
        <div className="grid gap-4 tablet:grid-cols-2 laptop:grid-cols-3" aria-busy={pending}>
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
          {fanReversalRow ? <div className={clsx(panel, "min-w-0")}>{fanReversalRow}</div> : null}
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
          {breakerRow ? <div className={panel}>{breakerRow}</div> : null}
          {alarmsRow ? <div className={panel}>{alarmsRow}</div> : null}
          {empty ? (
            <p className={clsx(panel, "tablet:col-span-2 laptop:col-span-3")}>
              No controls are available on this container.
            </p>
          ) : null}
        </div>
        {manageModal}
        {confirmation}
      </>
    );
  }
  return (
    <>
      <div className="space-y-6" aria-busy={pending}>
        <p className="text-300 text-text-primary-50">Changes save automatically.</p>
        {breakerRow}
        {breakerRow && alarmsRow ? <Divider /> : null}
        {alarmsRow}
        {(breakerRow || alarmsRow) &&
        (pumpSection || coolerSection || fanReversalRow || airConditioners.length || lightsSection) ? (
          <Divider />
        ) : null}
        {pumpSection || coolerSection ? (
          <div className="grid grid-cols-1 gap-6 tablet:grid-cols-2">
            {pumpSection}
            {coolerSection}
          </div>
        ) : null}
        {fanReversalRow ? (
          <>
            {pumpSection || coolerSection ? <Divider /> : null}
            {fanReversalRow}
          </>
        ) : null}
        {airConditioners.length ? (
          <>
            {pumpSection || coolerSection || fanReversalRow ? <Divider /> : null}
            <div className="grid grid-cols-1 gap-6 tablet:grid-cols-2">{airConditionerSections}</div>
          </>
        ) : null}
        {lightsSection ? (
          <>
            {pumpSection || coolerSection || fanReversalRow || airConditioners.length ? <Divider /> : null}
            {lightsSection}
          </>
        ) : null}
        {empty ? <p>No controls are available on this container.</p> : null}
      </div>
      {confirmation}
    </>
  );
}
