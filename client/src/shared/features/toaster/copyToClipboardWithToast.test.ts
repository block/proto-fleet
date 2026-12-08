import { beforeEach, describe, expect, it, vi } from "vitest";

import { copyToClipboardWithToast } from "./copyToClipboardWithToast";
import { pushToast, STATUSES } from "@/shared/features/toaster";
import { copyToClipboard } from "@/shared/utils/utility";

vi.mock("@/shared/utils/utility", () => ({ copyToClipboard: vi.fn() }));
vi.mock("@/shared/features/toaster", () => ({
  pushToast: vi.fn(),
  STATUSES: { success: "success", error: "error" },
}));

const messages = { copied: "API key copied to clipboard", failed: "Failed to copy API key" };

describe("copyToClipboardWithToast", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("copies the text and shows the success message", async () => {
    vi.mocked(copyToClipboard).mockResolvedValueOnce(undefined);

    await copyToClipboardWithToast("secret", messages);

    expect(copyToClipboard).toHaveBeenCalledExactlyOnceWith("secret");
    expect(pushToast).toHaveBeenCalledExactlyOnceWith({ message: messages.copied, status: STATUSES.success });
  });

  it("shows the failure message when the copy fails, and does not reject", async () => {
    vi.mocked(copyToClipboard).mockRejectedValueOnce(new Error("denied"));

    await expect(copyToClipboardWithToast("secret", messages)).resolves.toBeUndefined();

    expect(pushToast).toHaveBeenCalledExactlyOnceWith({ message: messages.failed, status: STATUSES.error });
  });
});
