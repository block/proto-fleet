import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import clsx from "clsx";
import { deviceGroupLabel, entityNoun, foundSummary } from "./foundMinersLabels";
import type { DiscoveryDevice } from "./types";
import { AuthenticationMethod } from "@/protoFleet/api/generated/capabilities/v1/capabilities_pb";
import { DeviceClass } from "@/protoFleet/api/generated/common/v1/common_pb";
import { Fleet, LogoAlt } from "@/shared/assets/icons";
import Divider from "@/shared/components/Divider";
import Header from "@/shared/components/Header";
import Row from "@/shared/components/Row";
import { countLabel } from "@/shared/utils/countLabel";

type FoundMinersProps = {
  miners: DiscoveryDevice[];
  deselectedMiners: string[];
  existingCount?: number;
  storedOn?: string;
  selectable?: boolean;
  /** Whether a network scan is actively in progress (controls title text). */
  isScanning?: boolean;
  /** Whether to show skeleton loading rows (may outlast isScanning due to min display time). */
  showSkeleton?: boolean;
  className?: string;
};

type MinersByModel = {
  [key: string]: MinersByModelItem;
};

type MinersByModelItem = {
  model: string;
  deviceClass: DeviceClass;
  manufacturer: string;
  supportedAuthenticationMethods: AuthenticationMethod[];
  miners: DiscoveryDevice[];
};

function isProtoRig(manufacturer: string): boolean {
  return manufacturer === "Proto";
}

function supportsAutoAuth(manufacturer: string, supportedMethods: AuthenticationMethod[]): boolean {
  return isProtoRig(manufacturer) && supportedMethods.includes(AuthenticationMethod.BASIC);
}

const SKELETON_INDICES = [0, 1, 2];

const SkeletonMinerRows = () => (
  <>
    {SKELETON_INDICES.map((index) => (
      <div key={index} className="flex items-center justify-between py-3" data-testid="skeleton-row">
        <div className="flex items-center gap-4">
          <div className="size-5 animate-pulse rounded-full bg-core-primary-20" />
          <div className="flex flex-col gap-3">
            <div className="h-3 w-24 animate-pulse rounded-sm bg-core-primary-20" />
            <div className="h-3 w-60 animate-pulse rounded-sm bg-core-primary-20" />
          </div>
        </div>
        <div className="h-3 w-12 animate-pulse rounded-sm bg-core-primary-20" />
      </div>
    ))}
  </>
);

const CollapsibleSkeleton = ({ visible, showDivider }: { visible: boolean; showDivider: boolean }) => {
  const contentRef = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState<number | undefined>(undefined);

  useEffect(() => {
    if (visible && contentRef.current) {
      setHeight(contentRef.current.scrollHeight);
    }
  }, [visible, showDivider]);

  return (
    <div
      className="overflow-hidden transition-[max-height,opacity] duration-300 ease-in-out"
      style={{ maxHeight: visible ? height : 0, opacity: visible ? 1 : 0 }}
    >
      <div ref={contentRef}>
        <SkeletonMinerRows />
        {showDivider ? <Divider /> : null}
      </div>
    </div>
  );
};

const FoundMiners = ({
  miners,
  deselectedMiners,
  isScanning,
  showSkeleton,
  className,
  existingCount = 0,
  storedOn,
  selectable = true,
}: FoundMinersProps) => {
  const deselectedMinerIds = useMemo(() => new Set(deselectedMiners), [deselectedMiners]);
  const skeletonVisible = showSkeleton ?? !!isScanning;
  // Derive minersByModel directly from miners prop
  const minersByModel = useMemo(() => {
    const _minersByModel: MinersByModel = {};

    miners.forEach((miner) => {
      const minerKey = JSON.stringify([miner.manufacturer || "unknown", miner.model || "unknown", miner.deviceClass]);

      if (!_minersByModel[minerKey]) {
        const supportedMethods = miner.capabilities?.authentication?.supportedMethods || [];

        _minersByModel[minerKey] = {
          model: miner.model,
          deviceClass: miner.deviceClass,
          manufacturer: miner.manufacturer || "unknown",
          supportedAuthenticationMethods: supportedMethods,
          miners: [miner],
        };
      } else {
        _minersByModel[minerKey].miners.push(miner);
      }
    });

    return _minersByModel;
  }, [miners]);

  const modelEntries = Object.values(minersByModel).sort(
    (a, b) => Number(b.deviceClass === DeviceClass.CONTAINER) - Number(a.deviceClass === DeviceClass.CONTAINER),
  );
  const retainedCount = miners.reduce((count, device) => count + Number(!!device.retained), 0);
  const seenCount = miners.length + existingCount - retainedCount;
  const containerCount = modelEntries.reduce(
    (total, item) => total + (item.deviceClass === DeviceClass.CONTAINER ? item.miners.length : 0),
    0,
  );
  const title = () => {
    if (storedOn) return `${miners.length ? "Stored devices" : "No stored devices"} on ${storedOn}`;
    if (!miners.length && !existingCount)
      return skeletonVisible ? "Finding devices on your network" : "No devices found";
    if (!miners.length) return isScanning ? "Scanning…" : "No new devices found";
    const suffix = retainedCount || existingCount ? (selectable ? "available to add" : "for review") : undefined;
    const summary = foundSummary(containerCount, miners.length - containerCount, suffix);
    return isScanning ? `Scanning… ${summary}` : summary;
  };
  const description = () => {
    if (storedOn) return "Run discovery to check for devices on this node's network.";
    if (retainedCount) return `Seen this scan: ${seenCount}. Retained from earlier scans: ${retainedCount}.`;
    if (existingCount) return;
    if (miners.length)
      return selectable ? "Choose the devices to add to Fleet. All devices are selected by default." : undefined;
    if (!skeletonVisible)
      return "Try rescanning or check that your devices are powered on and connected to the network.";
  };

  return (
    <div className={clsx("mx-auto flex flex-col gap-6", className)}>
      <div className="mb-4">
        <Header inline title={title()} titleSize="text-heading-300" description={description()} />
      </div>
      {existingCount ? (
        <div className="flex items-start justify-between gap-4 text-300 phone:flex-col phone:gap-1">
          <div>
            <h3 className="text-emphasis-300">Already in Fleet</h3>
            <p className="text-text-primary-70">These devices may still need authentication. Check Miners in Fleet.</p>
          </div>
          <span className="shrink-0 text-emphasis-300">{countLabel(existingCount, "device")}</span>
        </div>
      ) : null}
      {skeletonVisible || modelEntries.length > 0 ? (
        <div className="rounded-3xl border-1 border-core-primary-5 p-6" data-testid="found-miners-list">
          {existingCount && miners.length && !miners.some((device) => device.authenticationNeeded) ? (
            <h3 className="text-emphasis-300">New to Fleet</h3>
          ) : null}
          <div>
            <CollapsibleSkeleton visible={skeletonVisible} showDivider={modelEntries.length > 0} />
            {modelEntries.map((model, index) => (
              <Fragment key={JSON.stringify([model.deviceClass, model.manufacturer, model.model])}>
                {index === 0 ||
                (modelEntries[index - 1].deviceClass === DeviceClass.CONTAINER) !==
                  (model.deviceClass === DeviceClass.CONTAINER) ? (
                  <h3 className="pt-3 text-emphasis-300">
                    {model.deviceClass === DeviceClass.CONTAINER ? "Containers" : "Miners"}
                  </h3>
                ) : null}
                <Row
                  divider={false}
                  className="flex items-center justify-between gap-3 phone:flex-wrap"
                  testId="miner-model-row"
                >
                  <div className="flex min-w-0 gap-4">
                    {isProtoRig(model.manufacturer) ? <LogoAlt width="w-[20px]" /> : <Fleet width="w-[20px]" />}
                    <div className="min-w-0 wrap-anywhere">
                      <div className="text-emphasis-300">
                        {deviceGroupLabel(model.manufacturer, model.model, model.deviceClass)}
                      </div>
                      {!selectable ||
                      (model.deviceClass === DeviceClass.CONTAINER &&
                        model.supportedAuthenticationMethods.length === 0) ? null : supportsAutoAuth(
                          model.manufacturer,
                          model.supportedAuthenticationMethods,
                        ) ? (
                        <div className="text-200 text-text-primary-70">
                          Will try the default username/password when added
                        </div>
                      ) : (
                        <div className="text-200 text-text-primary-70">You will need to log in after setup</div>
                      )}
                    </div>
                  </div>

                  <div className="shrink-0 text-emphasis-300">
                    {(() => {
                      const selectedCount = model.miners.filter(
                        (miner) => !deselectedMinerIds.has(miner.deviceIdentifier),
                      ).length;
                      return `${selectedCount} ${entityNoun(model.deviceClass, selectedCount)}`;
                    })()}
                  </div>
                </Row>
                {modelEntries.length > index + 1 ? <Divider /> : null}
              </Fragment>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
};

export default FoundMiners;
