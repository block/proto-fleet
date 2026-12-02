import { PlantHistoryHttpError } from "@/protoOS/api/adapters/mdkV2/plantHistoryErrors";

type HistoryMethod = "alarms" | "events";

export function plantHistoryUnavailable(method: HistoryMethod, error: unknown): Error | undefined {
  if (!(error instanceof PlantHistoryHttpError) || error.kind === "request") return;
  const name = method === "alarms" ? "Alarm history" : "Plant event history";
  const detail = error.kind === "unimplemented" ? error.backendMessage : undefined;
  const message = `${name} is unavailable on this connection.${detail ? ` ${detail}` : ""}`;
  return Object.assign(new Error(message), { cause: error });
}
