import { Code } from "@connectrpc/connect";

type HistoryTransport = "connect" | "rest";
type HistoryErrorKind = "request" | "missing-route" | "unimplemented";

export class PlantHistoryHttpError extends Error {
  readonly error: { code?: string | number; message?: string };

  constructor(
    readonly status: number,
    readonly transport: HistoryTransport,
    readonly kind: HistoryErrorKind,
    readonly backendMessage?: string,
    code?: string | number,
  ) {
    super(backendMessage ?? `Could not load history (status ${status}).`);
    this.error = { code, message: backendMessage };
  }
}

function parseErrorBody(text: string): { code?: unknown; message?: unknown; error?: unknown } | undefined {
  try {
    const value: unknown = JSON.parse(text);
    if (value && typeof value === "object" && !Array.isArray(value)) return value;
  } catch {
    // Some gateways return a non-JSON body with a JSON Content-Type.
  }
}

/** Called only for the two plant history methods. Read the original error body once. */
export const plantHistoryFetch =
  (transport: HistoryTransport): typeof fetch =>
  async (input, init) => {
    const response = await fetch(input, init);
    if (response.ok) return response;

    const text = (await response.text()).trim();
    const mediaType = response.headers.get("content-type")?.split(";")[0].trim().toLowerCase() ?? "";
    const isJson = mediaType === "application/json" || mediaType.endsWith("+json");
    const body = isJson ? parseErrorBody(text) : undefined;
    const code =
      typeof body?.code === "string" || (transport === "rest" && typeof body?.code === "number")
        ? body.code
        : undefined;
    const detail = [body?.message, body?.error, mediaType === "text/plain" ? text : undefined].find(
      (value): value is string => typeof value === "string" && value.trim().length > 0,
    );
    // Connect can derive Unimplemented from an HTTP 404. Only a wire code proves the RPC returned it.
    const unimplemented =
      mediaType === "application/json" &&
      (transport === "connect"
        ? (response.status === 404 || response.status === 501) && code === "unimplemented"
        : response.status === 501 && (code === Code.Unimplemented || code === "unimplemented"));
    const missingRoute = response.status === 404 && mediaType === "text/plain" && text === "404 page not found";
    throw new PlantHistoryHttpError(
      response.status,
      transport,
      unimplemented ? "unimplemented" : missingRoute ? "missing-route" : "request",
      detail?.trim(),
      code,
    );
  };
