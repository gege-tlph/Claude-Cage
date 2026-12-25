import { ERRORS, ProtocolError } from "./plugin-view-host.mjs";

// mayAsk: whether a call to the plugin's tools can wait for the user's answer
// (internal/workbench host_tools.go, approvals.unasked). A plugin that stays
// inside the environment and declares nothing is never asked about.
export const mayAsk = (plugin) => plugin.kind !== "guest" || Boolean(plugin.permissions?.length);

// callQueue sends calls one at a time, in the order they were made. A browser
// opens six connections to one address at most: the window's event streams
// hold four of them, and a call one until it is answered. Two calls at once
// left none to send the user's answer with, and the question ran out of time
// with 允许一次 pressed.
//
// A call has its turn until the tool has answered, not only until the user
// has: it holds its connection as long.
export function callQueue() {
  let last = Promise.resolve();
  // wanted is asked when the turn comes: false for a page closed meanwhile,
  // whose call is then not sent.
  return (send, wanted = () => true) => {
    const turn = last.then(() => {
      if (!wanted()) throw new ProtocolError(ERRORS.unavailable, "the page was closed");
      return send();
    });
    last = turn.catch(() => {});
    return turn;
  };
}

// The one queue of the window, for all its plugin pages.
export const queueCall = callQueue();
