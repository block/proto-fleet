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
  expect(await source.getBoardReadings!(["7"], signal)).toMatchObject([
    {
      asics: [{ temperatureC: 61 }],
    },
  ]);
  expect(getAccountModuleView).toHaveBeenCalledWith(
    { accountId: "account-a", moduleId: 42n },
    expect.objectContaining({ signal }),
  );
  expect(getAccountBoardASICReadings).toHaveBeenCalledWith(
    { accountId: "account-a", hashboardId: 7n, installationId: 12n },
    expect.objectContaining({ signal }),
  );
  await expect(source.getBoardReadings!(["another-board"], signal)).rejects.toThrow(/unavailable/);
  expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(1);
  // Each poll resolves the current installation, without using MAC or serial.
  module.module!.slots[0].board!.macAddress = "invalid";
  module.module!.slots[0].board!.installationId = 13n;
  await source.getBoardReadings!(["7"], signal);
  expect(getAccountBoardASICReadings).toHaveBeenLastCalledWith(
    { accountId: "account-a", hashboardId: 7n, installationId: 13n },
    expect.objectContaining({ signal }),
  );
  module.module!.slots[0].board!.installationId = 0n;
  await expect(source.getBoardReadings!(["7"], signal)).rejects.toThrow(/unavailable/);
  expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(2);
});

test("shares one installation lookup per poll and cancels before the next board", async () => {
  const module = create(GetAccountModuleViewResponseSchema, {
    module: { slots: [7n, 8n, 9n].map((id) => ({ board: { hashboardId: id, installationId: id + 10n } })) },
  });
  const getAccountModuleView = vi.fn(async () => module);
  let finish!: (response: ReturnType<typeof create<typeof GetAccountBoardASICReadingsResponseSchema>>) => void;
  const getAccountBoardASICReadings = vi.fn(
    () =>
      new Promise<ReturnType<typeof create<typeof GetAccountBoardASICReadingsResponseSchema>>>(
        (resolve) => (finish = resolve),
      ),
  );
  const source = accountModuleSource({ getAccountModuleView, getAccountBoardASICReadings } as never, "account-a", 42n);
  const controller = new AbortController();
  const pending = source.getBoardReadings!(["7", "8", "9"], controller.signal);
  const rejected = expect(pending).rejects.toThrow("left");
  await vi.waitFor(() => expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(1));
  expect(getAccountModuleView).toHaveBeenCalledTimes(1);
  controller.abort(new Error("left"));
  finish(create(GetAccountBoardASICReadingsResponseSchema));
  await rejected;
  expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(1);

  getAccountBoardASICReadings.mockImplementation(async () => create(GetAccountBoardASICReadingsResponseSchema));
  await source.getBoardReadings!(["7", "8", "9"]);
  expect(getAccountModuleView).toHaveBeenCalledTimes(2);
  expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(4);
  [7n, 8n, 9n].forEach((id, index) => {
    expect(getAccountBoardASICReadings).toHaveBeenNthCalledWith(
      index + 2,
      { accountId: "account-a", hashboardId: id, installationId: id + 10n },
      expect.any(Object),
    );
  });
});

test("preserves explicit layout withdrawals from the account response", async () => {
  const getAccountModuleView = vi.fn(async () =>
    create(GetAccountModuleViewResponseSchema, {
      module: { slots: [{ board: { hashboardId: 7n, installationId: 12n } }] },
    }),
  );
  const getAccountBoardASICReadings = vi.fn(async () =>
    create(GetAccountBoardASICReadingsResponseSchema, {
      hashboardId: 7n,
      layoutCleared: true,
    }),
  );
  const source = accountModuleSource({ getAccountModuleView, getAccountBoardASICReadings } as never, "account-a", 42n);
  expect(await source.getBoardReadings!(["7"])).toEqual([{ asicsPerStack: 0, asics: [], layoutCleared: true }]);
});

test("keeps successful snapshots when the middle board fails", async () => {
  const getAccountModuleView = vi.fn(async () =>
    create(GetAccountModuleViewResponseSchema, {
      module: { slots: [7n, 8n, 9n].map((id) => ({ board: { hashboardId: id, installationId: id + 10n } })) },
    }),
  );
  const getAccountBoardASICReadings = vi.fn(async ({ hashboardId }: { hashboardId: bigint }) => {
    if (hashboardId === 8n) throw new Error("controller unavailable");
    return create(GetAccountBoardASICReadingsResponseSchema, { asics: [{ temperatureC: Number(hashboardId) }] });
  });
  const source = accountModuleSource({ getAccountModuleView, getAccountBoardASICReadings } as never, "account-a", 42n);
  expect(await source.getBoardReadings!(["7", "8", "9"])).toMatchObject([
    { asics: [{ temperatureC: 7 }] },
    { error: "controller unavailable" },
    { asics: [{ temperatureC: 9 }] },
  ]);
  expect(getAccountBoardASICReadings).toHaveBeenCalledTimes(3);
});
