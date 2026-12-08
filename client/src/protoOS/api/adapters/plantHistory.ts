import type { PlantAlarm } from "@/protoOS/store/contract";

export type PlantHistoryRequest =
  { view: "alarms"; pageToken?: string } | { view: "faults" | "events"; before?: string };

export type PlantHistoryView = PlantHistoryRequest["view"];

export const isPlantAlarmEvent = (category?: string) => category === "alarm" || category === "component_alarm";

export interface PlantAlarmEpisode extends PlantAlarm {
  openingEventId?: string;
  startedAt?: string;
  clearedAt?: string;
  active: boolean;
  firstSeenTruncated: boolean;
}

export interface PlantTransition {
  id?: string;
  component?: string;
  name: string;
  category?: string;
  observedAt?: string;
  previous?: boolean | number | string;
  value?: boolean | number | string;
  unit?: string;
}

export type PlantHistoryPage = { episodes: PlantAlarmEpisode[]; nextPageToken?: string } | PlantEventPage;

export interface PlantEventPage {
  events: PlantTransition[];
  /** Pass this exact timestamp back as the exclusive end of the next read. */
  nextBefore?: string;
  /** The controller reached its read limit for this timestamp. */
  timestampGroupMayContinue?: boolean;
  /** The adapter could not establish whether it can read an older page. */
  eventPagingUnavailable?: boolean;
}

export const PLANT_HISTORY_PAGE_SIZE = 50;
export const PLANT_HISTORY_MAX_TIMESTAMP_GROUP_EVENTS = 1_001;
