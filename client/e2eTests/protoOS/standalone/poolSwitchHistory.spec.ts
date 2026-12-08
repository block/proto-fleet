import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { encodeEnvelope } from "@connectrpc/connect/protocol";
import { endStreamFlag } from "@connectrpc/connect/protocol-connect";
import { expect, test } from "@playwright/test";
import { LogLevel } from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/common_pb";
import {
  type GetLogsRequest,
  GetLogsRequestSchema,
  GetLogsResponseSchema,
  GetSystemStatusResponseSchema,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/system_pb";

test("reads recorded pool switches and keeps the history if a refresh fails", async ({ page }) => {
  const messages = [
    "active pool exceeded max failures, failing over pool=Primary",
    "pool activated pool=Backup priority=2 extranonce1=ab",
    "failing back to higher-priority pool from=Backup to=Primary",
    "active pool notify timeout, failing over pool=Primary last_notify=5m0s conn_alive=true last_recv=5m0s msg_count=10",
  ];
  const frames = messages.map((message, index) => {
    const entry = create(GetLogsResponseSchema, {
      component: "frigate",
      message,
      timestamp: { seconds: 1_795_000_000n + BigInt(index * 60) },
    });
    return encodeEnvelope(0, toBinary(GetLogsResponseSchema, entry));
  });
  const body = Buffer.concat([...frames, encodeEnvelope(endStreamFlag, Buffer.from("{}"))]);
  const streamError = encodeEnvelope(
    endStreamFlag,
    Buffer.from(JSON.stringify({ error: { code: "unavailable", message: "Stream interrupted" } })),
  );
  const partialHistory = Buffer.concat([frames[0], streamError]);
  const interruptedBeforeSwitch = Buffer.concat([frames[1], streamError]);
  let responseBody: Buffer | "silent" | undefined = body;
  const requests: GetLogsRequest[] = [];
  await page.route("**/mdk.v2.SystemService/GetLogs", (route) => {
    // Connect prefixes a streaming message with one flag byte and four length bytes.
    const payload = route.request().postDataBuffer();
    if (!payload) throw new Error("Expected a GetLogs request");
    requests.push(fromBinary(GetLogsRequestSchema, payload.subarray(5)));
    if (responseBody === "silent") return; // Hold the stream open until the client cancels it.
    if (responseBody) return route.fulfill({ contentType: "application/connect+proto", body: responseBody });
    return route.fulfill({ status: 503, json: { code: "unavailable", message: "Controller unavailable" } });
  });
  const toggle = page.getByText("Pool switch history", { exact: true });
  const history = page.getByRole("list", { name: "Recorded pool switches" });
  const rows = history.getByRole("listitem");

  const refresh = page.getByTestId("pool-switch-history-refresh");
  const expectedSwitches = [
    /Stopped using Primary.*The pool stopped sending new work/,
    /Switched from Backup to Primary.*A higher-priority pool became available/,
    /Stopped using Primary.*The pool failed its connection checks/,
  ];

  await test.step("open the controller history independently of share statistics", async () => {
    await page.goto("/pools");
    await expect(toggle).toBeVisible();
    expect(requests).toHaveLength(0);
    await toggle.click();
    await expect(rows).toHaveText(expectedSwitches);
    expect(requests).toMatchObject([{ component: "frigate", level: LogLevel.INFO, tail: 1000 }]);
    const recovery = rows.filter({ hasText: "Switched from Backup to Primary" });
    await expect(recovery.locator("time")).toHaveAttribute("datetime", "2026-11-18T11:08:40Z");
    await expect(page.getByText(/Logs available from/)).toBeVisible();
  });

  await test.step("keep the last successful read when the controller goes offline", async () => {
    responseBody = undefined;
    await refresh.click();
    await expect(page.getByText("Could not refresh pool switch history")).toBeVisible();
    const warning = page.getByTestId("pool-switch-history-stale");
    await expect(warning).toContainText("Showing data read at");
    await expect(warning).not.toContainText("503");
    await expect(rows).toHaveText(expectedSwitches);
  });

  await test.step("keep the complete timeline if the new log ends early", async () => {
    responseBody = partialHistory;
    await refresh.click();
    await expect(page.getByText(/The log read stopped early/)).toBeVisible();
    await expect(rows).toHaveText(expectedSwitches);
  });

  await test.step("show new switches when an interrupted read includes the complete previous list", async () => {
    responseBody = Buffer.concat([frames[0], encodeEnvelope(endStreamFlag, Buffer.from("{}"))]);
    await refresh.click();
    await expect(rows).toHaveText([expectedSwitches[2]]);
    responseBody = Buffer.concat([...frames, streamError]);
    await refresh.click();
    await expect(rows).toHaveText(expectedSwitches);
    await expect(page.getByText("Log stream interrupted", { exact: true })).toBeVisible();
    await expect(page.getByText("Could not refresh pool switch history")).toHaveCount(0);
  });

  await test.step("show a partial first read and keep its switch until a better read arrives", async () => {
    await toggle.click();
    await expect(history).toHaveCount(0);
    responseBody = partialHistory;
    await toggle.click();
    await expect(page.getByText("Log stream interrupted", { exact: true })).toBeVisible();
    await expect(rows).toHaveText([expectedSwitches[2]]);

    responseBody = interruptedBeforeSwitch;
    await refresh.click();
    await expect(page.getByText(/The log read stopped early/)).toBeVisible();
    await expect(rows).toHaveText([expectedSwitches[2]]);

    responseBody = Buffer.concat([...frames, streamError]);
    await refresh.click();
    await expect(rows).toHaveText(expectedSwitches);
    await expect(page.getByText("Could not refresh pool switch history")).toHaveCount(0);

    responseBody = partialHistory;
    await refresh.click();
    await expect(page.getByText(/The log read stopped early: Stream interrupted/)).toBeVisible();
    await expect(rows).toHaveText(expectedSwitches);

    responseBody = body;
    await refresh.click();
    await expect(rows).toHaveText(expectedSwitches);
    await expect(page.getByText("Could not refresh pool switch history")).toHaveCount(0);
  });

  await test.step("show which controller supplied the new history, even when the read is incomplete", async () => {
    let serverId = "standby";
    await page.route("**/mdk.v2.SystemService/GetSystemStatus", (route) =>
      route.fulfill({
        contentType: "application/proto",
        body: Buffer.from(
          toBinary(GetSystemStatusResponseSchema, create(GetSystemStatusResponseSchema, { status: { serverId } })),
        ),
      }),
    );
    responseBody = partialHistory;
    await refresh.click();
    await expect(page.getByText(/The log source changed from .+ to standby\./)).toBeVisible();
    await expect(rows).toHaveText([expectedSwitches[2]]);

    serverId = "";
    responseBody = interruptedBeforeSwitch;
    await refresh.click();
    const stale = page.getByTestId("pool-switch-history-stale");
    await expect(stale).toContainText("The controller ID could not be confirmed for the latest read.");
    await expect(stale).toContainText("Stream interrupted");
    await expect(rows).toHaveText([expectedSwitches[2]]);
    await expect(page.getByTestId("pool-switch-history-refresh-read-at")).toContainText("from standby");

    responseBody = "silent";
    await refresh.click();
    await expect(stale).toContainText("The controller did not send any log entries or report its ID.");
    await expect(rows).toHaveText([expectedSwitches[2]]);

    serverId = "primary";
    await refresh.click();
    await expect(page.getByText("The log source changed from standby to primary.")).toBeVisible();
    await expect(page.getByText("No log entries received")).toBeVisible();
    await expect(stale).toHaveCount(0);
    await expect(rows).toHaveCount(0);

    serverId = "";
    responseBody = body;
    await refresh.click();
    await expect(rows).toHaveText(expectedSwitches);
    responseBody = partialHistory;
    await refresh.click();
    await expect(stale).toContainText("The log read stopped early: Stream interrupted");
    await expect(stale).not.toContainText("controller ID");
    await expect(rows).toHaveText(expectedSwitches);

    responseBody = body;
    await refresh.click();
    await expect(stale).toHaveCount(0);

    serverId = "primary";
    responseBody = partialHistory;
    await refresh.click();
    await expect(stale).toContainText("The log read stopped early: Stream interrupted");
    await expect(rows).toHaveText(expectedSwitches);

    serverId = "standby";
    await refresh.click();
    await expect(page.getByText("The log source changed from primary to standby.")).toBeVisible();
    await expect(stale).toHaveCount(0);
    await expect(rows).toHaveText([expectedSwitches[2]]);
  });
});
