export const isoToEpochSeconds = (isoString: string): number => Math.floor(new Date(isoString).getTime() / 1000);

type FormatTimestampOptions = {
  includeSeconds?: boolean;
};

/**
 * Format timestamp as "M/D/YY at h:mmA" or "M/D/YY at h:mm:ssA"
 *
 * @param timestamp - Unix timestamp in seconds
 * @returns Formatted date string or empty string if no timestamp
 */
export const formatTimestamp = (timestamp?: number, options: FormatTimestampOptions = {}): string => {
  if (!timestamp) return "";

  const date = new Date(timestamp * 1000);

  const month = date.getMonth() + 1;
  const day = date.getDate();
  const year = date.getFullYear().toString().slice(-2);

  let hours = date.getHours();
  const minutes = date.getMinutes().toString().padStart(2, "0");
  const seconds = date.getSeconds().toString().padStart(2, "0");
  const ampm = hours >= 12 ? "PM" : "AM";
  hours = hours % 12 || 12;

  const secondsSegment = options.includeSeconds ? `:${seconds}` : "";
  return `${month}/${day}/${year} at ${hours}:${minutes}${secondsSegment}${ampm}`;
};

/**
 * Format timestamp in the browser locale with 2-digit month, day, and year, and
 * with seconds (en-US: "MM/DD/YY, h:mm:ss PM").
 * Used by the Activity page for a more compact display format.
 *
 * @param timestamp - Unix timestamp in seconds
 * @returns Formatted date string or empty string if no timestamp
 */
export const formatActivityTimestamp = (timestamp?: number): string => {
  if (timestamp == null || !Number.isFinite(timestamp)) return "";
  return new Date(timestamp * 1000).toLocaleString(undefined, {
    month: "2-digit",
    day: "2-digit",
    year: "2-digit",
    hour: "numeric",
    minute: "2-digit",
    second: "2-digit",
    hour12: true,
  });
};
