// What RemoteView needs from noVNC around a dropped connection
// (screen-connection.mjs): the first frame of a new connection, the last
// frame of a dropped one, and a mouse button held across the drop.

// noVNC tells of no frame. Its display's flip() puts the decoded picture on
// the visible canvas (directly, or later from its render queue); the first
// such draw after the connection is the first frame. done runs once. The
// returned function stops watching.
export function onFirstFrame(client, done) {
  const display = client?._display;
  if (typeof display?.flip !== "function") return () => {};
  const own = Object.prototype.hasOwnProperty.call(display, "flip");
  const flip = display.flip;
  let watching = true;
  const stop = () => {
    if (!watching) return;
    watching = false;
    if (own) display.flip = flip;
    else delete display.flip;
  };
  display.flip = function (fromQueue, ...rest) {
    const draws = fromQueue || !(typeof this.pending === "function" && this.pending());
    const result = flip.call(this, fromQueue, ...rest);
    if (watching && draws) { stop(); done(); }
    return result;
  };
  return stop;
}

// The last frame of a dropped connection. noVNC has taken its screen out of
// the page but leaves the canvas as it was: its pixels (one per framebuffer
// pixel, so sharp on any screen density) and its displayed size. It moves into
// frame, inert: noVNC removed its listeners, and the cursor and focus are the
// frozen layer's.
export function freezeFrame(canvas, frame) {
  if (!canvas || !frame || !(canvas.width > 0 && canvas.height > 0)) return false;
  canvas.removeAttribute("tabindex");
  canvas.style.removeProperty("cursor");
  canvas.style.margin = "auto";
  releaseFrame(frame, canvas);
  frame.replaceChildren(canvas);
  return true;
}

// Paints the canvas over in one colour, so an out-of-date picture in it does
// not stand for the screen in the frozen frame (a GPU output's canvas holds
// only the picture last taken from the shell: gpu-head.mjs).
export function blankFrame(canvas, color = "#000") {
  const context = canvas?.getContext?.("2d");
  if (!context || !(canvas.width > 0 && canvas.height > 0)) return false;
  context.fillStyle = color;
  context.fillRect(0, 0, canvas.width, canvas.height);
  return true;
}

// Empties frame. A WebView keeps a canvas's pixels until the element is
// collected; noVNC left the frozen one to the page, so its pixels go here.
export function releaseFrame(frame, keep = null) {
  if (!frame) return;
  for (const canvas of frame.querySelectorAll("canvas")) {
    if (canvas === keep) continue;
    canvas.width = 0;
    canvas.height = 0;
  }
  if (!keep) frame.replaceChildren();
}

// The mouse button held on the screen, in framebuffer pixels where it was
// last seen, or null. noVNC captures the pointer while a button is down, so
// the drag is followed on the window.
export function heldPointer(container, view = window) {
  let held = null;
  const place = (event) => {
    const canvas = container.querySelector("canvas");
    const box = canvas?.getBoundingClientRect();
    if (!box?.width || !box.height || !event.buttons) { held = null; return; }
    const at = (offset, size, pixels) => Math.max(0, Math.min(pixels - 1, Math.floor(offset * pixels / size)));
    held = { x: at(event.clientX - box.left, box.width, canvas.width), y: at(event.clientY - box.top, box.height, canvas.height) };
  };
  const follow = (event) => {
    place(event);
    if (!held) stopFollowing();
  };
  const stopFollowing = () => {
    view.removeEventListener("pointermove", follow, true);
    view.removeEventListener("pointerup", follow, true);
  };
  const down = (event) => {
    place(event);
    if (!held) return;
    view.addEventListener("pointermove", follow, true);
    view.addEventListener("pointerup", follow, true);
  };
  container.addEventListener("pointerdown", down, true);
  return {
    held: () => held,
    dispose() {
      container.removeEventListener("pointerdown", down, true);
      stopFollowing();
    },
  };
}

// Releases on a new connection the buttons held when the old one dropped.
// The guest's TigerVNC keeps one button state for the whole display and does
// not release a departed viewer's buttons, so the drag would go on with the
// next movement and end wherever the pointer is then. A pointer event without
// buttons ends it where it was. With nothing held it only puts the pointer
// where it already is; while the old connection still owns the pointer the
// server ignores it.
export function releasePointer(client, held, messages) {
  if (!held || client?._rfbConnectionState !== "connected" || !client._sock || !messages?.pointerEvent) return false;
  messages.pointerEvent(client._sock, held.x, held.y, 0);
  // The next connection repeats it (rfb.js cagePointers).
  client.cageNotePointer?.(held.x, held.y);
  return true;
}
