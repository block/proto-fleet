import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import ReadNotices from "./ReadNotices";

const titles = {
  staleTitle: "Could not refresh controller records",
  unavailableTitle: "Controller records unavailable",
};

describe("ReadNotices", () => {
  it("shows the unavailable title without a bare HTTP status", () => {
    render(<ReadNotices {...titles} error="HTTP 503" testIdPrefix="records" />);

    expect(screen.getByTestId("records-unavailable")).toHaveTextContent(/^Controller records unavailable$/);
  });

  it("shows when stale records were read without a bare HTTP status", () => {
    render(<ReadNotices {...titles} fetchedAt="2026-11-13T10:00:00Z" error="http 502" testIdPrefix="records" />);

    const notice = within(screen.getByTestId("records-stale"));
    expect(notice.getByText(titles.staleTitle)).toBeInTheDocument();
    expect(notice.getByText(/^Showing data read at /)).toBeInTheDocument();
    expect(notice.queryByText(/http 502/i)).not.toBeInTheDocument();
  });

  it("shows an error message that includes more than an HTTP status", () => {
    const error = "HTTP 503: The controller is restarting.";
    render(<ReadNotices {...titles} error={error} testIdPrefix="records" />);

    expect(within(screen.getByTestId("records-unavailable")).getByText(error)).toBeInTheDocument();
  });
});
