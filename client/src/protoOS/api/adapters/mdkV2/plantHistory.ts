import { fromJson } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { isAuthenticationError } from "../errors";
import {
  PLANT_HISTORY_MAX_TIMESTAMP_GROUP_EVENTS,
  PLANT_HISTORY_PAGE_SIZE,
  type PlantEventPage,
  type PlantHistoryPage,
  type PlantHistoryRequest,
} from "../plantHistory";
import type { AdapterRequestOptions } from "../types";
import type { MdkV2Client } from "./connectClient";
import type { V2ContainerPlantEvent } from "./generated/generatedApi";
import { toPlantAlarmEpisode, toPlantTransition } from "./normalize";
import { isAbortError } from "@/shared/utils/abort";

// Frigate requires both range bounds. Start at the earliest protobuf timestamp.
const PLANT_EVENT_RANGE_START = "0001-01-01T00:00:00Z";
const EVENT_LOOKAHEAD_LIMIT = PLANT_HISTORY_PAGE_SIZE + 1;
const NANOS_PER_SECOND = 1_000_000_000n;

const exactEventTime = ({ observedAt }: V2ContainerPlantEvent) => {
  if (typeof observedAt !== "string") return undefined;
  try {
    const { seconds, nanos } = fromJson(TimestampSchema, observedAt);
    // Check the calendar fields without applying the offset. JS can roll invalid dates forward.
    const calendarSecond = observedAt.slice(0, 19);
    if (new Date(`${calendarSecond}Z`).toISOString().slice(0, 19) !== calendarSecond) return undefined;
    return seconds * NANOS_PER_SECOND + BigInt(nanos);
  } catch {
    return undefined;
  }
};

function pageBoundary(times: (bigint | undefined)[]) {
  let boundary: number | undefined;
  // Both sides must have a known time. A row with no time could belong to either group.
  for (let split = 1; split < times.length; split++) {
    const newer = times[split - 1];
    const older = times[split];
    if (newer === undefined || older === undefined || older >= newer) continue;
    if (split > PLANT_HISTORY_PAGE_SIZE) return boundary ?? split;
    boundary = split;
  }
  return boundary;
}

const sameTime = (times: (bigint | undefined)[]) => (times[0] === times[times.length - 1] ? times[0] : undefined);

function eventPage(
  events: V2ContainerPlantEvent[],
  times: (bigint | undefined)[],
  limit: number,
): PlantEventPage | undefined {
  if (events.length <= PLANT_HISTORY_PAGE_SIZE) return { events: events.map(toPlantTransition) };
  const boundary = pageBoundary(times);
  if (boundary !== undefined) {
    return {
      events: events.slice(0, boundary).map(toPlantTransition),
      nextBefore: events[boundary - 1].observedAt,
    };
  }
  if (events.length < limit) return { events: events.map(toPlantTransition) };
  return undefined;
}

async function readPlantEvents(
  client: MdkV2Client,
  request: Extract<PlantHistoryRequest, { view: "faults" | "events" }>,
  options: AdapterRequestOptions,
): Promise<PlantEventPage> {
  const category = request.view === "faults" ? "fault" : undefined;
  const readEvents = async (limit: number, before = request.before) => {
    const range = before === undefined ? {} : { "range.start": PLANT_EVENT_RANGE_START, "range.end": before };
    const { data } = await client.telemetryServiceListContainerPlantEvents({ ...range, limit, category }, options);
    return data.events ?? [];
  };

  const initial = await readEvents(EVENT_LOOKAHEAD_LIMIT);
  const initialTimes = initial.map(exactEventTime);
  const initialPage = eventPage(initial, initialTimes, EVENT_LOOKAHEAD_LIMIT);
  if (initialPage) return initialPage;

  const expanded = await readEvents(PLANT_HISTORY_MAX_TIMESTAMP_GROUP_EVENTS);
  const expandedTimes = expanded.map(exactEventTime);
  const expandedPage = eventPage(expanded, expandedTimes, PLANT_HISTORY_MAX_TIMESTAMP_GROUP_EVENTS);
  if (expandedPage) return expandedPage;

  const events = expanded.map(toPlantTransition);
  // Equal endpoints prove the capped batch is one timestamp because the controller sends newest first.
  if (sameTime(expandedTimes) === undefined) return { events, eventPagingUnavailable: true };

  const groupTime = expanded[0].observedAt;
  try {
    const olderEvents = await readEvents(1, groupTime);
    return {
      events,
      nextBefore: olderEvents.length > 0 ? groupTime : undefined,
      timestampGroupMayContinue: true,
    };
  } catch (error) {
    const status = (error as { status?: number } | undefined)?.status;
    if (options.signal?.aborted || isAbortError(error) || isAuthenticationError(error) || status === 403) throw error;
    return { events, timestampGroupMayContinue: true, eventPagingUnavailable: true };
  }
}

export async function readPlantHistory(
  client: MdkV2Client,
  request: PlantHistoryRequest,
  options: AdapterRequestOptions,
): Promise<PlantHistoryPage> {
  if (request.view !== "alarms") return readPlantEvents(client, request, options);
  const { data } = await client.telemetryServiceListContainerPlantAlarmEpisodes(
    { limit: PLANT_HISTORY_PAGE_SIZE, pageToken: request.pageToken },
    options,
  );
  return {
    episodes: (data.episodes ?? []).map(toPlantAlarmEpisode),
    nextPageToken: data.nextPageToken || undefined,
  };
}
