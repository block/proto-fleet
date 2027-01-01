# End-to-End Tests

This directory contains end-to-end (E2E) tests for the ProtoFleet client application using Playwright.

## Overview

The E2E test suite validates critical user workflows and functionality across the ProtoFleet application, including authentication, miner management, pool configuration, and settings management.

## Getting Started

### Prerequisites

- All dependencies installed via `npm install` in the client directory
- ProtoFleet development environment and fake miners set up (usually with `just dev`)

### Quick Start

The test configuration is already set up with default values. Simply run:

```bash
just test-e2e-fleet
```

This command will:

- Install Playwright browsers automatically if needed
- Run all tests in desktop mode
- Generate an HTML report

🔒 The default credentials are `admin` and `Pass123!`

### Available Commands

**Using justfile (recommended):**

```bash
just test-e2e-fleet              # Run all tests (desktop)
just test-e2e-fleet-ui           # Run in interactive UI mode
just test-e2e-fleet-headed       # Run with visible browser
just test-e2e-fleet-wip          # Run only tests tagged @wip
```

**Using npm scripts:**

```bash
npm run test:e2e           # Run all tests (desktop)
npm run test:e2e:ui        # Run in interactive UI mode
npm run test:e2e:headed    # Run with visible browser
```

### Test Execution Strategy

- **Pull Requests**: Run only the tests with the `@smoke` tag (scope `smoke`), in 6 shards for each project
- **Nightly Builds**: Run the full Fleet suite (scope `all`), in 16 shards for each project
- **Manual Runs**: Run the full Fleet suite by default. The `run_scope` input can select `smoke`

A test without the `@smoke` tag runs only in the nightly and manual runs. The helper specs and the mocked-RPC specs below are the exception: they run in their own jobs in each scope.

In CI, non-setup spec files are distributed across the shards of each project (desktop and mobile). The `detect-specs` job sets the shard count (`SHARD_TOTAL`) from the run scope. Files are assigned round-robin by index (`index % SHARD_TOTAL`) rather than in contiguous alphabetical blocks, so heavy suites that sort next to each other are spread across different shards instead of clustering on one.

Spec files whose names start with two digits, such as `00-onboarding.spec.ts` and `01-miningPools.spec.ts`, are treated as setup specs. They are not sharded; instead they run first, in filename order, as Playwright project dependencies in every shard.

The self-contained `toastHelpers`, `rackToastHelpers`, `editPoolHelpers`, and `firmwareRolloutHelpers` specs run in the `helpers-desktop` project with empty auth state and no setup dependencies. They build their own DOM and need no Fleet backend or miners. CI runs them in a separate job and excludes them from the provisioned shards. Run them locally from this directory:

```sh
E2E_TARGET=fake npx playwright test --project=helpers-desktop
```

The `activationPoolRecovery`, `clientWorkspace`, `hostedReporting`, `poolConfigurations`, and `remoteNetworkSetup` specs mock all Fleet RPCs. They run in the `mocked-desktop` and `mocked-mobile` projects with empty auth state and no setup dependencies. They need the built client but no Fleet backend or miners. CI runs them in a separate job on each pull request and excludes them from the provisioned shards. The `desktop` and `mobile` projects do not include them. To run them locally, build and serve the client from the `client` directory:

```sh
npx vite build --mode protoFleet
npx vite preview --mode protoFleet --port 5173 --strictPort
```

Then, in a second terminal, run them from this directory:

```sh
E2E_TARGET=fake npx playwright test --project=mocked-desktop
E2E_TARGET=fake npx playwright test --project=mocked-mobile
```

`onboardingVisual.spec.ts` is excluded from the default `desktop` and `mobile` projects. It runs only in the dedicated visual-only CI job and in the Linux snapshot refresh flow below, both of which opt into `PROTOFLEET_VISUAL_ONLY=1` so the spec always sees a fresh backend instead of the normal setup-project state.

**Using Playwright directly:**

```bash
cd e2eTests/protoFleet
npx playwright test --project=desktop    # Desktop viewport (1600x900)
npx playwright test --project=mobile     # Mobile viewport (393x852)
npx playwright test --headed             # See browser
npx playwright test --debug              # Debug mode
npx playwright test --ui                 # Interactive UI
npx playwright test spec/auth.spec.ts    # Run specific file
PW_UI_NO_DEPS=1 npx playwright test --ui --project=desktop  # Skip setup project deps for targeted reruns
```

### Viewing Test Reports

After running tests, view the HTML report:

```bash
npx playwright show-report
```

The report includes:

- Test results and execution times
- Screenshots (captured on failure)
- Videos (retained on failure)
- Traces (captured on first retry)

### Refreshing Visual Snapshots From macOS

If CI verifies visual snapshots on Linux, the safest way to refresh them from macOS is to generate them in a Linux
Playwright container instead of natively on macOS.

Only refresh visual baselines when you have intentionally changed the UI and have already reviewed the diffs or
screenshots closely enough to know the existing expected images are outdated.

Do not run the refresh command just to make a failing visual test pass.

If an AI agent is helping with this repo, it must not run the refresh command unless the developer has explicitly
confirmed that they understand this overwrite behavior and want to replace the current expected screenshots.

From `client/`:

```bash
npm install
npm run test:e2e:visual:update:linux -- --confirm-overwrite
npm run test:e2e:visual:update:linux -- --confirm-overwrite --project=desktop
npm run test:e2e:visual:update:linux -- --confirm-overwrite --project=mobile
```

This command overwrites the checked-in expected screenshots under
`e2eTests/protoFleet/spec/onboardingVisual.spec.ts-snapshots/visual`.

Before committing or pushing, review every changed screenshot and confirm the new images reflect the intended product
change.

This script:

- builds Proto Fleet locally
- starts a local `vite preview` server on port `5173`
- starts a clean fake backend before each viewport run
- waits for `fleet-api` to report ready
- runs `spec/onboardingVisual.spec.ts` inside the official Linux Playwright image, reusing the local Playwright packages from `client/node_modules` instead of installing dependencies inside Docker
- copies the refreshed screenshots back into `e2eTests/protoFleet/spec/onboardingVisual.spec.ts-snapshots/visual`

The fake backend has its own Compose project for each worktree, with its own volume, network and API port. Thus, you can
refresh the screenshots while a development stack runs. The script removes its containers, volume, images and network
when it stops.

The Playwright container reaches the host preview through `host.docker.internal`, so this flow is intended for Docker
Desktop on macOS. If port `5173` is already in use, the script automatically falls back to the next free port in the `5173-5193` range. You can still force a specific port with `PREVIEW_PORT=5180`.
If the container ever shows a Vite page saying `Blocked request. This host ("host.docker.internal") is not allowed.`,
the preview server is rejecting the Docker hostname instead of serving Proto Fleet. This repo now allowlists that host
in `vite.config.ts`; if the error returns, verify the refresh flow is still using `vite preview` from this checkout.
The script prefers the Playwright version from `client/node_modules`; if that is unavailable, it falls back to a cached
copy from `~/.npm/_npx` and prints a warning if the version does not match `client/package.json`.

### Configuration

Default configuration is in `config/test.config.defaults.ts`. `config/test.config.ts` merges it with an optional, ignored `config/test.config.local.ts` and `E2E_TARGET`:

```typescript
export const defaultTestConfig = {
  baseUrl: "http://localhost:5173",
  users: {
    admin: {
      username: "admin",
      password: "Pass123!",
    },
  },
  testTimeout: 180000,
  actionTimeout: 30000,
};
```

### Desktop vs Mobile Testing

The test suite supports both desktop and mobile viewports, configured in `playwright.config.ts`:

- **Desktop**: 1600x900 viewport (default)
- **Mobile**: 393x852 viewport (iPhone 14/15/16 Pro resolution)

Switch between projects using the `--project` flag:

```bash
npx playwright test --project=desktop
npx playwright test --project=mobile
```

## Tech Stack

- **[Playwright](https://playwright.dev/)**: Modern end-to-end testing framework
- **TypeScript**: Type-safe test development
- **Page Object Model**: Organized, maintainable test structure

## Project Structure

```
e2eTests/protoFleet/
├── config/                    # Test configuration files
│   └── test.config.ts         # Base URL, user credentials, timeouts
├── fixtures/                  # Playwright fixtures for dependency injection
│   └── pageFixtures.ts        # Page object and helper fixtures
├── helpers/                   # Reusable test helper classes
│   ├── commonSteps.ts         # Common test workflows (login, navigation)
│   └── testDataHelper.ts      # Test data generation utilities
├── pages/                     # Page Object Model implementations
│   ├── base.ts                # Base page class with common methods
│   ├── auth.ts                # Authentication page objects
│   ├── home.ts                # Home page objects
│   ├── miners.ts              # Miners page objects
│   ├── addMiners.ts           # Add miners page objects
│   ├── editPool.ts            # Pool editor page objects
│   ├── newPoolModal.ts        # New pool modal objects
│   ├── settings.ts            # Settings page objects
│   ├── settingsSecurity.ts    # Security settings page objects
│   ├── settingsTeam.ts        # Team settings page objects
│   └── settingsPools.ts       # Pool settings page objects
├── spec/                      # Test specifications
│   ├── 00-onboarding.spec.ts  # Initial setup and onboarding tests
│   ├── 01-miningPools.spec.ts # Pool configuration tests
│   ├── auth.spec.ts           # Authentication tests
│   ├── minersActions.spec.ts  # Miner management and actions tests
│   ├── securitySettings.spec.ts # Security settings tests
│   ├── generalSettings.spec.ts # General settings tests
│   └── teamAccounts.spec.ts   # Team account management tests
├── playwright-report/         # Generated test reports (gitignored)
└── playwright.config.ts       # Playwright configuration
```

## Writing Tests

### Page Object Pattern

Tests use the Page Object Model pattern to encapsulate page interactions:

```typescript
// Example: pages/miners.ts
export class MinersPage extends BasePage {
  async clickSelectAllCheckbox() {
    await this.page.locator('[data-testid="select-all-checkbox"]').click();
  }

  async validateAmountOfMiners(expected: number) {
    const miners = this.page.locator('[data-testid="miner-row"]');
    await expect(miners).toHaveCount(expected);
  }
}
```

### Helper Classes

Common test workflows are encapsulated in helper classes:

```typescript
// Example: helpers/commonSteps.ts
export class CommonSteps {
  async loginAsAdmin() {
    await test.step("Login as admin", async () => {
      await this.authPage.inputUsername(testConfig.users.admin.username);
      await this.authPage.inputPassword(testConfig.users.admin.password);
      await this.authPage.clickLogin();
      await this.authPage.validateLoggedIn();
    });
  }

  async goToMinersPage() {
    await test.step("Navigate to miners page", async () => {
      await this.minersPage.navigateToMinersPage();
      await this.minersPage.waitForMinersTitle();
      await this.minersPage.waitForMinersListToLoad();
    });
  }
}
```

### Using Fixtures

Fixtures provide automatic dependency injection for page objects and helpers:

```typescript
import { test } from "../fixtures/pageFixtures";

test("My test", async ({ authPage, minersPage, commonSteps }) => {
  await commonSteps.loginAsAdmin();
  await commonSteps.goToMinersPage();
  await minersPage.validateMiners();
});
```

Available fixtures:

- `authPage` - Authentication page
- `homePage` - Home page
- `minersPage` - Miners page
- `addMinersPage` - Add miners page
- `settingsPage` - Settings page
- `settingsSecurityPage` - Security settings page
- `settingsTeamPage` - Team settings page
- `settingsPoolsPage` - Pool settings page
- `editPoolPage` - Pool editor page
- `newPoolModal` - New pool modal
- `commonSteps` - Common test workflows

### Test Structure Example

```typescript
test.describe("Feature Name", () => {
  test.beforeEach(async ({ page }) => {
    await page.goto("/");
  });

  test("should perform action", async ({ minersPage, commonSteps }) => {
    // Arrange
    await commonSteps.loginAsAdmin();
    await commonSteps.goToMinersPage();

    // Act
    await test.step("Perform action", async () => {
      await minersPage.performAction();
    });

    // Assert
    await test.step("Validate result", async () => {
      await minersPage.validateResult();
    });
  });
});
```

## Best Practices

### Test Organization

- Group related tests using `test.describe()`
- Use descriptive test names that explain the scenario
- Keep tests independent and idempotent
- Use `beforeEach` for common setup
- Use `test.step()` to organize test logic into readable sections
- Leverage `commonSteps` helper for frequently used workflows
- Number test files (00-, 01-) when execution order matters

### Locator Strategy

1. **Prefer data-testid attributes**: `page.locator('[data-testid="button-name"]')`
2. **Use semantic selectors**: `page.getByRole('button', { name: 'Submit' })`
3. **Avoid brittle selectors**: Don't rely on class names or DOM structure

### Assertions

- Use Playwright's built-in assertions with auto-waiting
- Validate expected states explicitly
- Include meaningful assertion messages when needed

```typescript
await expect(element).toBeVisible();
await expect(element).toHaveText("Expected text");
await expect(page).toHaveURL(/.*\/expected-path/);
```

### API Validation

- Use `page.waitForRequest()` and `page.waitForResponse()` to validate API calls
- Verify request payloads and response status codes
- Ensure critical operations complete successfully at the network level

```typescript
const responsePromise = page.waitForResponse(
  (response) => response.url().includes("/api/reboot") && response.status() === 200,
);
await minersPage.clickRebootButton();
await responsePromise;
```

### Error Handling

- Tests automatically capture screenshots and videos on failure
- Use traces for debugging complex failures
- Add explicit waits for dynamic content
- Validate both UI state and API responses for critical operations

### Code Quality

- E2E spec files already disable `playwright/expect-expect` via the shared ESLint config when page objects handle assertions
- Keep page objects focused on single pages or components
- Reuse common functionality in `BasePage`

## Troubleshooting

### Tests fail to connect to application

- Ensure the client is running on `http://localhost:5173`
- Check that the server backend is running and accessible
- Verify virtual miners are running (if testing miner functionality)

### Timeouts

- Increase the timeout in `config/test.config.local.ts`
- Check for slow network or server responses
- Verify selectors are correct and elements are rendered

### Browser issues

- Reinstall browsers: `npx playwright install --force`
- Check Playwright version compatibility
- Clear browser state between test runs

## CI/CD Integration

E2E tests run automatically in GitHub Actions:

- **Triggers**: Pull requests affecting e2e tests, daily at 6 AM UTC, manual dispatch
- **Matrix**: Tests run on both `desktop` and `mobile` projects
- **Environment**: Ubuntu with Docker, TimescaleDB, and 14 fake miners
- **Reporting**: HTML reports and GitHub annotations

See [`.github/workflows/protofleet-e2e-tests.yml`](/.github/workflows/protofleet-e2e-tests.yml) for full workflow configuration.

### CI Test Execution

The workflow:

1. Builds the ProtoFleet client (`npm run build:protoFleet`)
2. Starts TimescaleDB service
3. Builds and runs 14 fake miners via Docker Compose
4. Runs backend server
5. Executes Playwright tests with `--project=desktop` or `--project=mobile`
6. Uploads test reports and traces as artifacts

## Additional Resources

- [Playwright Documentation](https://playwright.dev/)
- [Playwright Best Practices](https://playwright.dev/docs/best-practices)
- [Page Object Model Pattern](https://playwright.dev/docs/pom)
- [Debugging Tests](https://playwright.dev/docs/debug)

## Contributing

When adding new tests:

1. Create appropriate page objects in `pages/`
2. Add fixtures if needed in `fixtures/`
3. Write descriptive test cases in `spec/`
4. Ensure tests pass locally before committing
5. Follow existing patterns and conventions
