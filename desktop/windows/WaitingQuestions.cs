using System.Text.Json;

namespace Cage.Windows;

// The questions the page shows that wait for an answer (host-approval-modal.jsx),
// and whether the window carries a mark for them: an orange dot over its
// taskbar button, or on the tray icon while it is hidden there. The window is
// never brought forward for one.
//  - A question that comes while the user is elsewhere puts the mark up, and so
//    does leaving the window with one open.
//  - The mark is still. It stays when the window comes to the front, where the
//    question is, and goes with the last question.
internal sealed class WaitingQuestions
{
    private const int Remembered = 64;
    // The latest questions there were, so that one the page tells again, as
    // after it was loaded again, does not count as new.
    private readonly List<string> known = [];
    private bool waiting;

    internal bool Marked { get; private set; }

    // What the page says waits now. Returns whether one of them is new and the
    // user has not seen it come.
    internal bool Report(IReadOnlyList<string> ids, bool inFront)
    {
        var fresh = false;
        foreach (var id in ids)
        {
            if (known.Contains(id)) continue;
            fresh = true;
            known.Add(id);
            if (known.Count > Remembered) known.RemoveAt(0);
        }
        waiting = ids.Count > 0;
        if (!waiting) Marked = false;
        else if (!inFront) Marked = true;
        return fresh && !inFront;
    }

    // The window is no longer the active one.
    internal void Left(bool inFront) { if (waiting && !inFront) Marked = true; }

    // The page went, and its questions with it. The next one tells them again.
    internal void Clear() { waiting = false; Marked = false; }

    internal static string[] Parse(JsonElement request) =>
        request.TryGetProperty("ids", out var ids) && ids.ValueKind == JsonValueKind.Array
            ? [.. ids.EnumerateArray().Take(Remembered).Where(id => id.ValueKind == JsonValueKind.String).Select(id => id.GetString()!).Where(id => id.Length is > 0 and <= 128)]
            : [];
}
