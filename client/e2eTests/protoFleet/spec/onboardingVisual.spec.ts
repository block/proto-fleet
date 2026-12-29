import { testConfig } from "../config/test.config";
import { test } from "../fixtures/pageFixtures";
import { OnboardingVisualHelper, VisualSnapshotHelper } from "../helpers/onboardingVisuals";
import { NavigationPage } from "../pages/navigation";

test.describe("Proto Fleet - Visual coverage @visual", () => {
  // eslint-disable-next-line playwright/no-skipped-test
  test.skip(testConfig.target === "real", "Visual snapshots are only supported against the fake E2E environment.");
  test.use({ storageState: { cookies: [], origins: [] } });

  test("Capture sign-up and empty-state visuals", async ({
    page,
    addMinersPage,
    authPage,
    commonSteps,
    energyPage,
    fleetLocationsPage,
    groupsPage,
    homePage,
    minersPage,
    racksPage,
    settingsPage,
    settingsPoolsPage,
  }, testInfo) => {
    const visuals = new OnboardingVisualHelper({
      page,
      addMinersPage,
      authPage,
      commonSteps,
      energyPage,
      fleetLocationsPage,
      groupsPage,
      homePage,
      minersPage,
      racksPage,
      settingsPage,
      settingsPoolsPage,
      snapshots: new VisualSnapshotHelper(testInfo),
    });

    await test.step("Capture the sign up form", async () => {
      await visuals.openSignUpPage();
      await visuals.captureSignUpForm();
    });

    await test.step("Sign up as a new admin", async () => {
      await visuals.signUpAsNewAdmin();
    });

    await test.step("Capture the empty-state screens", async () => {
      await visuals.captureEmptyStateScreens();
    });

    await test.step("Validate tablet, phone and desktop navigation", async () => {
      await new NavigationPage(page).validateResponsiveNavigation();
    });

    await test.step("Validate touch navigation on tablets and short landscape screens", async () => {
      await new NavigationPage(page).validateTouchNavigation();
    });

    await test.step("Validate navigation with an enlarged browser default font", async () => {
      await new NavigationPage(page).validateLargeFontNavigation();
    });

    await test.step("Capture the navigation menu", async () => {
      await visuals.captureNavigationMenu();
    });

    await test.step("Capture collapsed and expanded tablet navigation in both themes", async (step) => {
      step.skip(testInfo.project.name !== "desktop", "Tablet baselines are captured once in the desktop project.");
      await visuals.captureTabletNavigation();
    });
  });

  test("Capture find-miners and complete-setup visuals", async ({
    page,
    addMinersPage,
    authPage,
    commonSteps,
    energyPage,
    fleetLocationsPage,
    groupsPage,
    homePage,
    minersPage,
    racksPage,
    settingsPage,
    settingsPoolsPage,
  }, testInfo) => {
    const visuals = new OnboardingVisualHelper({
      page,
      addMinersPage,
      authPage,
      commonSteps,
      energyPage,
      fleetLocationsPage,
      groupsPage,
      homePage,
      minersPage,
      racksPage,
      settingsPage,
      settingsPoolsPage,
      snapshots: new VisualSnapshotHelper(testInfo),
    });

    await test.step("Log in", async () => {
      await visuals.loginAsAdmin();
    });

    await test.step("Open Get started from the Fleet miners tab and capture the whole page", async () => {
      await visuals.openFindMinersFromMinersPage();
      await visuals.captureFindMinersScreen();
    });

    await test.step("Find miners, continue with 14 miners, and capture complete setup", async () => {
      await visuals.findAndContinueWithMiners(14);
      // The six simulated Proto rigs start without a pool.
      await visuals.captureCompleteSetupModule(6);
    });
  });

  test("Capture single-miner and bulk-action visuals", async ({
    page,
    addMinersPage,
    authPage,
    commonSteps,
    energyPage,
    fleetLocationsPage,
    groupsPage,
    homePage,
    minersPage,
    racksPage,
    settingsPage,
    settingsPoolsPage,
  }, testInfo) => {
    const visuals = new OnboardingVisualHelper({
      page,
      addMinersPage,
      authPage,
      commonSteps,
      energyPage,
      fleetLocationsPage,
      groupsPage,
      homePage,
      minersPage,
      racksPage,
      settingsPage,
      settingsPoolsPage,
      snapshots: new VisualSnapshotHelper(testInfo),
    });

    await test.step("Log in", async () => {
      await visuals.loginAsAdmin();
    });

    await test.step("Open the first Proto Rig action menu and capture it", async () => {
      await visuals.openSingleProtoRigActionsMenu();
      await visuals.captureSingleMinerActionsMenu();
    });

    await test.step("Select two Proto Rig miners and capture the bulk action bar", async () => {
      await visuals.selectProtoRigMiners(2);
      await visuals.captureBulkActionBar();
    });

    await test.step("Open More or Actions and capture the detailed actions menu", async () => {
      await visuals.openBulkActionsMenu();
      await visuals.captureBulkActionsMenu();
    });
  });
});
