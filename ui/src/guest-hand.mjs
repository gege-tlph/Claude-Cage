// Whether the user just did something on a screen of the environment that
// copies: pressed the copy or cut keys, or let go of a mouse button, as on a
// page's copy button, a menu's 复制 or the end of a selection
// (remote-input.js). The environment does not say who copied: what comes this
// soon after counts as theirs, and they know of it; anything else, a program
// put there by itself (shared-clipboard.mjs).
export const HAND_MS = 1500;

let last = -Infinity;
export const handOnScreen = (now = performance.now()) => { last = now; };
export const copiedByHand = (now = performance.now()) => now - last < HAND_MS;
