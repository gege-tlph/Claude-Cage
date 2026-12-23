import { createContext, useContext, useLayoutEffect } from "react";
import { createPortal } from "react-dom";

// What lies over the whole page: the lock and a new recovery key, which cover
// it (account.jsx), and the approval question (host-approval-modal.jsx).
// ClientRoot keeps their place after the workbench and the SSH dialogs: an SSH
// dialog makes the workbench inert, and they must not go inert with it. While
// something covers the page, all the rest of it is inert.
export const PageLayer = createContext({ place: null, covered: false, setCovered: () => {} });

export const overPage = (content, place, key) => place ? createPortal(content, place, key) : content;

// While covers is true, what the caller draws over the page covers it.
export function useCoversPage(covers) {
  const { place, setCovered } = useContext(PageLayer);
  const covering = Boolean(covers && place);
  useLayoutEffect(() => {
    if (!covering) return undefined;
    setCovered(true);
    return () => setCovered(false);
  }, [covering, setCovered]);
}

// Menus, panels and notices are drawn at the end of the page, outside the
// workbench: they go inert here, also one that comes while the page is
// covered. The question before quitting stays: it is above the cover.
export function useInertPageEnd(covered) {
  useLayoutEffect(() => {
    if (!covered) return undefined;
    const root = document.getElementById("root"), made = new Set();
    const cover = () => {
      for (const node of document.body.children) {
        if (node === root || node.inert || node.matches(".quit-layer")) continue;
        node.inert = true;
        made.add(node);
      }
    };
    cover();
    const observer = new MutationObserver(cover);
    observer.observe(document.body, { childList: true });
    return () => {
      observer.disconnect();
      for (const node of made) node.inert = false;
    };
  }, [covered]);
}
