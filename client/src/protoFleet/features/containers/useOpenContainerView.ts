import type { Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";

export function containerDetailPath(container: Pick<Container, "deviceIdentifier">) {
  return `/containers/${encodeURIComponent(container.deviceIdentifier)}`;
}

export function controllerLogsPath(container: Pick<Container, "deviceIdentifier">) {
  return `${containerDetailPath(container)}/controller-logs`;
}
