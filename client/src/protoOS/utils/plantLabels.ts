export const controlLabels = {
  coolant_pump: "Coolant pump",
  dry_cooler: "Dry cooler",
  dry_cooler_auto: "Dry cooler mode",
  tank_led_light: "Tank lights",
  air_conditioner_1: "Air conditioner 1",
  air_conditioner_2: "Air conditioner 2",
};

export const setpointLabels = {
  coolant_pump_speed_hz: "Coolant pump speed",
  dry_cooler_auto_temp_c: "Dry cooler target inlet temperature",
  dry_cooler_manual_speed_percent: "Dry cooler manual speed",
  air_conditioner_1_temp_c: "Air conditioner 1 target temperature",
  air_conditioner_2_temp_c: "Air conditioner 2 target temperature",
};

const labels: Record<string, string> = { ...controlLabels, ...setpointLabels };
export function plantSettingLabel(name: string) {
  return labels[name] ?? plantName(name);
}

export function plantName(name: string) {
  const words = name.replaceAll("_", " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

export function plantComponentLabel(id: string) {
  const known = /^(pdu|tank|fan|air-conditioner|dry-cooler|coolant-pump)(?:-([a-z]|\d+))?$/i.exec(id);
  if (!known) return id;
  const [, kind, number] = known;
  const label = kind.toLowerCase() === "pdu" ? "Power distribution unit" : plantName(kind.replaceAll("-", " "));
  return number ? `${label} ${number.toUpperCase()}` : label;
}

export function plantControlState(name: string, enabled: boolean) {
  if (name === "dry_cooler_auto") return enabled ? "Automatic" : "Manual";
  return enabled ? "On" : "Off";
}
