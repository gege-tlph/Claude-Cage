import React from "react";
import { useTranslation } from "./interface-language.mjs";

// sizes: the type for one, two and more digits.
export function AccountIconNumber({ number, y, sizes = [12, 10, 8] }) {
  const digits = String(number);
  return <text x="12" y={y} dominantBaseline="central" textAnchor="middle"
    fill="currentColor" stroke="none" fontFamily="var(--ui-font-family, system-ui, sans-serif)"
    fontSize={sizes[Math.min(digits.length, 3) - 1]} fontWeight="700"
    {...(digits.length > 2 ? { textLength: 13, lengthAdjust: "spacingAndGlyphs" } : {})}>{digits}</text>;
}

// Claude terminals wear Clawd, Claude Code's little crab, drawn in the line
// style of the other icons (user 12-11: friendlier than the robot). In
// conversation rows the account number takes the place of the eyes; the
// outline inherits the chrome color, the number uses the UI font.
export function AgentIcon({ accountNumber, size = 20 }) {
  const tr = useTranslation();
  const number = Number.isInteger(accountNumber) && accountNumber > 0 ? String(accountNumber) : "";
  return <svg className="agent-icon" width={size} height={size} viewBox="0 0 24 24"
    fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round"
    role="img" aria-label={number ? tr("Agent · 账号 {0}", (number)) : "Agent"}>
    <rect x="4.5" y="4" width="15" height="12.5" rx="2.4" />
    <path d="M4.5 9H2.5v3.5h2M19.5 9h2v3.5h-2M7 16.5V20M9.5 16.5V20M14.5 16.5V20M17 16.5V20" />
    {number ? <AccountIconNumber number={number} y={10.4} sizes={[10.5, 8.5, 7]} />
      : <path d="M9 8v2.5M15 8v2.5" />}
  </svg>;
}
