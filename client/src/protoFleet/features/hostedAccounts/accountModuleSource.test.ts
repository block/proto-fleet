import { expect, test, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { accountModuleSource } from "./accountModuleSource";
import { StreamBoardASICReadingsResponseSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { GetAccountModuleViewResponseSchema } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";

test("opens only a board from the selected module, with its installation and cancellation signal", async () => {
  const module = create(GetAccountModuleViewResponseSchema, {
    module: {
      slots: [
        {
          position: 1,
          board: {
            hashboardId: 7n,
            installationId: 12n,
            macAddress: "AA:BB:CC:DD:EE:FF",
          },
        },
      ],
    },
  });
  const getAccountModuleView = vi.fn(async () => module);
  const streamBoardASICReadings = vi.fn(async function* () {
    yield create(StreamBoardASICReadingsResponseSchema, {
      hashboardId: 7n,
      observedAt: timestampFromDate(new Date("2026-12-15T12:00:00Z")),
      asicsPerStack: 52,
      asics: [{ index: 0, temperatureC: 61 }],
    });
  });
  const source = accountModuleSource({ getAccountModuleView } as never, "account-a", 42n, { streamBoardASICReadings });
  const signal = new AbortController().signal;
  const stream = source.streamBoardReadings!("aa:bb:cc:dd:ee:ff", signal)[Symbol.asyncIterator]();
  expect((await stream.next()).value).toMatchObject({
    observedAt: "2026-12-15T12:00:00.000Z",
    asics: [{ temperatureC: 61 }],
  });
  expect(getAccountModuleView).toHaveBeenCalledWith(
    { accountId: "account-a", moduleId: 42n },
    expect.objectContaining({ signal }),
  );
  expect(streamBoardASICReadings).toHaveBeenCalledWith({ board: { hashboardId: 7n, installationId: 12n } }, { signal });
  await expect(source.streamBoardReadings!("another-board", signal)[Symbol.asyncIterator]().next()).rejects.toThrow(
    /unavailable/,
  );
  expect(streamBoardASICReadings).toHaveBeenCalledTimes(1);
  module.module!.slots[0].board!.installationId = 0n;
  await expect(source.streamBoardReadings!("aa:bb:cc:dd:ee:ff", signal)[Symbol.asyncIterator]().next()).rejects.toThrow(
    /unavailable/,
  );
  expect(streamBoardASICReadings).toHaveBeenCalledTimes(1);
});
