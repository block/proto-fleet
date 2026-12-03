import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { PoolSettingsComparison } from "./PoolSettingsComparison";
import { ReportedPoolSchema } from "@/protoFleet/api/generated/poolconfigurations/v1/poolconfigurations_pb";

it("renders translated Stratum V2 bridge endpoints without marking a URL mismatch", () => {
  const expected = [
    create(ReportedPoolSchema, {
      priority: 0,
      url: "stratum2+tcp://v2.pool.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72",
      username: "alice.miner-1",
    }),
  ];
  const reported = [
    create(ReportedPoolSchema, {
      priority: 0,
      url: "stratum+tcp://192.168.10.5:34000",
      username: "alice.miner-1",
      sv2Translated: true,
    }),
  ];

  render(<PoolSettingsComparison expected={expected} reported={reported} assigned />);

  const deviceCell = screen.getByText("stratum+tcp://192.168.10.5:34000 (via SV2 bridge)");
  expect(deviceCell).toBeInTheDocument();
  expect(deviceCell.className).not.toContain("text-text-critical");
});
