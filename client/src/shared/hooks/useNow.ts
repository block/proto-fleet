import { useEffect, useState } from "react";

/**
 * Returns the current time in milliseconds and renders the caller again each
 * `intervalMs`. Use it for values that depend on the current time, for example
 * the age of a reading. While `enabled` is false, the time does not change.
 */
export const useNow = (intervalMs: number, enabled = true): number => {
  const [nowMs, setNowMs] = useState(Date.now);
  useEffect(() => {
    if (!enabled) return;
    const id = setInterval(() => setNowMs(Date.now()), intervalMs);
    return () => clearInterval(id);
  }, [intervalMs, enabled]);
  return nowMs;
};
