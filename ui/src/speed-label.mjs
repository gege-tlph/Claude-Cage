// A rate as the status bar and its popup write it: three digits at most, so
// the widest is 「99.9 M/s」 and the popup can be narrow at one fixed width.
const UNITS = ["B/s", "K/s", "M/s", "G/s"];

export function speedLabel(value) {
  if (value == null) return "—";
  let unit = 0;
  while (unit < UNITS.length - 1 && Math.round(value) >= 1000) { value /= 1024; unit += 1; }
  return `${unit && value < 99.95 ? value.toFixed(1) : Math.round(value)} ${UNITS[unit]}`;
}
