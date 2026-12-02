/** The noun for a count: `singular` for 1, and `plural` for each other count. The default plural adds "s". */
export const pluralize = (count: number, singular: string, plural = `${singular}s`): string =>
  count === 1 ? singular : plural;

/** A count with its noun, for example "1 miner" or "2 miners". The count has no thousands separator. */
export const countLabel = (count: number, singular: string, plural?: string): string =>
  `${count} ${pluralize(count, singular, plural)}`;
