import { expect, test, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { accountModuleSource } from "./accountModuleSource";
import {
  GetAccountBoardASICReadingsResponseSchema,
  GetAccountModuleViewResponseSchema,
} from "@/protoFleet/api/generated/hosted/v1/hosted_pb";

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
  const getAccountBoardASICReadings = vi.fn(async () => {
    return create(GetAccountBoardASICReadingsResponseSchema, {
      hashboardId: 7n,
      asicsPerStack: 52,
      asics: [{ index: 0, temperatureC: 61 }],
    });
  });
  const source = accountModuleSource({ getAccountModuleView, getAccountBoardASICReadings } as never, "account-a", 42n);
  expect((await source.getModuleView()).slots[0].board?.boardKey).toBe("7");
  const signal = new AbortController().signal;
  expect(await source.getBoardReadings!("7", signal)).toMatchObject({
    asics: [{ temperatureC: 61 }],
  });
  expect(getAccountModuleView).toHaveBeenCalledWith(
    { accountId: "account-a", moduleId: 42n },
    expect.objectContaining({ signal }),
  );
  expect(getAccountBoardASICReadings).toHaveBeenCalledWith(
    { accountId: "account-a", hashboardId: 7n, installationId: 12n },
    expect.objectContaining({ signal }),
  );
  await expect(source.getBoardReadings!("another-board", signal)).rejects.toThrow(/unavailable/);
  expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(1);
  // Each poll resolves the current installation, without using MAC or serial.
  module.module!.slots[0].board!.macAddress = "invalid";
  module.module!.slots[0].board!.installationId = 13n;
  await source.getBoardReadings!("7", signal);
  expect(getAccountBoardASICReadings).toHaveBeenLastCalledWith(
    { accountId: "account-a", hashboardId: 7n, installationId: 13n },
    expect.objectContaining({ signal }),
  );
  module.module!.slots[0].board!.installationId = 0n;
  await expect(source.getBoardReadings!("7", signal)).rejects.toThrow(/unavailable/);
  expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(2);
});
