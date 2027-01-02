import Foundation

// The questions the page shows that wait for an answer (host-approval-modal.jsx),
// and whether the App carries a mark for them: an orange dot on its Dock icon,
// and on the menu bar icon while the window is closed. The window is never
// brought forward for one. As desktop/windows/WaitingQuestions.cs.
//  - A question that comes while the user is elsewhere puts the mark up, and so
//    does leaving the window with one open.
//  - The mark is still. It stays when the window comes to the front, where the
//    question is, and goes with the last question.
struct CageWaitingQuestions {
    private static let remembered = 64
    // The latest questions there were, so that one the page tells again, as
    // after it was loaded again, does not count as new.
    private var known: [String] = []
    private var waiting = false
    private(set) var marked = false

    // What the page says waits now. Returns whether one of them is new and the
    // user has not seen it come.
    mutating func report(_ ids: [String], inFront: Bool) -> Bool {
        let fresh = ids.filter { !known.contains($0) }
        known = (known + fresh).suffix(Self.remembered)
        waiting = !ids.isEmpty
        if !waiting { marked = false } else if !inFront { marked = true }
        return !fresh.isEmpty && !inFront
    }

    // The window is no longer the one in use.
    mutating func left(inFront: Bool) { if waiting && !inFront { marked = true } }

    // The page went, and its questions with it. The next one tells them again.
    mutating func clear() { waiting = false; marked = false }

    static func parse(_ body: [String: Any]) -> [String] {
        (body["ids"] as? [Any] ?? []).prefix(remembered).compactMap { $0 as? String }.filter { !$0.isEmpty && $0.count <= 128 }
    }
}
