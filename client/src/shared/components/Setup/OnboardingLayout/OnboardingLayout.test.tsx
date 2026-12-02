import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import OnboardingLayout from "./OnboardingLayout";

vi.mock("@/shared/components/StatusCircle", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/shared/components/StatusCircle")>()),
  default: ({ status }: { status: string }) => <span data-testid="step-status">{status}</span>,
}));

const steps = {
  miners: { label: "Miners", statusIndicator: "devicePaired" },
  security: { label: "Security", statusIndicator: "devicePaired" },
  settings: { label: "Settings", statusIndicator: "poolConfigured" },
};

const stepStatuses = () => screen.getAllByTestId("step-status").map((node) => node.textContent);

describe("OnboardingLayout", () => {
  it("renders the content without steps", () => {
    render(<OnboardingLayout>Content</OnboardingLayout>);

    expect(screen.getByText("Content")).toBeInTheDocument();
    expect(screen.queryByTestId("step-status")).not.toBeInTheDocument();
  });

  it("marks the current step, the completed steps, and the incomplete steps", () => {
    render(
      <OnboardingLayout steps={steps} currentStep="security" stepStatus={{ devicePaired: true, poolConfigured: false }}>
        Content
      </OnboardingLayout>,
    );

    expect(screen.getByText("Miners")).toBeInTheDocument();
    expect(stepStatuses()).toEqual(["normal", "warning", "inactive"]);
  });

  it("shows each other step as incomplete when no step status is supplied", () => {
    render(
      <OnboardingLayout steps={steps} currentStep="miners">
        Content
      </OnboardingLayout>,
    );

    expect(stepStatuses()).toEqual(["warning", "inactive", "inactive"]);
  });
});
