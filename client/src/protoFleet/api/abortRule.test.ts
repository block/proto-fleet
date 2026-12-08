import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { useBuildings } from "./buildings";
import { buildingsClient, deviceSetClient, minerCommandClient, pairingClient, sitesClient } from "./clients";
import { StreamCommandBatchUpdatesRequestSchema } from "./generated/minercommand/v1/command_pb";
import { DiscoverRequestSchema } from "./generated/pairing/v1/pairing_pb";
import { useSites } from "./sites";
import { useDeviceSets } from "./useDeviceSets";
import { useMinerCommand } from "./useMinerCommand";
import { useMinerPairing } from "./useMinerPairing";

// The abort rule of the callback functions that report through
// `useRpcErrorReporter`: an aborted request reports no result and no abort
// error, but a server error that arrives after the abort reaches `onError`.

vi.mock("./clients", () => ({
  buildingsClient: {
    listBuildings: vi.fn(),
    getBuilding: vi.fn(),
    deleteBuilding: vi.fn(),
  },
  sitesClient: {
    listSites: vi.fn(),
    deleteSite: vi.fn(),
  },
  deviceSetClient: { createRacks: vi.fn() },
  pairingClient: { discover: vi.fn() },
  minerCommandClient: { streamCommandBatchUpdates: vi.fn() },
}));

interface Callbacks {
  signal: AbortSignal;
  onSuccess: (...args: unknown[]) => void;
  onError: (...args: unknown[]) => void;
  onFinally: () => void;
}

type Hooks = {
  buildings: ReturnType<typeof useBuildings>;
  sites: ReturnType<typeof useSites>;
  deviceSets: ReturnType<typeof useDeviceSets>;
};

const cases = [
  {
    name: "useBuildings.listBuildings",
    request: vi.mocked(buildingsClient.listBuildings),
    call: (hooks: Hooks, callbacks: Callbacks) => hooks.buildings.listBuildings(callbacks),
    errorArguments: (message: string) => [message],
  },
  {
    name: "useBuildings.getBuilding",
    request: vi.mocked(buildingsClient.getBuilding),
    call: (hooks: Hooks, callbacks: Callbacks) => hooks.buildings.getBuilding({ id: 1n, ...callbacks }),
    errorArguments: (message: string) => [message],
  },
  {
    name: "useBuildings.deleteBuilding",
    request: vi.mocked(buildingsClient.deleteBuilding),
    call: (hooks: Hooks, callbacks: Callbacks) => hooks.buildings.deleteBuilding({ id: 1n, ...callbacks }),
    errorArguments: (message: string) => [message],
  },
  {
    name: "useSites.listSites",
    request: vi.mocked(sitesClient.listSites),
    call: (hooks: Hooks, callbacks: Callbacks) => hooks.sites.listSites(callbacks),
    errorArguments: (message: string, code: Code) => [message, code],
  },
  {
    name: "useSites.deleteSite",
    request: vi.mocked(sitesClient.deleteSite),
    call: (hooks: Hooks, callbacks: Callbacks) => hooks.sites.deleteSite({ id: 1n, ...callbacks }),
    errorArguments: (message: string) => [message],
  },
  {
    name: "useDeviceSets.createRacks",
    request: vi.mocked(deviceSetClient.createRacks),
    call: (hooks: Hooks, callbacks: Callbacks) => hooks.deviceSets.createRacks({ racks: [], ...callbacks }),
    errorArguments: (message: string) => [message, []],
  },
] as const;

const run = async (
  { request, call }: (typeof cases)[number],
  outcome: { resolve: unknown } | { reject: unknown },
  aborted: boolean,
) => {
  const controller = new AbortController();
  if (aborted) controller.abort();
  const mockRequest = request as unknown as ReturnType<typeof vi.fn>;
  if ("resolve" in outcome) mockRequest.mockResolvedValueOnce(outcome.resolve);
  else mockRequest.mockRejectedValueOnce(outcome.reject);
  const callbacks = { signal: controller.signal, onSuccess: vi.fn(), onError: vi.fn(), onFinally: vi.fn() };
  const { result } = renderHook(() => ({
    buildings: useBuildings(),
    sites: useSites(),
    deviceSets: useDeviceSets(),
  }));
  await act(async () => {
    await call(result.current, callbacks);
  });
  return callbacks;
};

describe.each(cases)("abort rule of $name", (testCase) => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("does not report the abort error of an aborted request", async () => {
    const { onSuccess, onError, onFinally } = await run(
      testCase,
      { reject: new ConnectError("canceled", Code.Canceled) },
      true,
    );
    expect(onSuccess).not.toHaveBeenCalled();
    expect(onError).not.toHaveBeenCalled();
    expect(onFinally).toHaveBeenCalledOnce();
  });

  it("reports a server error that arrives after the abort", async () => {
    const { onSuccess, onError, onFinally } = await run(
      testCase,
      { reject: new ConnectError("not permitted", Code.PermissionDenied) },
      true,
    );
    expect(onSuccess).not.toHaveBeenCalled();
    expect(onError).toHaveBeenCalledExactlyOnceWith(...testCase.errorArguments("not permitted", Code.PermissionDenied));
    expect(onFinally).toHaveBeenCalledOnce();
  });

  it("does not report the result of an aborted request", async () => {
    const { onSuccess, onError, onFinally } = await run(testCase, { resolve: { errors: [], racks: [] } }, true);
    expect(onSuccess).not.toHaveBeenCalled();
    expect(onError).not.toHaveBeenCalled();
    expect(onFinally).toHaveBeenCalledOnce();
  });

  it("reports the server error of a request that is not aborted", async () => {
    const { onError } = await run(
      testCase,
      { reject: new ConnectError("not permitted", Code.PermissionDenied) },
      false,
    );
    expect(onError).toHaveBeenCalledExactlyOnceWith(...testCase.errorArguments("not permitted", Code.PermissionDenied));
  });
});

describe("useBuildings.getBuilding for a building that does not exist", () => {
  const getBuilding = cases[1];
  const notFound = () => new ConnectError("building not found", Code.NotFound);

  it("gives no building to onSuccess when the request is not aborted", async () => {
    const { onSuccess, onError } = await run(getBuilding, { reject: notFound() }, false);
    expect(onSuccess).toHaveBeenCalledExactlyOnceWith(undefined);
    expect(onError).not.toHaveBeenCalled();
  });

  it("reports no result and no error after an abort", async () => {
    const { onSuccess, onError, onFinally } = await run(getBuilding, { reject: notFound() }, true);
    expect(onSuccess).not.toHaveBeenCalled();
    expect(onError).not.toHaveBeenCalled();
    expect(onFinally).toHaveBeenCalledOnce();
  });
});

describe("abort rule of the stream functions", () => {
  const streams = [
    {
      name: "useMinerPairing.discover",
      request: vi.mocked(pairingClient.discover),
      useStream: () => {
        const { discover } = useMinerPairing();
        return (controller: AbortController, onError: (message: string) => void) =>
          discover({
            discoverRequest: create(DiscoverRequestSchema),
            discoverAbortController: controller,
            onStreamData: vi.fn(),
            onError,
          });
      },
    },
    {
      name: "useMinerCommand.streamCommandBatchUpdates",
      request: vi.mocked(minerCommandClient.streamCommandBatchUpdates),
      useStream: () => {
        const { streamCommandBatchUpdates } = useMinerCommand();
        return (controller: AbortController, onError: (message: string) => void) =>
          streamCommandBatchUpdates({
            streamRequest: create(StreamCommandBatchUpdatesRequestSchema),
            streamAbortController: controller,
            onStreamData: vi.fn(),
            onError,
          });
      },
    },
  ] as const;

  const runStream = async ({ request, useStream }: (typeof streams)[number], failure: unknown, aborted: boolean) => {
    const controller = new AbortController();
    // The stream fails on its first read. For an aborted stream, the abort
    // comes first.
    (request as unknown as ReturnType<typeof vi.fn>).mockImplementationOnce(() => ({
      [Symbol.asyncIterator]: () => ({
        next: async () => {
          if (aborted) controller.abort();
          throw failure;
        },
      }),
    }));
    const onError = vi.fn();
    const { result } = renderHook(() => useStream());
    await act(async () => {
      await result.current(controller, onError);
    });
    return onError;
  };

  describe.each(streams)("$name", (stream) => {
    beforeEach(() => {
      vi.clearAllMocks();
    });

    it("does not report the abort error of an aborted stream", async () => {
      const onError = await runStream(stream, new ConnectError("canceled", Code.Canceled), true);
      expect(onError).not.toHaveBeenCalled();
    });

    it("does not report the abort error that an aborted fetch gives", async () => {
      const onError = await runStream(stream, new DOMException("The operation was aborted.", "AbortError"), true);
      expect(onError).not.toHaveBeenCalled();
    });

    it("reports a server error that arrives after the abort", async () => {
      const onError = await runStream(stream, new ConnectError("not permitted", Code.PermissionDenied), true);
      expect(onError).toHaveBeenCalledExactlyOnceWith("not permitted");
    });

    it("reports a canceled error from the server when the stream is not aborted", async () => {
      const onError = await runStream(stream, new ConnectError("scan canceled", Code.Canceled), false);
      expect(onError).toHaveBeenCalledExactlyOnceWith("scan canceled");
    });
  });
});
