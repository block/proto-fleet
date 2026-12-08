export const powerTargetModes = {
  default: "default",
  max: "max",
  custom: "custom",
};

export type PowerTargetMode = (typeof powerTargetModes)[keyof typeof powerTargetModes];
