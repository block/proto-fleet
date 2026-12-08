import { cancelFrame, frame } from "motion/react";
import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";

import Modal from "@/shared/components/Modal";

const motionMaxResolveDelayMs = 40;

const stallEventLoop = (milliseconds: number) => {
  const end = performance.now() + milliseconds;
  while (performance.now() < end);
};

const renderModal = () =>
  render(
    <Modal open title="Title">
      <p>Body</p>
    </Modal>,
  );

// A Motion entrance animation starts at opacity zero, which toBeVisible() rejects. These tests fail if the test
// setup lets wall-clock animation frames decide when the content becomes visible.

it("shows modal content to a query that resolves immediately", async () => {
  renderModal();
  expect(await screen.findByText("Body")).toBeVisible();
});

it("shows modal content to the first query after an event loop stall", async () => {
  renderModal();
  stallEventLoop(motionMaxResolveDelayMs + 20);
  expect(await screen.findByText("Body")).toBeVisible();
  expect(screen.getByTestId("modal")).toHaveStyle({ opacity: "1" });
});

it("lets timers run while a Motion callback runs on each frame", async () => {
  const frameBudget = 1_000;
  let frames = 0;
  const countFrame = () => {
    frames++;
    if (frames === frameBudget) cancelFrame(countFrame);
  };
  frame.update(countFrame, true);
  try {
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(frames).toBeGreaterThan(1);
    expect(frames).toBeLessThan(frameBudget);
  } finally {
    cancelFrame(countFrame);
  }
});
