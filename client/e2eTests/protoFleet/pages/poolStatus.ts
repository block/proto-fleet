import { expect, type Page } from "@playwright/test";

export class PoolStatusPage {
  constructor(private page: Page) {}

  row(name: string) {
    return this.page.getByTestId("list-row").filter({ has: this.page.getByText(name, { exact: true }) });
  }

  async expectPool(name: string, status: string) {
    await expect(this.row(name).getByTestId("poolConfiguration")).toHaveText(status);
  }

  async openRecovery() {
    await this.row("Recovery required miner").getByRole("button", { name: "Needs attention", exact: true }).click();
    const dialog = this.page.getByRole("dialog", { name: "Pool configuration", exact: true });
    await expect(dialog).toContainText("Pool changes blocked");
    await expect(dialog).toContainText("Contact an administrator to recover the operation before another pool change.");
    await expect(dialog.getByRole("button", { name: "Reapply", exact: true })).toBeDisabled();
    await expect(dialog).toHaveCSS("opacity", "1");
    await expect(dialog.locator("..")).toHaveCSS("opacity", "1");
    return dialog;
  }
}
