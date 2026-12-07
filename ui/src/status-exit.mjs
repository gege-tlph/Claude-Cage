// The network popup's 出口 value (#804): the address on one line, the place
// on the next. While hidden, the address never reaches the page, so
// screenshots, screen sharing and assistive tools all miss it; the place is
// not private and stays (user 12-08). States that reveal nothing stay as
// they are.
export function statusExitLines(status, hidden, tr) {
  if (status?.network_error) return [tr("出口待确认")];
  const ip = status?.safety?.exit_ip || status?.location?.ip;
  if (!status?.location && !ip) return [tr("指定代理出口")];
  const place = [status.location?.country, status.location?.city].filter(Boolean).join(" · ");
  return [hidden ? tr("IP 已隐藏") : ip, place].filter(Boolean);
}

