import type { ReactNode } from "react";

import Row from "@/shared/components/Row";

interface SettingsRowProps {
  label: ReactNode;
  /** The value, an inline action, or both. */
  children: ReactNode;
  /** Applied to the value container. */
  testId?: string;
}

/** A settings label and value row, so every settings section uses the same typography. */
const SettingsRow = ({ label, children, testId }: SettingsRowProps) => (
  <Row className="flex items-center justify-between gap-4">
    <h4 className="text-emphasis-300">{label}</h4>
    <div className="flex min-w-0 items-center justify-end gap-4 text-right text-300 wrap-anywhere" data-testid={testId}>
      {children}
    </div>
  </Row>
);

export default SettingsRow;
