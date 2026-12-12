// Display formatting for times and numbers, in the trader's locale.

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const MAX_FRACTION_DIGITS = 6;

const dateTime = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" });
const dateOnly = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeZone: "UTC" });
const relative = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
const number = new Intl.NumberFormat(undefined, { maximumFractionDigits: MAX_FRACTION_DIGITS });

export const formatDateTime = (iso) => dateTime.format(new Date(iso));
// Backtest dates are calendar dates of daily candles, so they are shown in UTC.
export const formatDate = (isoDate) => dateOnly.format(new Date(isoDate));
export const formatNumber = (n) => number.format(n);

export function formatAgo(iso, now = Date.now()) {
  const diff = new Date(iso).getTime() - now;
  const abs = Math.abs(diff);
  if (abs < MINUTE) return relative.format(Math.round(diff / SECOND), "second");
  if (abs < HOUR) return relative.format(Math.round(diff / MINUTE), "minute");
  if (abs < DAY) return relative.format(Math.round(diff / HOUR), "hour");
  return relative.format(Math.round(diff / DAY), "day");
}

export function formatLatency(triggeredIso, detectedIso) {
  const ms = new Date(detectedIso) - new Date(triggeredIso);
  return ms < SECOND ? `${Math.max(0, Math.round(ms))} ms` : `${(ms / SECOND).toFixed(1)} s`;
}
