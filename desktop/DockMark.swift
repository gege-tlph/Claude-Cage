import Cocoa

// The App's Dock icon with the mark of the questions that wait
// (CageWaitingQuestions): an orange dot where a badge would be, as on the
// Windows taskbar. Not badgeLabel: macOS shows that one only while the App may
// send notifications with badges, and it is red. And with how far an update
// has come, as the bar macOS itself draws on an icon; on Windows that is on
// the taskbar button. Both can be there at once.
final class CageDockMark: NSView {
    // The orange of the Windows dot (packaging/windows/make-icons.py).
    static let color = NSColor(srgbRed: 1, green: 149 / 255, blue: 0, alpha: 1)
    static let filled = NSColor(srgbRed: 40 / 255, green: 140 / 255, blue: 1, alpha: 1)
    private let icon: NSImage, dot: Bool, progress: Double?

    init(icon: NSImage, dot: Bool = true, progress: Double? = nil) {
        self.icon = icon; self.dot = dot; self.progress = progress
        super.init(frame: NSRect(x: 0, y: 0, width: 128, height: 128))
    }
    required init?(coder: NSCoder) { nil }

    // What the icon shows now. For the main thread.
    private static var marked = false, part: Double?
    static func show(_ marked: Bool) { self.marked = marked; refresh() }
    // From 0 to 1; nil takes the bar away.
    static func show(progress: Double?) {
        guard progress != part else { return }
        part = progress
        refresh()
    }
    private static func refresh() {
        NSApp.dockTile.contentView = marked || part != nil ? CageDockMark(icon: NSApp.applicationIconImage, dot: marked, progress: part) : nil
        NSApp.dockTile.display()
    }

    override func draw(_ dirtyRect: NSRect) {
        icon.draw(in: bounds)
        guard let context = NSGraphicsContext.current?.cgContext else { return }
        let side = min(bounds.width, bounds.height)
        if let progress { bar(min(max(progress, 0), 1), side, context) }
        if dot { mark(side, context) }
    }
    // The dot on the corner of the icon's plate, whose margin is a tenth of the
    // side (Icon.swift), in a gap that keeps it apart from the plate.
    private func mark(_ side: CGFloat, _ context: CGContext) {
        let center = CGPoint(x: bounds.minX + side * 0.84, y: bounds.minY + side * 0.84)
        func circle(_ radius: CGFloat) -> CGRect { CGRect(x: center.x - radius, y: center.y - radius, width: 2 * radius, height: 2 * radius) }
        context.setBlendMode(.clear)
        context.fillEllipse(in: circle(side * 0.16))
        context.setBlendMode(.normal)
        context.setFillColor(Self.color.cgColor)
        context.fillEllipse(in: circle(side * 0.13))
    }
    // Low on the plate, in a white rim. Begun, it shows at least a round end.
    private func bar(_ part: Double, _ side: CGFloat, _ context: CGContext) {
        func capsule(_ rect: NSRect) -> NSBezierPath { NSBezierPath(roundedRect: rect, xRadius: rect.height / 2, yRadius: rect.height / 2) }
        let rim = NSRect(x: bounds.minX + side * 0.17, y: bounds.minY + side * 0.16, width: side * 0.66, height: side * 0.085)
        context.saveGState()
        context.setShadow(offset: CGSize(width: 0, height: -side * 0.006), blur: side * 0.03, color: CGColor(gray: 0, alpha: 0.35))
        NSColor(white: 1, alpha: 0.96).setFill(); capsule(rim).fill()
        context.restoreGState()
        var track = rim.insetBy(dx: side * 0.012, dy: side * 0.012)
        NSColor(white: 0, alpha: 0.16).setFill(); capsule(track).fill()
        track.size.width = max(track.height, track.width * part)
        Self.filled.setFill(); capsule(track).fill()
    }
}
