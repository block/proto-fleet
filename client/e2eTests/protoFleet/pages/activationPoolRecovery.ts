import { expect, type Page } from "@playwright/test";

export class ActivationPoolRecoveryPage {
  constructor(private readonly page: Page) {}

  private async authenticate() {
    await this.page.getByLabel("Username", { exact: true }).fill("host-operator");
    await this.page.getByLabel("Password", { exact: true }).fill("test-password");
    await this.page.getByRole("button", { name: "Continue", exact: true }).click();
  }

  async verifyContainerPoolsHidden() {
    await this.page.goto("/containers/ct1");
    await this.page.getByRole("button", { name: "Actions for Recovery CT1", exact: true }).click();
    await expect(this.page.getByRole("button", { name: "Disable mining groups", exact: true })).toBeVisible();
    await expect(this.page.getByRole("button", { name: "Container pool assignment", exact: true })).toHaveCount(0);
    await expect(this.page.getByRole("button", { name: "Edit pool configuration", exact: true })).toHaveCount(0);
    await expect(this.page.getByRole("button", { name: "Update worker name", exact: true })).toHaveCount(0);
  }

  async removeRetainedAssignment() {
    await this.page.getByRole("button", { name: "Remove container pool assignment", exact: true }).click();
    await this.authenticate();
    await expect(this.page.getByText(/current pool settings and mining state will remain unchanged/)).toBeVisible();
    await expect(this.page.getByRole("button", { name: "Clear pools and remove assignment", exact: true })).toHaveCount(
      0,
    );
    await this.page.getByRole("button", { name: "Remove assignment only", exact: true }).click();
    await expect(
      this.page.getByText(
        "No whole-container pool assignment remains. Manage pool configurations from the hashboards.",
      ),
    ).toBeVisible();
    await this.page.getByRole("button", { name: "Done", exact: true }).click();
  }

  async assignModule() {
    await this.page.goto("/containers/ct1/tanks/81/modules/91");
    await this.page.getByRole("button", { name: "Actions for Module 1", exact: true }).click();
    await this.page.getByRole("button", { name: "Edit pool configuration", exact: true }).click();
    await this.authenticate();
    const picker = this.page.getByRole("dialog", { name: "Edit pool configuration", exact: true });
    await picker.getByRole("radio", { name: "Production", exact: true }).check();
    await expect(picker).toContainText("1 hashboards selected");
    await picker.getByRole("button", { name: "Assign", exact: true }).click();
    await expect(picker).toBeHidden();
  }
}
