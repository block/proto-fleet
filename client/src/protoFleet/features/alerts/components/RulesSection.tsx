import { useCallback, useMemo, useState } from "react";
import AddMaintenanceWindowModal from "./AddMaintenanceWindowModal";
import AddRuleModal from "./AddRuleModal";
import EditDeliveryModal from "./EditDeliveryModal";
import StatusDot from "./StatusDot";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { type ContainerCatalog, unknownDevices, useContainerCatalog } from "@/protoFleet/api/useContainerCatalog";
import { useAlertsContext } from "@/protoFleet/features/alerts/api/AlertsContext";
import { isMaintenanceWindowActive, isRuleFullyMuted } from "@/protoFleet/features/alerts/api/useAlerts";
import { MAINTENANCE_WINDOW_CLOCK_INTERVAL_MS } from "@/protoFleet/features/alerts/lib/maintenanceWindowOptions";
import { countDevices, scopePartLabels } from "@/protoFleet/features/alerts/lib/scopeLabels";
import type { Rule } from "@/protoFleet/features/alerts/types";
import { useHasPermission } from "@/protoFleet/store";
import { Edit, Notification, Pause, Play, Stop, Trash } from "@/shared/assets/icons";
import Button, { sizes, variants } from "@/shared/components/Button";
import Header from "@/shared/components/Header";
import List from "@/shared/components/List";
import type { ColConfig, ColTitles, ListAction } from "@/shared/components/List/types";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { pushToast, STATUSES } from "@/shared/features/toaster";
import { useNow } from "@/shared/hooks/useNow";

type RuleColumns = "name" | "condition" | "scope" | "delivery" | "status";

const colTitles: ColTitles<RuleColumns> = {
  name: "Name",
  condition: "Condition",
  scope: "Applies to",
  delivery: "Delivery",
  status: "Status",
};

const activeCols: RuleColumns[] = ["name", "condition", "scope", "delivery", "status"];

// Borderless cells with a right-aligned action kebab, per the alerts design.
const rulesTableClassName = "mb-6 [&_td]:!border-x-0 [&_th]:!border-x-0 [&_td[data-testid='action']>div]:!ml-auto";

const formatRuleCondition = (rule: Rule): string => {
  if (rule.summary) return rule.summary;
  if (rule.duration_seconds > 0) return `fires after ${rule.duration_seconds}s`;
  return "fires on first matching evaluation";
};

// Counts only (like MaintenanceWindowsSection's formatChannels); the edit modal's pickers show names.
const formatRuleScope = (rule: Rule, catalog: ContainerCatalog): string => {
  const scope = rule.config?.scope;
  const deviceIds = scope?.device_ids ?? [];
  const parts = scopePartLabels({
    allSites: scope?.all_sites ?? false,
    sites: scope?.site_ids?.length ?? 0,
    buildings: scope?.building_ids?.length ?? 0,
    racks: scope?.rack_ids?.length ?? 0,
    groups: scope?.group_ids?.length ?? 0,
    ...countDevices(deviceIds, catalog.identifiers, unknownDevices(deviceIds, deviceIds, catalog).length === 0),
    minersRedacted: scope?.device_ids_redacted ?? false,
  });
  const label = parts.length === 0 ? "All devices" : parts.join(", ");
  // An interrupted save left the rule evaluating different SQL than this config
  // (an org-wide stored config is just as suspect); re-saving converges.
  if (rule.config_out_of_sync) return `${label} (out of sync — re-save)`;
  return label;
};

const formatRuleDelivery = (rule: Rule): string => {
  switch (rule.routing?.mode) {
    case "custom":
      return rule.routing.channel_ids.length === 1
        ? "1 destination"
        : `${rule.routing.channel_ids.length} destinations`;
    case "none":
      return "In-app only";
    case "default":
      return "All destinations";
    default:
      return INACTIVE_PLACEHOLDER;
  }
};

const RulesSection = () => {
  const { rules, maintenanceWindows, pauseRule, resumeRule, removeRule, removeMaintenanceWindow } = useAlertsContext();
  const canManage = useHasPermission("alert:manage");
  const canReadMiners = useHasPermission("miner:read");
  // Rule create/edit additionally require org-wide miner:read server-side
  // (rules fan per-device alerts out); pause/window/delete stay on alert:manage.
  const canWriteRules = canManage && canReadMiners;

  const [maintenanceWindowPrefillRuleId, setMaintenanceWindowPrefillRuleId] = useState<string | null>(null);
  const [showMaintenanceWindowModal, setShowMaintenanceWindowModal] = useState(false);
  const [showRuleModal, setShowRuleModal] = useState(false);
  const [editingRule, setEditingRule] = useState<Rule | null>(null);
  const [deliveryRule, setDeliveryRule] = useState<Rule | null>(null);

  // Names the containers in the table and serves the editor's picker. A page
  // whose rules list no devices needs it only while the editor is open. The
  // table needs it once; only the editor needs it kept current.
  const containerCatalog = useContainerCatalog(
    showRuleModal || rules.some((rule) => (rule.config?.scope?.device_ids.length ?? 0) > 0),
    showRuleModal,
  );

  const now = useNow(MAINTENANCE_WINDOW_CLOCK_INTERVAL_MS);
  const { mutedRuleIds, liftableWindowIdsByRule } = useMemo(() => {
    const activeWindows = maintenanceWindows.filter((w) => isMaintenanceWindowActive(w, now));
    // Lifting from a rule row only deletes windows scoped to exactly that rule,
    // so it can't silently un-mute the window's other targets. Track every such
    // window, not just the last one, so lifting clears overlapping ones too.
    const liftable = new Map<string, string[]>();
    activeWindows.forEach((w) => {
      if (w.rule_ids.length === 1) {
        const [ruleId] = w.rule_ids;
        const ids = liftable.get(ruleId) ?? [];
        ids.push(w.id);
        liftable.set(ruleId, ids);
      }
    });
    const muted = new Set(rules.filter((rule) => isRuleFullyMuted(rule, activeWindows)).map((rule) => rule.id));
    return { mutedRuleIds: muted, liftableWindowIdsByRule: liftable };
  }, [rules, maintenanceWindows, now]);

  const sortedRules = useMemo(
    () =>
      rules
        .slice()
        .sort(
          (a, b) =>
            Number(!a.enabled) - Number(!b.enabled) || a.group.localeCompare(b.group) || a.name.localeCompare(b.name),
        ),
    [rules],
  );

  const handleTogglePause = useCallback(
    async (rule: Rule) => {
      try {
        if (rule.enabled) {
          await pauseRule(rule.id);
          pushToast({ message: `Paused: ${rule.name}`, status: STATUSES.success });
        } else {
          await resumeRule(rule.id);
          pushToast({ message: `Resumed: ${rule.name}`, status: STATUSES.success });
        }
      } catch (error) {
        pushToast({
          message: getErrorMessage(error, "Failed to update rule"),
          status: STATUSES.error,
        });
      }
    },
    [pauseRule, resumeRule],
  );

  const handleMaintenanceWindowOrLift = useCallback(
    async (rule: Rule) => {
      const activeIds = liftableWindowIdsByRule.get(rule.id) ?? [];
      if (activeIds.length > 0) {
        try {
          // Lift every active window for the rule so it isn't left muted by an overlapping one.
          await Promise.all(activeIds.map((id) => removeMaintenanceWindow(id)));
          pushToast({
            message: activeIds.length > 1 ? "Quiet periods lifted" : "Quiet period lifted",
            status: STATUSES.success,
          });
        } catch (error) {
          pushToast({
            message: getErrorMessage(error, "Failed to lift quiet period"),
            status: STATUSES.error,
          });
        }
      } else {
        setMaintenanceWindowPrefillRuleId(rule.id);
        setShowMaintenanceWindowModal(true);
      }
    },
    [liftableWindowIdsByRule, removeMaintenanceWindow],
  );

  const handleDelete = useCallback(
    async (rule: Rule) => {
      try {
        await removeRule(rule.id);
        pushToast({ message: `Deleted: ${rule.name}`, status: STATUSES.success });
      } catch (error) {
        pushToast({
          message: getErrorMessage(error, "Failed to delete rule"),
          status: STATUSES.error,
        });
      }
    },
    [removeRule],
  );

  const actions: ListAction<Rule>[] = useMemo(
    () => [
      {
        title: "Edit",
        icon: <Edit />,
        // Without the stored config the modal can't prefill the real trigger,
        // and saving would silently rewrite the rule as an offline check.
        hidden: (rule) => !canWriteRules || rule.origin !== "user" || !rule.config,
        actionHandler: (rule) => {
          setEditingRule(rule);
          setShowRuleModal(true);
        },
      },
      {
        title: "Edit delivery",
        icon: <Notification />,
        // Routing is org-owned, so it applies to provisioned rules too; the server gates it like other rule mutations.
        hidden: () => !canWriteRules,
        actionHandler: (rule) => {
          setDeliveryRule(rule);
        },
      },
      {
        title: (rule) => (rule.enabled ? "Pause" : "Resume"),
        icon: (rule) => (rule.enabled ? <Pause /> : <Play />),
        actionHandler: (rule) => {
          void handleTogglePause(rule);
        },
      },
      {
        title: (rule) => (liftableWindowIdsByRule.has(rule.id) ? "Lift quiet period" : "Quiet period"),
        icon: <Stop />,
        actionHandler: (rule) => {
          void handleMaintenanceWindowOrLift(rule);
        },
      },
      {
        title: "Delete",
        icon: <Trash />,
        variant: "destructive",
        hidden: (rule) => rule.origin !== "user",
        actionHandler: (rule) => {
          void handleDelete(rule);
        },
      },
    ],
    [handleTogglePause, handleMaintenanceWindowOrLift, handleDelete, liftableWindowIdsByRule, canWriteRules],
  );

  const colConfig: ColConfig<Rule, string, RuleColumns> = useMemo(
    () => ({
      name: {
        component: (rule) => (
          <div className="flex min-w-0 flex-col gap-1">
            <span className="truncate text-emphasis-300 text-text-primary">{rule.name}</span>
            <span className="truncate text-200 text-text-primary-70">
              {rule.origin === "user" ? "Custom rule" : "Default rule"}
            </span>
          </div>
        ),
        width: "w-80",
      },
      condition: {
        component: (rule) => (
          <div className="flex min-w-0 flex-col gap-1">
            <span className="truncate text-text-primary">{formatRuleCondition(rule)}</span>
            <span className="truncate text-200 text-text-primary-70">{rule.severity || INACTIVE_PLACEHOLDER}</span>
          </div>
        ),
        width: "w-96",
      },
      scope: {
        component: (rule) => (
          <span className="truncate text-text-primary">{formatRuleScope(rule, containerCatalog)}</span>
        ),
        width: "w-40",
      },
      delivery: {
        component: (rule) => <span className="truncate text-text-primary">{formatRuleDelivery(rule)}</span>,
        width: "w-40",
      },
      status: {
        component: (rule) => {
          if (!rule.enabled) {
            return <StatusDot dotClass="bg-text-primary-30">Paused</StatusDot>;
          }
          // Active maintenance windows covering every channel the rule delivers to suppress it even while enabled.
          if (mutedRuleIds.has(rule.id)) {
            return <StatusDot dotClass="bg-intent-warning-fill">Muted</StatusDot>;
          }
          return <StatusDot dotClass="bg-intent-success-fill">Active</StatusDot>;
        },
        width: "w-80",
      },
    }),
    [mutedRuleIds, containerCatalog],
  );

  return (
    <section className="flex flex-col gap-4 rounded-xl border border-border-5 p-6">
      <div className="flex flex-col gap-1">
        <div className="flex items-center justify-between">
          <Header title="Rules" titleSize="text-heading-200" />
          {canWriteRules ? (
            <Button
              variant={variants.secondary}
              size={sizes.compact}
              text="Add rule"
              onClick={() => {
                setEditingRule(null);
                setShowRuleModal(true);
              }}
            />
          ) : null}
        </div>
        <p className="text-300 text-text-primary-50">
          Conditions that decide when an alert fires. Add your own rule on a fleet metric, or work with the provisioned
          defaults — pause one to silence it indefinitely, or attach a quiet period to mute it for a finite period.
        </p>
      </div>

      <List<Rule, string, RuleColumns>
        items={sortedRules}
        itemKey="id"
        activeCols={activeCols}
        colTitles={colTitles}
        colConfig={colConfig}
        hideTotal
        noDataElement={
          <div className="py-10 text-center text-text-primary-50">
            {canWriteRules
              ? "No rules yet — click Add rule to set one up."
              : "No rules yet — ask an alert manager to add one."}
          </div>
        }
        actions={canManage ? actions : []}
        applyColumnWidthsToCells
        tableClassName={rulesTableClassName}
      />

      <AddMaintenanceWindowModal
        open={showMaintenanceWindowModal}
        editingMaintenanceWindow={null}
        prefillRuleId={maintenanceWindowPrefillRuleId}
        onDismiss={() => {
          setShowMaintenanceWindowModal(false);
          setMaintenanceWindowPrefillRuleId(null);
        }}
      />

      <AddRuleModal
        open={showRuleModal}
        editingRule={editingRule}
        containerCatalog={containerCatalog}
        onDismiss={() => {
          setShowRuleModal(false);
          setEditingRule(null);
        }}
      />

      <EditDeliveryModal open={deliveryRule !== null} rule={deliveryRule} onDismiss={() => setDeliveryRule(null)} />
    </section>
  );
};

export default RulesSection;
