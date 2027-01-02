import { type ReactNode, useRef, useState } from "react";
import DeliveryPicker from "./DeliveryPicker";
import type { MinerStateSnapshot } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { DeviceStatus } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import type { ContainerCatalog } from "@/protoFleet/api/useContainerCatalog";
import TargetSelectButton, { getTargetButtonLabel } from "@/protoFleet/components/TargetSelectButton";
import {
  BuildingSelectionModal,
  ContainerSelectionModal,
  GroupSelectionModal,
  MinerSelectionModal,
  RackSelectionModal,
  SiteSelectionModal,
} from "@/protoFleet/components/TargetSelectionModal";
import { useAlertsContext } from "@/protoFleet/features/alerts/api/AlertsContext";
import { useAlertScope, type UseAlertScopeResult } from "@/protoFleet/features/alerts/api/useAlertScope";
import { useDeliveryRouting } from "@/protoFleet/features/alerts/api/useDeliveryRouting";
import { useScopeSampleMiners } from "@/protoFleet/features/alerts/api/useScopeSampleMiners";
import {
  countDevices,
  type DeviceCounts,
  deviceLabels,
  scopePartLabels,
  unknownDevices,
} from "@/protoFleet/features/alerts/lib/scopeLabels";
import type { Rule, RuleConfig } from "@/protoFleet/features/alerts/types";
import { getMinerMeasurement } from "@/protoFleet/features/fleetManagement/utils/getMinerMeasurement";
import { useHasPermission, useTemperatureUnit } from "@/protoFleet/store";
import { applyPickerEdits } from "@/protoFleet/utils/applyPickerEdits";
import { getLatestMeasurementWithData } from "@/protoFleet/utils/measurementUtils";
import { Alert } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";
import Callout from "@/shared/components/Callout";
import FullScreenTwoPaneModal from "@/shared/components/FullScreenTwoPaneModal";
import Input from "@/shared/components/Input";
import Select from "@/shared/components/Select";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { pushToast, STATUSES } from "@/shared/features/toaster";
import { getDisplayValue } from "@/shared/utils/stringUtils";
import { convertCtoF, convertFtoC } from "@/shared/utils/telemetryFormat";

type UserRuleTemplate = "offline" | "hashrate" | "temperature";

const TEMPLATE_OPTIONS: { value: UserRuleTemplate; label: string }[] = [
  { value: "offline", label: "Offline" },
  { value: "hashrate", label: "Hashrate" },
  { value: "temperature", label: "Temperature" },
];

type HashrateFieldUnit = "%" | "TH/s" | "PH/s";

const HASHRATE_UNIT_OPTIONS: { value: HashrateFieldUnit; label: string }[] = [
  { value: "%", label: "% of expected" },
  { value: "TH/s", label: "TH/s" },
  { value: "PH/s", label: "PH/s" },
];

type TemperatureFieldUnit = "°C" | "°F";

const TEMPERATURE_UNIT_OPTIONS: { value: TemperatureFieldUnit; label: string }[] = [
  { value: "°C", label: "°C" },
  { value: "°F", label: "°F" },
];

// The threshold unit select shows hashrate units or temperature units depending on template.
type ThresholdUnit = HashrateFieldUnit | TemperatureFieldUnit;

const DURATION_UNIT_OPTIONS = [
  { value: "seconds", label: "seconds" },
  { value: "minutes", label: "minutes" },
  { value: "hours", label: "hours" },
];

const UNIT_TO_SECONDS: Record<string, number> = { seconds: 1, minutes: 60, hours: 3600 };

// Grafana caps alert-rule titles at 190 characters (mirrored server-side).
const MAX_NAME_LENGTH = 190;

// Server-side threshold bounds (validateRuleConfig); °F copy derives from these.
const MIN_CELSIUS = 0;
const MAX_CELSIUS = 150;
const MIN_HASHRATE_PERCENT = 0.01;

// Server-side scope caps (maxRuleScopePlacementIDs / maxRuleScopeDeviceIDs), checked here for a friendly error.
const MAX_SCOPE_PLACEMENT = 100;
const MAX_SCOPE_DEVICES = 500;

const DEFAULT_DURATION: Record<UserRuleTemplate, number> = { offline: 1800, hashrate: 1200, temperature: 1200 };
const DEFAULT_AMOUNT: Record<UserRuleTemplate, string> = { offline: "", hashrate: "75", temperature: "70" };

const CONDITION_SECTION_TITLE: Record<UserRuleTemplate, string> = {
  offline: "Alert me when a device is offline",
  hashrate: "Alert me when hashrate",
  temperature: "Alert me when temperature",
};

const getDurationUnit = (seconds: number): string => {
  if (seconds > 0 && seconds % UNIT_TO_SECONDS.hours === 0) return "hours";
  if (seconds > 0 && seconds % UNIT_TO_SECONDS.minutes === 0) return "minutes";
  return "seconds";
};

const formatDurationAmount = (seconds: number, unit: string): string => {
  const amount = seconds / UNIT_TO_SECONDS[unit];
  return Number.isInteger(amount) ? String(amount) : amount.toFixed(1);
};

// parseFloat accepts trailing garbage ("50abc" → 50); Number rejects it, and
// the empty-string guard avoids Number("") === 0.
const strictNumber = (raw: string): number => {
  const trimmed = raw.trim();
  if (trimmed === "") return NaN;
  return Number(trimmed);
};

const round2 = (value: number): number => Math.round(value * 100) / 100;

const describeDuration = (seconds: number): string => {
  if (!Number.isFinite(seconds) || seconds <= 0) return "…";
  const unit = getDurationUnit(seconds);
  const amount = formatDurationAmount(seconds, unit);
  const singular = unit.slice(0, -1);
  return amount === "1" ? `1 ${singular}` : `${amount} ${unit}`;
};

const triggerSummary = (
  template: UserRuleTemplate,
  amount: string,
  unit: string,
  durationSeconds: number,
  included: string,
): string => {
  const dur = describeDuration(durationSeconds);
  switch (template) {
    case "offline":
      return `This alert triggers when included ${included} are offline for over ${dur}.`;
    case "hashrate":
      return unit === "%"
        ? `This alert triggers when included ${included} hashrate is less than ${amount || "…"}% of expected for ${dur}.`
        : `This alert triggers when included ${included} hashrate is less than ${amount || "…"} ${unit} for ${dur}.`;
    case "temperature":
      return `This alert triggers when included ${included} exceed a temperature of ${amount || "…"}${unit} for longer than ${dur}.`;
  }
};

// The organization, a site, and a group can hold containers and miners. A
// building and a rack hold only miners.
const placementCanHoldContainers = (scope: UseAlertScopeResult): boolean =>
  scope.isOrgWide || scope.allSites || scope.siteIds.length > 0 || scope.groupIds.length > 0;

// Mirrors the union semantics the server compiles: placements OR explicit devices; empty is org-wide.
// `included` names what the rule covers: "devices" unless it can only be miners or only containers.
const scopeSummary = (
  scope: UseAlertScopeResult,
  devices: DeviceCounts,
): { title: string; detail: string; included: string } => {
  if (scope.isOrgWide) {
    return {
      title: "Applies to all devices",
      detail: "Every device in the organization is included.",
      included: "devices",
    };
  }
  // Same dimension enumeration as the rules table's Applies-to column.
  const placements = scopePartLabels({
    allSites: scope.allSites,
    sites: scope.siteIds.length,
    buildings: scope.buildingIds.length,
    racks: scope.rackIds.length,
    groups: scope.groupIds.length,
    miners: 0,
    containers: 0,
    unclassified: 0,
  }).map((part) => part.toLowerCase());
  const individual = scope.deviceIds.length > 0 ? `${deviceLabels(devices).join(" and ")} selected individually` : "";
  const mixedPlacement = placementCanHoldContainers(scope);
  const placementText =
    placements.length > 0 ? `${mixedPlacement ? "devices" : "miners"} in ${placements.join(", ")}` : "";
  const detail =
    placementText && individual
      ? `Covers ${placementText}, plus ${individual}. Placement membership is evaluated live.`
      : placementText
        ? `Covers ${placementText}. Placement membership is evaluated live.`
        : `Covers ${individual}.`;
  const canBeMiners = placements.length > 0 || devices.miners > 0 || devices.unclassified > 0;
  const canBeContainers = mixedPlacement || devices.containers > 0 || devices.unclassified > 0;
  if (!canBeMiners) return { title: "Applies to selected containers", detail, included: "containers" };
  const included = canBeContainers ? "devices" : "miners";
  return { title: `Applies to a subset of ${included}`, detail, included };
};

interface ContainerCoverage {
  count: number;
  // False when the rule can cover a container that `count` does not have.
  exact: boolean;
}

// The containers that the rule covers. They never have a building or rack.
const containerCoverage = (
  scope: UseAlertScopeResult,
  devices: DeviceCounts,
  { containers = [], complete }: ContainerCatalog,
): ContainerCoverage => {
  const count = containers.filter(
    ({ deviceIdentifier, site }) =>
      scope.isOrgWide ||
      scope.deviceIds.includes(deviceIdentifier) ||
      (site !== undefined && (scope.allSites || scope.siteIds.includes(site.id.toString()))),
  ).length;
  // The catalog does not list the groups of a container.
  const inGroup = scope.groupIds.length > 0 && count < containers.length;
  const unlisted = !complete && placementCanHoldContainers(scope);
  return { count, exact: devices.unclassified === 0 && !inGroup && !unlisted };
};

// What the scope covers now. The miner total leaves the containers out.
const includedLabel = (minerTotal: number, containers: ContainerCoverage, included: string): string => {
  if (!containers.exact) {
    const miners = minerTotal > 0 ? getTargetButtonLabel(minerTotal, "miner") : "No miners";
    return `${miners} currently included. Containers aren't counted.`;
  }
  const labels = deviceLabels({ miners: minerTotal, containers: containers.count, unclassified: 0 });
  return `${labels.length > 0 ? labels.join(" and ") : `No ${included}`} currently included`;
};

const Section = ({ title, children }: { title: string; children: ReactNode }) => (
  <section className="grid gap-3">
    <div className="text-emphasis-300 text-text-primary">{title}</div>
    {children}
  </section>
);

interface SentenceRowProps {
  label: string;
  children: ReactNode;
}

const SentenceRow = ({ label, children }: SentenceRowProps) => (
  <div className="grid items-center gap-3 laptop:grid-cols-[minmax(8rem,1fr)_minmax(0,2fr)]">
    <div className="text-300 text-text-primary">{label}</div>
    <div className="grid grid-cols-2 gap-3">{children}</div>
  </div>
);

interface AmountUnitRowProps {
  rowLabel: string;
  idPrefix: string;
  amountLabel: string;
  unitLabel: string;
  amount: string;
  onAmountChange: (value: string) => void;
  unitOptions: { value: string; label: string }[];
  unit: string;
  onUnitChange: (value: string) => void;
}

const AmountUnitRow = ({
  rowLabel,
  idPrefix,
  amountLabel,
  unitLabel,
  amount,
  onAmountChange,
  unitOptions,
  unit,
  onUnitChange,
}: AmountUnitRowProps) => (
  <SentenceRow label={rowLabel}>
    <Input
      id={`${idPrefix}-amount`}
      label={amountLabel}
      initValue={amount}
      inputMode="decimal"
      onChange={onAmountChange}
    />
    <Select
      id={`${idPrefix}-unit`}
      label={unitLabel}
      options={unitOptions}
      value={unit}
      forceBelow
      onChange={onUnitChange}
    />
  </SentenceRow>
);

interface AddRuleModalProps {
  open: boolean;
  editingRule: Rule | null;
  // Tells the containers in a rule's device ids from its miners; the rules table shares it.
  containerCatalog: ContainerCatalog;
  onDismiss: () => void;
}

const AddRuleModal = ({ open, editingRule, containerCatalog, onDismiss }: AddRuleModalProps) => {
  const { createRule, updateRule, refresh } = useAlertsContext();
  // Delivery routing, applied with creation; edits keep the dedicated Edit delivery action.
  const routing = useDeliveryRouting();
  // Scope lives on the config, so it is editable on both create and edit.
  const scope = useAlertScope();
  // Rule writes only require alert:manage + miner:read; the pickers' list RPCs
  // need more, so gate them like ScheduleModal does to avoid permission-denied dead ends.
  const canReadSites = useHasPermission("site:read");
  const canReadRacks = useHasPermission("rack:read");
  const preferredTemperatureUnit: TemperatureFieldUnit = useTemperatureUnit() === "F" ? "°F" : "°C";

  const isEditing = editingRule != null;
  // A redacted scope has no device list to round-trip: rendering it as org-wide would
  // misreport coverage, and a save would drop the rule's explicit miners. Block editing.
  const scopeRedacted = isEditing && (editingRule?.config?.scope?.device_ids_redacted ?? false);
  // An interrupted save can leave the saved definition (which seeds this form) behind
  // what the rule actually evaluates; saving applies exactly what the form shows.
  const configOutOfSync = isEditing && (editingRule?.config_out_of_sync ?? false);

  type ScopePicker = "sites" | "buildings" | "racks" | "groups" | "miners" | "containers";
  const [openPicker, setOpenPicker] = useState<ScopePicker | null>(null);
  // The ids handed to the open miner or container picker. Its save applies only
  // what changed among these, so the other picker's selection survives.
  const [pickerIds, setPickerIds] = useState<string[]>([]);

  const { containers, identifiers: containerIdentifiers } = containerCatalog;
  const minerIds = scope.deviceIds.filter((id) => !containerIdentifiers.has(id));
  const containerIds = scope.deviceIds.filter((id) => containerIdentifiers.has(id));
  // Only a saved id can be of an unknown kind. The others were picked here, and
  // each picker lists one kind. `minerIds` has these ids too.
  const savedIds = editingRule?.config?.scope?.device_ids ?? [];
  const unknownIds = unknownDevices(
    minerIds.filter((id) => savedIds.includes(id)),
    containerCatalog,
  );
  // Hold both pickers back until the catalog loads. A caller who cannot read
  // every container has no better catalog to wait for, so the miner picker opens.
  const unclassified = containers === undefined && unknownIds.length > 0;
  const unclassifiedValue = containerCatalog.failed ? "Unavailable" : "Loading…";

  const [template, setTemplate] = useState<UserRuleTemplate>("offline");
  const [name, setName] = useState("");
  const [amount, setAmount] = useState("");
  const [unit, setUnit] = useState<ThresholdUnit>("%");
  // Duration is raw text + unit; deriving them from parsed seconds would
  // rewrite the field (and flip the unit) under the user's cursor.
  const [durationAmount, setDurationAmount] = useState("30");
  const [durationUnit, setDurationUnit] = useState("minutes");
  const [errorMsg, setErrorMsg] = useState("");
  const [saving, setSaving] = useState(false);

  const setDurationSeconds = (seconds: number) => {
    const unit = getDurationUnit(seconds);
    setDurationUnit(unit);
    setDurationAmount(formatDurationAmount(seconds, unit));
  };

  // The modal stays mounted across sessions; a save resolving after a
  // dismiss-and-reopen must not dismiss or toast into the newer session.
  const saveSessionRef = useRef(0);

  const [syncedFor, setSyncedFor] = useState<string | null>(null);
  const syncKey = open ? (editingRule?.id ?? "__add__") : null;
  if (syncedFor !== syncKey) {
    setSyncedFor(syncKey);
    // A picker is a modal of its own, so close it with the editor too.
    setOpenPicker(null);
    if (open) {
      saveSessionRef.current += 1;
      const cfg = editingRule?.config;
      if (cfg?.hashrate) {
        setTemplate("hashrate");
        setAmount(String(cfg.hashrate.value));
        setUnit(cfg.hashrate.mode === "absolute" ? (`${cfg.hashrate.unit ?? "TH"}/s` as HashrateFieldUnit) : "%");
      } else if (cfg?.temperature) {
        setTemplate("temperature");
        // Stored value is Celsius; present it in the preferred unit.
        setAmount(
          String(
            preferredTemperatureUnit === "°F"
              ? round2(convertCtoF(cfg.temperature.max_celsius))
              : cfg.temperature.max_celsius,
          ),
        );
        setUnit(preferredTemperatureUnit);
      } else {
        setTemplate("offline");
        setAmount(DEFAULT_AMOUNT.offline);
        setUnit("%");
      }
      setName(cfg?.name ?? editingRule?.name ?? "");
      setDurationSeconds(cfg?.duration_seconds ?? editingRule?.duration_seconds ?? DEFAULT_DURATION.offline);
      routing.reset(null);
      scope.reset(cfg?.scope ?? null);
      setErrorMsg("");
      setSaving(false);
    }
  }

  const clearError = () => setErrorMsg("");

  const handleTemplateChange = (next: UserRuleTemplate) => {
    setTemplate(next);
    // DEFAULT_AMOUNT.temperature is Celsius; convert when the field opens in °F.
    setAmount(
      next === "temperature" && preferredTemperatureUnit === "°F"
        ? String(round2(convertCtoF(Number(DEFAULT_AMOUNT.temperature))))
        : DEFAULT_AMOUNT[next],
    );
    setUnit(next === "temperature" ? preferredTemperatureUnit : "%");
    setDurationSeconds(DEFAULT_DURATION[next]);
    clearError();
  };

  const durationSeconds = Math.round(strictNumber(durationAmount) * UNIT_TO_SECONDS[durationUnit]);

  const buildConfig = (): RuleConfig | null => {
    const fail = (message: string) => {
      setErrorMsg(message);
      return null;
    };
    const trimmed = name.trim();
    if (!trimmed) return fail("Give the rule a name");
    if (trimmed.length > MAX_NAME_LENGTH) return fail(`Rule names are limited to ${MAX_NAME_LENGTH} characters`);
    if (!Number.isFinite(durationSeconds)) return fail("Enter a duration");
    if (durationSeconds < 60 || durationSeconds > 86400) {
      return fail("Duration must be between 1 minute and 24 hours");
    }
    const base = { name: trimmed, duration_seconds: durationSeconds };
    if (template === "offline") return { ...base, offline: {} };
    const value = strictNumber(amount);
    if (template === "hashrate") {
      if (!Number.isFinite(value) || value <= 0) return fail("Enter a threshold greater than 0");
      if (unit === "%") {
        if (value < MIN_HASHRATE_PERCENT || value > 100) {
          return fail(`Percent of expected must be between ${MIN_HASHRATE_PERCENT} and 100`);
        }
        return { ...base, hashrate: { mode: "pct_expected" as const, value } };
      }
      return {
        ...base,
        hashrate: {
          mode: "absolute" as const,
          value,
          unit: unit === "PH/s" ? ("PH" as const) : ("TH" as const),
        },
      };
    }
    if (!Number.isFinite(value)) return fail("Enter a temperature threshold");
    const celsius = unit === "°F" ? convertFtoC(value) : value;
    if (celsius <= MIN_CELSIUS || celsius > MAX_CELSIUS) {
      return fail(
        unit === "°F"
          ? `Temperature must be greater than ${convertCtoF(MIN_CELSIUS)} and at most ${convertCtoF(MAX_CELSIUS)} °F`
          : `Temperature must be greater than ${MIN_CELSIUS} and at most ${MAX_CELSIUS} °C`,
      );
    }
    return { ...base, temperature: { max_celsius: round2(celsius) } };
  };

  // Mirror the server caps so the user gets actionable copy instead of the raw validation error.
  const validateScopeCaps = (): string | null => {
    for (const [ids, noun] of [
      [scope.siteIds, "sites"],
      [scope.buildingIds, "buildings"],
      [scope.rackIds, "racks"],
      [scope.groupIds, "groups"],
    ] as const) {
      if (ids.length > MAX_SCOPE_PLACEMENT) return `Rules can target at most ${MAX_SCOPE_PLACEMENT} ${noun}`;
    }
    if (scope.deviceIds.length > MAX_SCOPE_DEVICES) {
      return `Rules can target at most ${MAX_SCOPE_DEVICES} individually selected miners and containers`;
    }
    return null;
  };

  const handleSave = async () => {
    const config = buildConfig();
    if (!config) return;
    const capError = validateScopeCaps();
    if (capError) {
      setErrorMsg(capError);
      return;
    }
    const ruleScope = scope.toRuleScope();
    if (ruleScope) config.scope = ruleScope;
    if (!isEditing) {
      const invalid = routing.validate();
      if (invalid) {
        setErrorMsg(invalid);
        return;
      }
    }
    const session = saveSessionRef.current;
    setSaving(true);
    try {
      if (isEditing && editingRule) {
        await updateRule(editingRule.id, config);
      } else {
        // Default routing is the absence of a policy; omit it on the wire like the domain does.
        const ruleRouting = routing.toRuleRouting();
        await createRule(config, ruleRouting.mode === "default" ? undefined : ruleRouting);
      }
      if (saveSessionRef.current !== session) return;
      pushToast({
        message: isEditing ? `Rule updated: ${config.name}` : `Rule created: ${config.name}`,
        status: STATUSES.success,
      });
      onDismiss();
    } catch (error) {
      if (saveSessionRef.current !== session) return;
      pushToast({ message: getErrorMessage(error, "Failed to save rule"), status: STATUSES.error });
      setSaving(false);
      // A failed save can still have mutated server state (compensating pause/delete
      // after a version-skewed write); refetch rather than render the pre-save rule.
      void refresh();
    }
  };

  const devices = countDevices(scope.deviceIds, containerIdentifiers, unknownIds.length === 0);
  const applied = scopeSummary(scope, devices);
  const summary = triggerSummary(template, amount, unit, durationSeconds, applied.included);
  const sitesValue = scope.allSites ? "All sites" : getTargetButtonLabel(scope.siteIds.length, "site");
  // Wait for the catalog, so that the lookup runs once and never for a container.
  const classifying = unclassified && containerCatalog.loading;
  const preview = useScopeSampleMiners(open && !classifying, { ...scope, deviceIds: minerIds });
  const coverage = containerCoverage(scope, devices, containerCatalog);
  const included =
    preview.total === null || containerCatalog.loading
      ? null
      : includedLabel(preview.total, coverage, applied.included);
  // A CT1 reports no expected hashrate, so it measures as 100%, or as 0% when it stops.
  const showContainerLimit =
    template === "hashrate" && unit === "%" && !containerCatalog.loading && (coverage.count > 0 || !coverage.exact);

  const sampleValue = (miner: MinerStateSnapshot): string => {
    if (template === "offline") {
      switch (miner.deviceStatus) {
        case DeviceStatus.OFFLINE:
          return "Offline";
        case DeviceStatus.INACTIVE:
          return "Inactive";
        default:
          return "Online";
      }
    }
    const measurements = getMinerMeasurement(miner, (m) => (template === "hashrate" ? m.hashrate : m.temperature));
    const latest = measurements ? getLatestMeasurementWithData(measurements) : undefined;
    if (!latest) return INACTIVE_PLACEHOLDER;
    // "value unit" with a space, matching MinerMeasurement's fleet-table rendering.
    if (template === "hashrate") return `${getDisplayValue(latest.value)} TH/s`;
    const value = preferredTemperatureUnit === "°F" ? convertCtoF(latest.value) : latest.value;
    return `${getDisplayValue(value)} ${preferredTemperatureUnit}`;
  };

  return (
    <>
      <FullScreenTwoPaneModal
        open={open}
        title={isEditing ? "Edit alert" : "Create an alert"}
        closeAriaLabel={isEditing ? "Close alert editor" : "Close alert creator"}
        onDismiss={onDismiss}
        isBusy={saving}
        buttons={[
          {
            text: "Save",
            variant: variants.primary,
            onClick: () => {
              void handleSave();
            },
            disabled: saving || scopeRedacted,
            loading: saving,
          },
        ]}
        primaryPane={
          <section className="flex flex-col gap-10 pr-6 pb-6 laptop:pr-10 laptop:pb-10">
            {errorMsg ? <Callout intent="danger" prefixIcon={<Alert />} title={errorMsg} /> : null}
            {scopeRedacted ? (
              <Callout
                intent="danger"
                prefixIcon={<Alert />}
                title="This rule targets specific devices you don't have access to view, so it can't be edited. Ask for organization-wide miner access."
              />
            ) : null}
            {configOutOfSync ? (
              <Callout
                intent="danger"
                prefixIcon={<Alert />}
                title="An earlier save was interrupted, so this form may not match what the rule currently evaluates. Review every field — saving applies exactly what is shown here."
              />
            ) : null}

            <Section title="Details">
              <div className="grid grid-cols-2 gap-3">
                <Input
                  id="rule-name"
                  label="Name"
                  initValue={name}
                  onChange={(value) => {
                    setName(value);
                    clearError();
                  }}
                />
                <Select
                  id="rule-template"
                  label="Type"
                  options={TEMPLATE_OPTIONS}
                  value={template}
                  forceBelow
                  onChange={(value) => handleTemplateChange(value as UserRuleTemplate)}
                />
              </div>
            </Section>

            <Section title={CONDITION_SECTION_TITLE[template]}>
              <div className="grid gap-3">
                {template !== "offline" ? (
                  <AmountUnitRow
                    rowLabel={template === "hashrate" ? "drops below" : "rises above"}
                    idPrefix={`rule-${template}`}
                    amountLabel="Amount"
                    unitLabel="Unit"
                    amount={amount}
                    onAmountChange={(value) => {
                      setAmount(value);
                      clearError();
                    }}
                    unitOptions={template === "hashrate" ? HASHRATE_UNIT_OPTIONS : TEMPERATURE_UNIT_OPTIONS}
                    unit={unit}
                    onUnitChange={(value) => {
                      const next = value as ThresholdUnit;
                      // Scale changes (°C↔°F, TH/s↔PH/s) convert the amount so the threshold
                      // keeps its meaning; %↔absolute is a mode change and keeps the number.
                      const parsed = strictNumber(amount);
                      if (next !== unit && Number.isFinite(parsed)) {
                        if (template === "temperature") {
                          setAmount(String(round2(next === "°F" ? convertCtoF(parsed) : convertFtoC(parsed))));
                        } else if (unit === "TH/s" && next === "PH/s") {
                          setAmount(String(parsed / 1000));
                        } else if (unit === "PH/s" && next === "TH/s") {
                          setAmount(String(parsed * 1000));
                        }
                      }
                      setUnit(next);
                      clearError();
                    }}
                  />
                ) : null}

                <AmountUnitRow
                  rowLabel="for longer than"
                  idPrefix="rule-duration"
                  amountLabel="Duration"
                  unitLabel="Duration unit"
                  amount={durationAmount}
                  onAmountChange={(value) => {
                    setDurationAmount(value);
                    clearError();
                  }}
                  unitOptions={DURATION_UNIT_OPTIONS}
                  unit={durationUnit}
                  onUnitChange={(value) => {
                    // Like the threshold units, this is a change of scale: convert the
                    // amount so "1 hour" doesn't silently become "1 minute".
                    if (value !== durationUnit) {
                      const parsed = strictNumber(durationAmount);
                      if (Number.isFinite(parsed)) {
                        const seconds = parsed * UNIT_TO_SECONDS[durationUnit];
                        setDurationAmount(String(Number((seconds / UNIT_TO_SECONDS[value]).toFixed(4))));
                      }
                    }
                    setDurationUnit(value);
                    clearError();
                  }}
                />
              </div>
            </Section>

            {!isEditing ? (
              <Section title="Then send notification to">
                <DeliveryPicker
                  key={routing.sessionKey}
                  mode={routing.mode}
                  onModeChange={(next) => {
                    routing.setMode(next);
                    clearError();
                  }}
                  channels={routing.channels}
                  channelsLoaded={routing.channelsLoaded}
                  selectedIds={routing.selectedIds}
                  onToggleChannel={(id) => {
                    routing.toggleChannel(id);
                    clearError();
                  }}
                />
              </Section>
            ) : null}

            <Section title="Apply to">
              <div className="grid">
                {canReadSites ? (
                  <TargetSelectButton
                    label="Sites"
                    value={sitesValue}
                    disabled={saving}
                    onClick={() => setOpenPicker("sites")}
                  />
                ) : null}
                {canReadSites ? (
                  <TargetSelectButton
                    label="Buildings"
                    value={getTargetButtonLabel(scope.buildingIds.length, "building")}
                    disabled={saving}
                    onClick={() => setOpenPicker("buildings")}
                  />
                ) : null}
                {canReadRacks ? (
                  <TargetSelectButton
                    label="Racks"
                    value={getTargetButtonLabel(scope.rackIds.length, "rack")}
                    disabled={saving}
                    onClick={() => setOpenPicker("racks")}
                  />
                ) : null}
                {canReadRacks ? (
                  <TargetSelectButton
                    label="Groups"
                    value={getTargetButtonLabel(scope.groupIds.length, "group")}
                    disabled={saving}
                    onClick={() => setOpenPicker("groups")}
                  />
                ) : null}
                <TargetSelectButton
                  label="Miners"
                  value={
                    scopeRedacted
                      ? "Restricted devices"
                      : scope.isOrgWide
                        ? "All miners"
                        : unclassified
                          ? unclassifiedValue
                          : getTargetButtonLabel(minerIds.length, unknownIds.length > 0 ? "device" : "miner")
                  }
                  disabled={saving || unclassified}
                  onClick={() => {
                    setPickerIds(minerIds);
                    setOpenPicker("miners");
                  }}
                />
                {containerCatalog.canRead && !scopeRedacted ? (
                  <TargetSelectButton
                    label="Containers"
                    value={unclassified ? unclassifiedValue : getTargetButtonLabel(containerIds.length, "container")}
                    disabled={saving || unclassified}
                    onClick={() => {
                      setPickerIds(containerIds);
                      setOpenPicker("containers");
                    }}
                  />
                ) : null}
              </div>
              {unclassified && containerCatalog.failed ? (
                <p role="alert" className="text-200 text-intent-critical-fill">
                  Couldn&apos;t load containers. Miners and containers can be changed once they load.
                </p>
              ) : null}
              {unknownIds.length > 0 && !unclassified ? (
                <p className="text-200 text-text-primary-50">
                  You don&apos;t have access to all containers. Devices that the miner list doesn&apos;t show stay in
                  this rule.
                </p>
              ) : null}
            </Section>
          </section>
        }
        secondaryPane={
          <div className="flex min-h-[360px] flex-1 items-center justify-center rounded-[24px] bg-surface-overlay px-8 py-12 laptop:min-h-0 laptop:px-16 laptop:py-6">
            <div className="flex w-full max-w-[620px] flex-col gap-10">
              <div className="grid gap-3">
                <p className="text-heading-200 text-text-primary">{summary}</p>
                {showContainerLimit ? (
                  <p className="text-300 text-text-primary-70">
                    A CT1 container doesn&apos;t report an expected hashrate. It triggers this alert only when its
                    hashrate is zero. Use TH/s or PH/s to detect a partial loss.
                  </p>
                ) : null}
              </div>
              <div className="grid gap-1">
                <p className="text-emphasis-300 text-text-primary">{applied.title}</p>
                <p className="text-300 text-text-primary-70">{applied.detail}</p>
                {included ? <p className="text-300 text-text-primary-70">{included}</p> : null}
              </div>
              {preview.sample.length > 0 ? (
                <div className="flex flex-col">
                  {preview.sample.map((miner, index) => (
                    <div
                      key={miner.deviceIdentifier}
                      className={`flex h-12 items-center justify-between gap-4 ${
                        index < preview.sample.length - 1 ? "border-b border-border-5" : ""
                      }`}
                    >
                      <span className="min-w-0 truncate text-300 text-text-primary">
                        {miner.name || miner.deviceIdentifier}
                      </span>
                      <span className="text-300 whitespace-nowrap text-text-primary">{sampleValue(miner)}</span>
                    </div>
                  ))}
                </div>
              ) : null}
            </div>
          </div>
        }
        secondaryPaneClassName="!bg-transparent laptop:!pl-0 laptop:!rounded-[24px]"
      />

      {openPicker === "sites" ? (
        <SiteSelectionModal
          open
          selectedSiteIds={scope.siteIds}
          allSitesSelected={scope.allSites}
          onDismiss={() => setOpenPicker(null)}
          onSave={({ siteIds, allSelected }) => {
            // "All sites" persists as the live flag so future sites are covered.
            scope.setAllSites(allSelected);
            scope.setSiteIds(allSelected ? [] : siteIds);
            setOpenPicker(null);
            clearError();
          }}
        />
      ) : null}

      {openPicker === "buildings" ? (
        <BuildingSelectionModal
          open
          selectedBuildingIds={scope.buildingIds}
          onDismiss={() => setOpenPicker(null)}
          onSave={(buildingIds) => {
            scope.setBuildingIds(buildingIds);
            setOpenPicker(null);
            clearError();
          }}
        />
      ) : null}

      {openPicker === "racks" ? (
        <RackSelectionModal
          open
          selectedRackIds={scope.rackIds}
          onDismiss={() => setOpenPicker(null)}
          onSave={(rackIds) => {
            scope.setRackIds(rackIds);
            setOpenPicker(null);
            clearError();
          }}
        />
      ) : null}

      {openPicker === "groups" ? (
        <GroupSelectionModal
          open
          selectedGroupIds={scope.groupIds}
          onDismiss={() => setOpenPicker(null)}
          onSave={(groupIds) => {
            scope.setGroupIds(groupIds);
            setOpenPicker(null);
            clearError();
          }}
        />
      ) : null}

      {openPicker === "miners" ? (
        <MinerSelectionModal
          open
          allMinersSelected={scope.isOrgWide}
          selectedMinerIds={pickerIds}
          // The rack/group facets call ListDeviceSets (rack:read); hide them so
          // a miner:read-only manager can pick miners without permission-denied.
          filterConfig={canReadRacks ? undefined : { showRackFilter: false, showGroupFilter: false }}
          onDismiss={() => setOpenPicker(null)}
          onSave={(selection) => {
            if (selection.allSelected) {
              // A true "all miners" is org-wide: it supersedes every other dimension.
              scope.clearAll();
            } else {
              // "Select none" also clears ids that the list never showed. Keep a
              // container that the catalog has named since the picker opened, and
              // an unknown id unless the list showed that it is a miner.
              const listed = new Set(selection.listedMinerIds);
              const offered = pickerIds.filter(
                (id) => !containerIdentifiers.has(id) && (!unknownIds.includes(id) || listed.has(id)),
              );
              scope.setDeviceIds(applyPickerEdits(scope.deviceIds, offered, selection.selectedMinerIds));
            }
            setOpenPicker(null);
            clearError();
          }}
        />
      ) : null}

      {openPicker === "containers" ? (
        <ContainerSelectionModal
          containers={containers ?? []}
          loading={containerCatalog.loading}
          hasLoadError={containerCatalog.failed}
          selectedIdentifiers={pickerIds}
          onDismiss={() => setOpenPicker(null)}
          onSave={(identifiers) => {
            // The picker returns only the containers it lists, so one that left
            // the catalog while it was open was not unticked.
            const offered = pickerIds.filter((id) => containerIdentifiers.has(id));
            scope.setDeviceIds(applyPickerEdits(scope.deviceIds, offered, identifiers));
            setOpenPicker(null);
            clearError();
          }}
        />
      ) : null}
    </>
  );
};

export default AddRuleModal;
