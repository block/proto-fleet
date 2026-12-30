import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, type Mock, test, vi } from "vitest";

import LogsWrapper from "./LogsWrapper";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";

vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: vi.fn() }));
vi.mock("@/protoOS/api", () => ({
  usePoll: vi.fn(),
  useSystemLogs: () => ({ data: undefined, fetchData: vi.fn() }),
}));
vi.mock("@/shared/components/Logs", () => ({ default: () => <div>System logs</div> }));
vi.mock("@/protoOS/features/controllerLogs/ControllerLogs", () => ({
  CONTROLLER_RECORDS_POLL_MS: 10_000,
  default: () => <div>Adapter controller logs</div>,
}));
vi.mock("@/shared/features/controllerLogs/ControllerLogs", () => ({
  default: ({ listAuditEvents, pollIntervalMs }: { listAuditEvents?: unknown; pollIntervalMs?: number }) => (
    <div>{`Host controller logs${listAuditEvents ? " with audit" : ""} every ${pollIntervalMs}`}</div>
  ),
}));

describe("LogsWrapper", () => {
  beforeEach(() => vi.clearAllMocks());

  test("prefers the host controller records over the adapter", () => {
    (useMinerHosting as Mock).mockReturnValue({
      adapter: { getControllerLogs: vi.fn() },
      controllerRecords: { readLogs: vi.fn(), listAuditEvents: vi.fn() },
    });
    render(<LogsWrapper />);
    expect(screen.getByText("Host controller logs with audit every 10000")).toBeInTheDocument();
  });

  test("uses the adapter controller logs without a host source", () => {
    (useMinerHosting as Mock).mockReturnValue({ adapter: { getControllerLogs: vi.fn() } });
    render(<LogsWrapper />);
    expect(screen.getByText("Adapter controller logs")).toBeInTheDocument();
  });

  test("falls back to the system logs", () => {
    (useMinerHosting as Mock).mockReturnValue({ adapter: {}, controllerRecords: {} });
    render(<LogsWrapper />);
    expect(screen.getByText("System logs")).toBeInTheDocument();
  });
});
