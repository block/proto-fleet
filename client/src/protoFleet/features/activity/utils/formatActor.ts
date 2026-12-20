import type { ActivityEntry } from "@/protoFleet/api/generated/activity/v1/activity_pb";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

const actorTypeLabels: Record<string, string> = {
  user: "User",
  system: "System",
  scheduler: "Scheduler",
  curtailment: "Curtailment",
};

// Account feeds omit actor identities, so they fall back to the actor type.
export const formatActivityActor = ({ username, actorType }: Pick<ActivityEntry, "username" | "actorType">) =>
  username ?? actorTypeLabels[actorType] ?? INACTIVE_PLACEHOLDER;
