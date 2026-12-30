/**
 * The year of a date such as "1999-03-31" or only "1999", or undefined when there is none.
 * Read from the text: `new Date` moves the first of January into the year before, west of UTC.
 */
export function yearOf(date: string | null | undefined): number | undefined {
  return parseInt(date?.slice(0, 4) ?? '', 10) || undefined;
}
