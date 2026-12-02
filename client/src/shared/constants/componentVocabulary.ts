/**
 * The words for each hardware component type. ProtoOS and ProtoFleet use this
 * one table for component names, sentences, and status titles.
 */
export const COMPONENT_VOCABULARY = {
  hashboard: { name: "Hashboard", singular: "hashboard", statusTitle: "Hashboard status" },
  psu: { name: "PSU", singular: "PSU", statusTitle: "PSU status" },
  fan: { name: "Fan", singular: "fan", statusTitle: "Fan status" },
  controlBoard: { name: "Control board", singular: "control board", statusTitle: "Control board status" },
  tank: { name: "Tank", singular: "tank", statusTitle: "Tank status" },
  // Issues that do not belong to one of the component types above.
  other: { name: "Needs attention", singular: "needs attention", statusTitle: "Needs attention" },
} as const satisfies Record<string, { name: string; singular: string; statusTitle: string }>;

export type ComponentType = keyof typeof COMPONENT_VOCABULARY;

/** The name of a component type as a label, for example "Control board". */
export const getComponentName = (type: ComponentType): string => COMPONENT_VOCABULARY[type].name;

/** The title of the status view of a component type, for example "Control board status". */
export const getComponentTitle = (type: ComponentType): string => COMPONENT_VOCABULARY[type].statusTitle;
