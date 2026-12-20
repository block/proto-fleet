import { afterEach, expect, it, vi } from "vitest";
import { readSummaryInWorker } from "./readSummaryInWorker";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it.each(["caller", "deadline"] as const)("terminates an unresponsive worker on %s cancellation", async (source) => {
  const caller = new AbortController();
  const deadline = new AbortController();
  vi.spyOn(AbortSignal, "timeout").mockReturnValue(deadline.signal);
  const terminate = vi.fn();
  const postMessage = vi.fn();
  vi.stubGlobal(
    "Worker",
    class {
      terminate = terminate;
      postMessage = postMessage;
    },
  );
  const bytes = new Uint8Array(8);
  const reading = readSummaryInWorker(bytes, 64, caller.signal);
  expect(postMessage).toHaveBeenCalledWith({ bytes, size: 64 }, [bytes.buffer]);
  if (source === "caller") caller.abort(new Error("Selection changed"));
  else deadline.abort();
  await expect(reading).rejects.toThrow(source === "caller" ? "Selection changed" : "took too long");
  expect(terminate).toHaveBeenCalledTimes(1);
});
