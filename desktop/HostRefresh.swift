import Foundation

/// The refresh rate of the screen holding the window, for the page
/// (ui/src/host-refresh.mjs), as HostRefresh.cs gives it on Windows.
enum CageHostRefresh {
    static func usable(_ hz: Int) -> Int? { hz > 1 && hz <= 1000 ? hz : nil }

    // window.cageHostRefresh, then the event cage-host-refresh.
    static func script(_ hz: Int?) -> String {
        "window.cageHostRefresh = \(hz.map(String.init) ?? "null"); window.dispatchEvent(new Event('cage-host-refresh'));"
    }
}
