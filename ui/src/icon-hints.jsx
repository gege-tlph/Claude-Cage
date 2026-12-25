import { useEffect } from "react";
import "./icon-hints.css";

// A pointer that passes over a control does not ask for its name: it rests
// there first. Once a name shows, the next control's shows at once.
const REST_MS = 400, NEXT_MS = 300;
// The keys that move the focus. A focus the page itself moves (a page or a
// dialog that opened) shows no hint: it would cover the title under it.
const MOVES = new Set(["Tab", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End"]);

// One delegated hint covers both workbench surfaces, including controls rendered later.
export function IconHints() {
  useEffect(() => {
    const hint = document.createElement("div");
    hint.className = "icon-hint";
    hint.setAttribute("role", "tooltip");
    hint.hidden = true;
    document.body.append(hint);
    let current = null;
    let savedTitle = null;
    let temporaryLabel = false;
    let hovering = null;
    let focused = null;
    let touchTimer;
    let longPressed = null;
    // Where the last click was. What that click brought under the pointer
    // (a panel closed, a button in another's place) was not pointed at.
    let clickedAt = null;
    let restTimer;
    let hiddenAt = -Infinity;
    let movedByKey = false;
    // A control can stay under the pointer while its label changes, as when
    // the privacy mask is switched: the hint closes instead of going stale.
    const labelObserver = new MutationObserver(() => dismiss());

    function candidate(node) {
      const element = node instanceof Element ? node.closest('button, a[href], [role="button"], [role="img"][aria-label], svg[aria-label]') : null;
      if (!element || element.closest(".icon-hint")) return null;
      // The sidebar itself shows there.
      if (element.matches("[data-sidebar-peek]")) return null;
      const isImage = element.matches('[role="img"], svg');
      if (isImage && element.closest('button, a[href], [role="button"]')) return null;
      if (!isImage) {
        const clone = element.cloneNode(true);
        clone.querySelectorAll('svg, img, [aria-hidden="true"], .sr-only, .visually-hidden').forEach(child => child.remove());
        if (clone.textContent.trim()) return null;
        if (!element.querySelector('svg, img, [aria-hidden="true"]')) return null;
      }
      const label = element.getAttribute("title") || element.getAttribute("aria-label") || element.querySelector("img[alt]")?.getAttribute("alt");
      return label?.trim() ? element : null;
    }

    function hide() {
      if (current) hiddenAt = performance.now();
      labelObserver.disconnect();
      if (current && savedTitle !== null && !current.hasAttribute("title")) current.setAttribute("title", savedTitle);
      if (current && temporaryLabel && current.getAttribute("aria-label") === savedTitle) current.removeAttribute("aria-label");
      current = null;
      savedTitle = null;
      temporaryLabel = false;
      hint.hidden = true;
      hint.textContent = "";
    }
    function show(element) {
      if (!element?.isConnected) { hide(); return; }
      if (current === element) return;
      hide();
      current = element;
      savedTitle = element.getAttribute("title");
      hint.textContent = savedTitle || element.getAttribute("aria-label") || element.querySelector("img[alt]")?.getAttribute("alt");
      if (savedTitle !== null) {
        if (!element.hasAttribute("aria-label")) { element.setAttribute("aria-label", savedTitle); temporaryLabel = true; }
        element.removeAttribute("title");
      }
      labelObserver.observe(element, { attributeFilter: ["title", "aria-label"] });
      (element.closest("dialog[open]") || document.body).append(hint);
      hint.hidden = false;
      const box = element.getBoundingClientRect();
      const tip = hint.getBoundingClientRect();
      const left = Math.max(8, Math.min(window.innerWidth - tip.width - 8, box.left + (box.width - tip.width) / 2));
      const top = box.bottom + 8 + tip.height <= window.innerHeight ? box.bottom + 8 : Math.max(8, box.top - tip.height - 8);
      hint.style.left = `${left}px`;
      hint.style.top = `${top}px`;
    }
    function over(event) {
      if (event.pointerType === "touch") return;
      // A click counts whole pixels, a pointer parts of them.
      if (clickedAt && Math.abs(event.clientX - clickedAt.x) < 1 && Math.abs(event.clientY - clickedAt.y) < 1) return;
      clickedAt = null;
      const next = candidate(event.target);
      if (next && next === hovering) return;
      clearTimeout(restTimer);
      hovering = next;
      if (!next) return;
      if (current || performance.now() - hiddenAt < NEXT_MS) show(next);
      else restTimer = setTimeout(() => { if (hovering === next) show(next); }, REST_MS);
    }
    function out(event) {
      if (event.pointerType === "touch" || !hovering || hovering.contains(event.relatedTarget)) return;
      hovering = null;
      clearTimeout(restTimer);
      if (focused) show(focused); else hide();
    }
    // Only focus moved with the keyboard shows a hint, at once. A dialog
    // focusing its first control (often the close button) or a mouse click
    // would otherwise pin the hint until the pointer passes over the control.
    function focus(event) {
      if (!movedByKey || !(event.target instanceof Element) || !event.target.matches(":focus-visible")) return;
      focused = candidate(event.target);
      if (focused) show(focused);
    }
    function blur(event) { if (focused === event.target) { focused = null; if (hovering) show(hovering); else hide(); } }
    function down(event) {
      movedByKey = false;
      if (event.pointerType !== "touch") return;
      clearTimeout(touchTimer);
      longPressed = null;
      hide();
      const element = candidate(event.target);
      if (element) touchTimer = setTimeout(() => { longPressed = element; show(element); }, 500);
    }
    function up() { clearTimeout(touchTimer); }
    function move(event) { if (event.pointerType === "touch") clearTimeout(touchTimer); }
    function click(event) {
      const wasLongPress = longPressed?.contains(event.target);
      if (wasLongPress) { event.preventDefault(); event.stopImmediatePropagation(); }
      longPressed = null;
      // detail 0: a key, or a script.
      clickedAt = event.detail ? { x: event.clientX, y: event.clientY } : null;
      if (!wasLongPress) dismiss();
    }
    function contextMenu(event) { if (longPressed?.contains(event.target)) event.preventDefault(); }
    function key(event) {
      movedByKey = MOVES.has(event.key);
      if (event.key === "Escape") dismiss();
    }
    function dismiss() { clearTimeout(touchTimer); clearTimeout(restTimer); hovering = null; focused = null; hide(); hiddenAt = -Infinity; }
    function visibility() { if (document.hidden) dismiss(); }
    // Removing a React subtree need not dispatch pointerout or focusout.
    const observer = new MutationObserver(() => { if (current && !current.isConnected) dismiss(); });
    observer.observe(document.body, { childList: true, subtree: true });
    document.addEventListener("pointerover", over, true);
    document.addEventListener("pointerout", out, true);
    document.addEventListener("focusin", focus, true);
    document.addEventListener("focusout", blur, true);
    document.addEventListener("pointerdown", down, true);
    document.addEventListener("pointerup", up, true);
    document.addEventListener("pointermove", move, true);
    document.addEventListener("pointercancel", dismiss, true);
    document.addEventListener("keydown", key, true);
    document.addEventListener("click", click, true);
    document.addEventListener("contextmenu", contextMenu, true);
    document.addEventListener("scroll", dismiss, true);
    document.addEventListener("visibilitychange", visibility);
    window.addEventListener("blur", dismiss);
    window.addEventListener("resize", dismiss);
    return () => {
      observer.disconnect();
      dismiss();
      document.removeEventListener("pointerover", over, true);
      document.removeEventListener("pointerout", out, true);
      document.removeEventListener("focusin", focus, true);
      document.removeEventListener("focusout", blur, true);
      document.removeEventListener("pointerdown", down, true);
      document.removeEventListener("pointerup", up, true);
      document.removeEventListener("pointermove", move, true);
      document.removeEventListener("pointercancel", dismiss, true);
      document.removeEventListener("keydown", key, true);
      document.removeEventListener("click", click, true);
      document.removeEventListener("contextmenu", contextMenu, true);
      document.removeEventListener("scroll", dismiss, true);
      document.removeEventListener("visibilitychange", visibility);
      window.removeEventListener("blur", dismiss);
      window.removeEventListener("resize", dismiss);
      hint.remove();
    };
  }, []);
  return null;
}
