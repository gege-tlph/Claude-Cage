// An inert part of the page takes no pointer and no focus: what lies under the
// lock, or behind another page. What listens on the whole page still hears
// every key there, so such a listener asks this about itself first.
export const isInert = (node) => Boolean(node?.closest?.("[inert]"));

// How far up a dialog is drawn (style.css, host-approval-modal.css): the
// approval question over any dialog, the question before quitting over all.
const level = (node) => node.closest?.(".quit-layer") ? 2 : node.closest?.(".host-approval-layer") ? 1 : 0;

// The dialogs that can be used, the one on top last. Those on one level are
// drawn in document order.
export const usableDialogs = (selector = '[role="dialog"]', doc = document) =>
  [...doc.querySelectorAll(selector)].filter((node) => !isInert(node)).sort((a, b) => level(a) - level(b));
