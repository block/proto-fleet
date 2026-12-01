import type { ReactNode } from "react";

export type SegmentedControlVariant = "sliding" | "wrapping";

export type Segment = {
  key: string;
  title: ReactNode;
};
