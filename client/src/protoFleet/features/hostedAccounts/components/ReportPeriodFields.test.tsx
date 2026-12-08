import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import ReportPeriodFields from "./ReportPeriodFields";

afterEach(() => vi.useRealTimers());

it("limits an ad hoc period to the 367 days the server accepts", () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date("2026-11-20T12:00:00Z"));
  const fields = (range: { start?: string; end?: string }) => (
    <ReportPeriodFields
      kind="ad_hoc"
      timezone="UTC"
      yearStart={{ month: 1, day: 1 }}
      quarterMonth={1}
      range={range}
      onChange={() => {}}
    />
  );
  const { rerender } = render(fields({ start: "2025-11-10" }));
  fireEvent.click(screen.getByTestId("period-last-day-trigger"));
  // 11 November 2026 is the 367th day; the 12th would make 368.
  expect(screen.getByTestId("period-last-day-calendar-day-11")).toBeEnabled();
  expect(screen.getByTestId("period-last-day-calendar-day-12")).toBeDisabled();

  rerender(fields({ end: "2026-11-12" }));
  fireEvent.click(screen.getByTestId("period-first-day-trigger"));
  for (let month = 0; month < 12; month += 1)
    fireEvent.click(screen.getByTestId("period-first-day-calendar-prev-month"));
  expect(screen.getByTestId("period-first-day-calendar-day-10")).toBeEnabled();
  expect(screen.getByTestId("period-first-day-calendar-day-9")).toBeDisabled();
});
