/**
 * The message of an error, for display. Reads adapter errors
 * (`{ error: { message } }`), Connect errors (`rawMessage`, which has no
 * "[code]" prefix), and plain errors. Returns `fallback` when the error has no
 * message.
 */
export const errorMessage = (error: unknown, fallback: string): string => {
  const value = error as { error?: { message?: string }; rawMessage?: string; message?: string } | null | undefined;
  return value?.error?.message || value?.rawMessage || value?.message || fallback;
};
