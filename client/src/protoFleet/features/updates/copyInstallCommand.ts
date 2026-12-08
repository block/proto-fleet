import { copyToClipboardWithToast } from "@/shared/features/toaster/copyToClipboardWithToast";

// Keep the manual fallback's clipboard feedback consistent wherever the
// Settings update flow renders it.
export const copyInstallCommand = (installCommand: string) => {
  void copyToClipboardWithToast(installCommand, {
    copied: "Install command copied to clipboard",
    failed: "Couldn't copy install command",
  });
};
