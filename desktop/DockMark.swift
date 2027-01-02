import Cocoa

// The App's Dock icon with the mark of the questions that wait
// (CageWaitingQuestions): an orange dot where a badge would be, as on the
// Windows taskbar. Not badgeLabel: macOS shows that one only while the App may
// send notifications with badges, and it is red.
final class CageDockMark: NSView {
    // The orange of the Windows dot (packaging/windows/make-icons.py).
    static let color = NSColor(srgbRed: 1, green: 149 / 255, blue: 0, alpha: 1)
    private let icon: NSImage

    init(icon: NSImage) { self.icon = icon; super.init(frame: NSRect(x: 0, y: 0, width: 128, height: 128)) }
    required init?(coder: NSCoder) { nil }

    static func show(_ marked: Bool) {
        NSApp.dockTile.contentView = marked ? CageDockMark(icon: NSApp.applicationIconImage) : nil
        NSApp.dockTile.display()
    }

    // The dot on the corner of the icon's plate, whose margin is a tenth of the
    // side (Icon.swift), in a gap that keeps it apart from the plate.
    override func draw(_ dirtyRect: NSRect) {
        icon.draw(in: bounds)
        guard let context = NSGraphicsContext.current?.cgContext else { return }
        let side = min(bounds.width, bounds.height), center = CGPoint(x: bounds.minX + side * 0.84, y: bounds.minY + side * 0.84)
        func circle(_ radius: CGFloat) -> CGRect { CGRect(x: center.x - radius, y: center.y - radius, width: 2 * radius, height: 2 * radius) }
        context.setBlendMode(.clear)
        context.fillEllipse(in: circle(side * 0.16))
        context.setBlendMode(.normal)
        context.setFillColor(Self.color.cgColor)
        context.fillEllipse(in: circle(side * 0.13))
    }
}
