import { pushToast, STATUSES } from "@/shared/features/toaster";
import { copyToClipboard } from "@/shared/utils/utility";

interface CopyToastMessages {
  /** The message after a copy, for example "API key copied to clipboard". */
  copied: string;
  /** The message after a copy that failed. */
  failed: string;
}

/** Copies `text` to the clipboard, and shows a toast with the result. */
export const copyToClipboardWithToast = (text: string, { copied, failed }: CopyToastMessages): Promise<void> =>
  copyToClipboard(text)
    .then(() => {
      pushToast({ message: copied, status: STATUSES.success });
    })
    .catch(() => {
      pushToast({ message: failed, status: STATUSES.error });
    });
