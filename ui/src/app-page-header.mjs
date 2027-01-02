// When an application's page has its header (app-page-header.jsx) and when that
// header is the small form of the floating title bar. Pure, so it can be tested
// without React.

// How long the header takes to close up or open out: app-page-header.css waits
// as long before the title bar stands in for it.
export const CLOSED_UP = 460;

// A page opened on an application that runs starts without the header.
export const headerForm = (running) => ({ away: Boolean(running), moving: false });

// The header on its way to the other form; the form itself where it is there
// already. still: motion is reduced, so it is there at once.
export const turned = (form, away, still = false) => form.away === away ? form : { away, moving: !still };

// The page's buttons are in the header until the title bar stands in for it,
// and in the bar only then: 下载 is one list, never on the page twice.
export const headerHolds = (form) => !form.away || form.moving;

// Whether a screen (screen-connection.mjs) shows what it will: its picture, or
// that there is none. Until then the page looks as it did before 打开.
export const screenSettled = (shown) => Boolean(shown?.shown || shown?.frozen || shown?.veil === "resting");
