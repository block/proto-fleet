// @vitest-environment node
import { describe, expect, it } from "vitest";

import { formatActivityFilterLabel, formatLabel } from "./formatLabel";

describe("formatLabel", () => {
  it("uses readable labels for known event types", () => {
    expect(formatLabel("unpair_container")).toBe("Unpaired container");
    expect(formatLabel("login_failed")).toBe("Couldn't log in");
    expect(formatLabel("reboot")).toBe("Reboot miners");
    expect(formatLabel("set_rack_slot")).toBe("Updated rack position");
    expect(formatLabel("site.created")).toBe("Created site");
    expect(formatLabel("devices.reassigned_to_site")).toBe("Reassigned miners to site");
    expect(formatLabel("cli_reset_password")).toBe("Break-glass password reset");
    expect(formatLabel("maintenance.ticket_created")).toBe("Created repair ticket");
    expect(formatLabel("inventory.parts_imported")).toBe("Imported inventory parts");
  });

  it.each([
    ["rollout_advanced", "Advanced firmware update", "Firmware update advanced"],
    ["rollout_devices_skipped", "Skipped firmware update targets", "Firmware update targets skipped"],
    ["rollout_device_failed", "Firmware update target failed", "Firmware update target failed"],
    ["rollout_controller_timed_out", "Firmware update controller timed out", "Firmware update controller timed out"],
  ])("labels %s in activity and its filters", (eventType, label, filterLabel) => {
    expect(formatLabel(eventType)).toBe(label);
    expect(formatActivityFilterLabel(eventType)).toBe(filterLabel);
  });

  it("formats completed event types using the base event label", () => {
    expect(formatLabel("reboot.completed")).toBe("Reboot miners");
  });

  it("falls back to sentence-case labels without exposing backend separators", () => {
    expect(formatLabel("future_api_event.created")).toBe("Future API event created");
  });

  it("uses action-oriented labels for activity type filters", () => {
    expect(formatActivityFilterLabel("create_hosted_account_pool")).toBe("Create pool configuration");
    expect(formatActivityFilterLabel("account_assets_recalled")).toBe("Recall mining assets");
    expect(formatActivityFilterLabel("unpair_container")).toBe("Unpair container");
    expect(formatActivityFilterLabel("login")).toBe("Log in");
    expect(formatActivityFilterLabel("set_rack_slot")).toBe("Update rack position");
    expect(formatActivityFilterLabel("site.created")).toBe("Create site");
    expect(formatActivityFilterLabel("set_power_target.completed")).toBe("Update power target");
    expect(formatActivityFilterLabel("cli_reset_password")).toBe("Break-glass password reset");
    expect(formatActivityFilterLabel("maintenance.ticket_bulk_update")).toBe("Bulk update repair tickets");
    expect(formatActivityFilterLabel("inventory.part_updated")).toBe("Update inventory part");
  });

  it.each([
    ["create_pool_configuration", "Created pool configuration", "Create pool configuration"],
    ["set_default_pool_configuration", "Changed default pool configuration", "Change default pool configuration"],
    [
      "apply_default_pool_configuration",
      "Applied default pool configuration to miners",
      "Apply default pool configuration to miners",
    ],
  ])("labels pool configuration event %s", (eventType, label, filterLabel) => {
    expect(formatLabel(eventType)).toBe(label);
    expect(formatActivityFilterLabel(eventType)).toBe(filterLabel);
  });

  it("keeps curtailment lifecycle filter labels distinct from curtail commands", () => {
    expect(formatActivityFilterLabel("curtailment_started")).toBe("Curtailment started");
    expect(formatActivityFilterLabel("curtailment_started")).not.toBe(formatActivityFilterLabel("curtail"));
    expect(formatActivityFilterLabel("curtailment_admin_terminated")).toBe("Curtailment stopped");
  });
});
