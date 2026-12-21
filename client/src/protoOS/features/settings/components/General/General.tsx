import { motion } from "motion/react";
import { useCallback, useEffect, useState } from "react";
import SettingsRow from "../SettingsRow";
import ContainerCooling from "./ContainerCooling";
import ContainerNetwork from "./ContainerNetwork";
import ContainerRunInDefaults from "./ContainerRunInDefaults";
import MinerSystemTagEditModal from "./MinerSystemTagEditModal";
import { useSystemTag } from "@/protoOS/api";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import CheckForUpdate from "@/protoOS/features/firmwareUpdate/components/CheckForUpdate";
import ContainerHashboardFirmwareUpload from "@/protoOS/features/firmwareUpdate/components/ContainerHashboardFirmwareUpload";
import ControllerSoftwareUpdate from "@/protoOS/features/firmwareUpdate/components/ControllerSoftwareUpdate";
import {
  useAccessToken,
  useDismissedLoginModal,
  useFlowUnit,
  useIsProtoRig,
  usePausedAuthAction,
  useSetDismissedLoginModal,
  useSetFlowUnit,
  useSetPausedAuthAction,
  useSetTemperatureUnit,
  useSetTheme,
  useSystemInfo,
  useTemperatureUnit,
  useTheme,
} from "@/protoOS/store";
import { AUTH_ACTIONS } from "@/protoOS/store/types";
import { deviceDisplayName, deviceLabel } from "@/protoOS/utils/deviceDisplay";
import ProtoRigImage from "@/shared/assets/images/ProtoRig.png";
import Button, { variants } from "@/shared/components/Button";
import Picture from "@/shared/components/Picture";
import SkeletonBar from "@/shared/components/SkeletonBar";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { FlowUnitsSwitcher, TemperatureUnitsSwitcher, ThemeSwitcher } from "@/shared/features/preferences";
import { convertToSentenceCase } from "@/shared/utils/stringUtils";

const General = () => {
  const [showThemeSwitcher, setShowThemeSwitcher] = useState(false);
  const [showTemperatureUnitsSwitcher, setShowTemperatureUnitsSwitcher] = useState(false);
  const [showFlowUnitsSwitcher, setShowFlowUnitsSwitcher] = useState(false);
  const [showMinerSystemTagEditModal, setShowMinerSystemTagEditModal] = useState(false);
  const theme = useTheme();
  const setTheme = useSetTheme();
  const temperatureUnit = useTemperatureUnit();
  const setTemperatureUnit = useSetTemperatureUnit();
  const flowUnit = useFlowUnit();
  const setFlowUnit = useSetFlowUnit();

  const systemInfo = useSystemInfo();
  const isContainer = systemInfo?.identity.deviceType === "container";
  const deviceType = systemInfo?.identity.deviceType ?? "rig";
  const isProtoRig = useIsProtoRig();
  const { getSystemTag, systemTag: minerTag } = useSystemTag();
  const { adapter, isFleetHosted, minerRoot } = useMinerHosting();
  // Local hashboard updates are offered only on a direct container connection. Fleet-hosted views keep Fleet's flow.
  const localHashboardFirmware = isContainer && !isFleetHosted ? adapter?.hashboardFirmware : undefined;
  // Fleet runs its own controller updates, so the local workflow is for a direct CT1 connection only.
  const localControllerUpdate = isContainer && !isFleetHosted ? adapter?.controllerUpdate : undefined;
  const deviceId = systemInfo?.identity.deviceId;

  const pausedAuthAction = usePausedAuthAction();
  const setPausedAuthAction = useSetPausedAuthAction();
  const dismissedLoginModal = useDismissedLoginModal();
  const setDismissedLoginModal = useSetDismissedLoginModal();
  const { checkAccess, hasAccess } = useAccessToken(
    !isFleetHosted && pausedAuthAction === AUTH_ACTIONS.systemTag && !dismissedLoginModal,
  );

  useEffect(() => {
    getSystemTag({});
  }, [getSystemTag]);

  const handleMinerIdClick = useCallback(() => {
    // Fleet-hosted: the server proxy authenticates to the miner, so open the
    // edit modal directly instead of gating on a client miner token.
    if (isFleetHosted) {
      setShowMinerSystemTagEditModal(true);
      return;
    }
    setPausedAuthAction(AUTH_ACTIONS.systemTag);
    checkAccess();
  }, [isFleetHosted, setPausedAuthAction, checkAccess]);

  // useAccessToken doesn't support callbacks, so we must watch hasAccess to
  // know when auth succeeds (same pattern used by PowerTarget).
  useEffect(() => {
    if (hasAccess && pausedAuthAction === AUTH_ACTIONS.systemTag) {
      setPausedAuthAction(null);
      // eslint-disable-next-line react-hooks/set-state-in-effect -- open system-tag edit modal once auth resolves (same pattern as PowerTarget)
      setShowMinerSystemTagEditModal(true);
    }
  }, [hasAccess, pausedAuthAction, setPausedAuthAction]);

  useEffect(() => {
    if (dismissedLoginModal) {
      setPausedAuthAction(null);
      setDismissedLoginModal(false);
    }
  }, [dismissedLoginModal, setDismissedLoginModal, setPausedAuthAction]);

  const handleTagSaved = useCallback(() => {
    setShowMinerSystemTagEditModal(false);
  }, []);

  const hasTag = Boolean(minerTag);

  return (
    <>
      <h2 className="mb-10 text-heading-300">General</h2>
      {!isContainer ? (
        <div
          className="mb-10 flex h-68 w-full items-center justify-center rounded-2xl bg-core-primary-5"
          data-testid="rig-product-image"
        >
          {isProtoRig ? (
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} transition={{ duration: 0.3 }}>
              <Picture image={ProtoRigImage} alt={systemInfo?.identity?.productName} />
              <div className="mt-2 text-center text-heading-100 text-text-primary-50">
                {systemInfo?.identity?.productName}
              </div>
            </motion.div>
          ) : null}
        </div>
      ) : null}
      <div className="mb-10">
        <div className="mb-2 flex items-center justify-between">
          <h3 className="text-heading-100">Details</h3>
          {hasTag && !isContainer ? (
            <Button
              text="Edit"
              variant={variants.secondary}
              size="compact"
              onClick={handleMinerIdClick}
              testId="edit-details-button"
            />
          ) : null}
        </div>
        <SettingsRow label="Model">
          {deviceDisplayName(deviceType, systemInfo?.identity.productName) || <SkeletonBar className="w-20" />}
        </SettingsRow>
        <SettingsRow
          label={`${deviceLabel(deviceType)} ID`}
          testId={!isContainer && hasTag ? "miner-id-value" : undefined}
        >
          {isContainer ? (
            systemInfo.identity.deviceId.replace(/^device:/, "")
          ) : hasTag ? (
            minerTag
          ) : (
            <Button text="Add" variant={variants.textOnly} onClick={handleMinerIdClick} testId="add-miner-id" />
          )}
        </SettingsRow>
      </div>
      {isContainer ? <ContainerNetwork /> : null}
      <div className="mb-10">
        <h3 className="mb-2 text-heading-100">Firmware</h3>
        <SettingsRow label={isContainer ? "Control server 1" : "Version"} testId="firmware-version-value">
          {systemInfo?.operatingSystem?.version ||
            (isContainer ? INACTIVE_PLACEHOLDER : <SkeletonBar className="w-20" />)}
        </SettingsRow>
        {isContainer ? (
          <>
            <SettingsRow label="Control server 2">{INACTIVE_PLACEHOLDER}</SettingsRow>
            <SettingsRow label="Last updated">{INACTIVE_PLACEHOLDER}</SettingsRow>
          </>
        ) : null}
        {localControllerUpdate && deviceId ? (
          <ControllerSoftwareUpdate key={deviceId} update={localControllerUpdate} deviceId={deviceId} />
        ) : null}
        {localHashboardFirmware && deviceId ? (
          <ContainerHashboardFirmwareUpload key={deviceId} firmware={localHashboardFirmware} deviceId={deviceId} />
        ) : null}
        {!isContainer ? (
          <div className="mt-6 flex justify-center">
            <CheckForUpdate key={minerRoot} />
          </div>
        ) : null}
      </div>
      {isContainer ? <ContainerCooling key={minerRoot} /> : null}
      {isContainer ? <ContainerRunInDefaults key={systemInfo.identity.deviceId} /> : null}
      <div className="mb-10">
        <h3 className="mb-2 text-heading-100">Preferences</h3>
        <SettingsRow label="Theme">
          <Button
            variant={variants.textOnly}
            onClick={() => setShowThemeSwitcher(true)}
            textColor="text-intent-warning-fill"
            text={convertToSentenceCase(theme)}
            testId="theme-button"
          />
        </SettingsRow>
        {showThemeSwitcher ? (
          <ThemeSwitcher onClickDone={() => setShowThemeSwitcher(false)} theme={theme} setTheme={setTheme} />
        ) : null}
        <SettingsRow label="Temperature">
          <Button
            variant={variants.textOnly}
            onClick={() => setShowTemperatureUnitsSwitcher(true)}
            textColor="text-intent-warning-fill"
            text={temperatureUnit === "C" ? "Celsius" : "Fahrenheit"}
            testId="temperature-button"
          />
        </SettingsRow>
        {showTemperatureUnitsSwitcher ? (
          <TemperatureUnitsSwitcher
            onClickDone={() => setShowTemperatureUnitsSwitcher(false)}
            temperatureUnit={temperatureUnit}
            setTemperatureUnit={setTemperatureUnit}
          />
        ) : null}
        {isContainer ? (
          <SettingsRow label="Flow">
            <Button
              variant={variants.textOnly}
              onClick={() => setShowFlowUnitsSwitcher(true)}
              textColor="text-intent-warning-fill"
              text={flowUnit === "GPM" ? "Gallons per minute" : "Liters per minute"}
              testId="flow-button"
            />
          </SettingsRow>
        ) : null}
        {showFlowUnitsSwitcher ? (
          <FlowUnitsSwitcher
            onClickDone={() => setShowFlowUnitsSwitcher(false)}
            flowUnit={flowUnit}
            setFlowUnit={setFlowUnit}
          />
        ) : null}
      </div>
      <MinerSystemTagEditModal
        open={showMinerSystemTagEditModal}
        currentTag={minerTag || ""}
        onDismiss={() => setShowMinerSystemTagEditModal(false)}
        onSaved={handleTagSaved}
      />
    </>
  );
};

export default General;
