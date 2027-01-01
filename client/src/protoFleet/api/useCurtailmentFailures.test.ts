import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import {
  CurtailmentEventSchema,
  CurtailmentTargetPhase,
  GetCurtailmentEventResponseSchema,
} from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";
import { useCurtailmentFailures } from "@/protoFleet/api/useCurtailmentFailures";

const { getCurtailmentEvent } = vi.hoisted(() => ({ getCurtailmentEvent: vi.fn() }));

vi.mock("@/protoFleet/api/clients", () => ({ curtailmentClient: { getCurtailmentEvent } }));

function eventWithFailure(eventUuid: string, reason: string) {
  return create(GetCurtailmentEventResponseSchema, {
    event: create(CurtailmentEventSchema, {
      eventUuid,
      targetRollup: {
        resolved: 1,
        failureCount: 1,
        failureReasons: [{ phase: CurtailmentTargetPhase.CURTAIL, reason, count: 1, deviceNames: ["CT1 North"] }],
      },
    }),
  });
}

describe("useCurtailmentFailures", () => {
  beforeEach(() => {
    getCurtailmentEvent.mockReset();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("reads the failures of the selected event only", async () => {
    getCurtailmentEvent.mockImplementation(({ eventUuid }: { eventUuid: string }) =>
      Promise.resolve(eventWithFailure(eventUuid, `reason of ${eventUuid}`)),
    );
    const { result, rerender } = renderHook(({ eventId }) => useCurtailmentFailures(eventId), {
      initialProps: { eventId: undefined as string | undefined },
    });
    expect(result.current).toEqual({ loadFailed: false });
    expect(getCurtailmentEvent).not.toHaveBeenCalled();

    rerender({ eventId: "first" });
    await waitFor(() =>
      expect(result.current.failures).toEqual({
        count: 1,
        reasons: [{ phase: "curtail", reason: "reason of first", count: 1, deviceNames: ["CT1 North"] }],
      }),
    );

    // The previous failures must not appear in the details of the next event.
    rerender({ eventId: "second" });
    expect(result.current.failures).toBeUndefined();
    await waitFor(() => expect(result.current.failures?.reasons[0].reason).toBe("reason of second"));
    expect(getCurtailmentEvent).toHaveBeenCalledTimes(2);
  });

  it("reports a failed read, and tries again until the event closes", async () => {
    vi.useFakeTimers();
    getCurtailmentEvent.mockRejectedValue(new Error("unavailable"));
    const { result, unmount } = renderHook(() => useCurtailmentFailures("event"));
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(result.current).toEqual({ loadFailed: true });

    getCurtailmentEvent.mockResolvedValueOnce(eventWithFailure("event", "no route to host"));
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(result.current.failures?.reasons[0].reason).toBe("no route to host");
    await act(() => vi.advanceTimersByTimeAsync(60_000));
    expect(getCurtailmentEvent).toHaveBeenCalledTimes(2);

    unmount();
    const { unmount: close } = renderHook(() => useCurtailmentFailures("event"));
    await act(() => vi.advanceTimersByTimeAsync(0));
    close();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(getCurtailmentEvent).toHaveBeenCalledTimes(3);
  });
});
