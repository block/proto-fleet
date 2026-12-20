import { describe, expect, it } from "vitest";

import { V2Severity } from "./generated/generatedApi";
import { toErrorObservations } from "./normalize";

// An active plant alarm is also an entry of the error list. These tests pin
// that entry: its severity, the label of its message, and the texts that the
// adapter makes when the controller sends no identifier, name, or component.

type Health = NonNullable<Parameters<typeof toErrorObservations>[2]>;

const alarmErrors = (alarms: Health["alarms"]) =>
  toErrorObservations({ containerMap: { tanks: [] } }, "ct1-a", { alarms }).reports;

const owner = { kind: "container", id: "container:ct1-a" };

describe("the error of a plant alarm", () => {
  it.each([
    [V2Severity.SEVERITY_CRITICAL, "critical", "Critical"],
    [V2Severity.SEVERITY_ERROR, "critical", "Error"],
    [V2Severity.SEVERITY_WARNING, "warning", "Warning"],
    [V2Severity.SEVERITY_INFO, "info", "Info"],
    [V2Severity.SEVERITY_UNSPECIFIED, "unknown", "Severity unknown"],
    [undefined, "unknown", "Severity unknown"],
    // The Connect client gives this name to an enum number that it does not know.
    ["SEVERITY_9" as V2Severity, "unknown", "Severity unknown"],
  ])("has the severity and the label for %s", (wireSeverity, severity, label) => {
    expect(alarmErrors([{ id: "pump_overload", name: "Coolant pump overload", severity: wireSeverity }])).toEqual([
      {
        id: "container:ct1-a:alarm:pump_overload",
        code: "pump_overload",
        title: "Coolant pump overload",
        message: `${label}: Coolant pump overload`,
        owner,
        severity,
      },
    ]);
  });

  it("names the component in the message", () => {
    const [error] = alarmErrors([
      { id: "fan_warning", name: "Cooling fan slow", componentId: "fan-2", severity: V2Severity.SEVERITY_WARNING },
    ]);

    expect(error.message).toBe("Warning: Cooling fan slow · Component fan-2");
  });

  it("removes the spaces around the name", () => {
    const [error] = alarmErrors([{ id: "a1", name: " Coolant low pressure ", severity: V2Severity.SEVERITY_ERROR }]);

    expect(error.title).toBe("Coolant low pressure");
    expect(error.message).toBe("Error: Coolant low pressure");
  });

  it("uses the identifier as the title when the alarm has no name", () => {
    expect(alarmErrors([{ id: "pump_overload", severity: V2Severity.SEVERITY_CRITICAL }])).toEqual([
      {
        id: "container:ct1-a:alarm:pump_overload",
        code: "pump_overload",
        title: "pump_overload",
        message: "Critical: pump_overload",
        owner,
        severity: "critical",
      },
    ]);
  });

  it("makes the identifier from the component and the position when the alarm has no identifier", () => {
    const errors = alarmErrors([
      { id: "a1", severity: V2Severity.SEVERITY_INFO },
      { name: "Cooling fan slow", componentId: "fan-2", severity: V2Severity.SEVERITY_WARNING },
    ]);

    expect(errors[1]).toEqual({
      id: "container:ct1-a:alarm:fan-2:1",
      code: "PLANT_ALARM",
      title: "Cooling fan slow",
      message: "Warning: Cooling fan slow · Component fan-2",
      owner,
      severity: "warning",
    });
  });

  it("makes the identifier from the name and the position when the alarm has no identifier and no component", () => {
    expect(alarmErrors([{ name: "Door open", severity: V2Severity.SEVERITY_INFO }])).toEqual([
      {
        id: "container:ct1-a:alarm:Door open:0",
        code: "PLANT_ALARM",
        title: "Door open",
        message: "Info: Door open",
        owner,
        severity: "info",
      },
    ]);
  });

  it("uses a general title when the alarm has no name and no identifier", () => {
    expect(alarmErrors([{}])).toEqual([
      {
        id: "container:ct1-a:alarm:Container alarm:0",
        code: "PLANT_ALARM",
        title: "Container alarm",
        message: "Severity unknown: Container alarm",
        owner,
        severity: "unknown",
      },
    ]);
  });

  it("takes an empty identifier, name, or component as not sent", () => {
    expect(alarmErrors([{ id: "", name: "   ", componentId: "", severity: V2Severity.SEVERITY_CRITICAL }])).toEqual([
      {
        id: "container:ct1-a:alarm:Container alarm:0",
        code: "PLANT_ALARM",
        title: "Container alarm",
        message: "Critical: Container alarm",
        owner,
        severity: "critical",
      },
    ]);
  });

  it("gives no error when the controller reports no alarm", () => {
    expect(alarmErrors([])).toEqual([]);
    expect(alarmErrors(undefined)).toEqual([]);
  });
});
