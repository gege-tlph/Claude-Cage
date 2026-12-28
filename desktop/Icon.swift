import Cocoa

// Draws the App's icon, the one Windows has (packaging/windows/make-icons.py,
// plate C): the crab behind two bars on a cream plate. The plate has the size
// and corners of a Mac icon; the crab keeps its proportion to it and lies on
// the pixels of each size. Coordinates are those of the 100-unit grid of
// ui/src/cage-logo.jsx, from the top left.
let folder = CommandLine.arguments[1]
typealias Boxes = [(CGFloat, CGFloat, CGFloat, CGFloat)]
let crab: Boxes = [(20.5, 29.5, 59.2, 37), (12.5, 47.5, 8.5, 10), (79.2, 47.5, 8.3, 10),
    (24.8, 66, 4.6, 9), (36.5, 66, 5.8, 9), (57.3, 66, 5.9, 9), (70.6, 66, 4.6, 9)]
let eyes: Boxes = [(36.5, 37.2, 5.6, 10.3), (58, 37.2, 5.6, 10.3)]
let bars: Boxes = [(29, 11, 5.8, 76), (65.2, 11, 5.8, 76)]
// The smallest size is placed by hand, in pixels, as on Windows.
let small: [Int: (crab: Boxes, eyes: Boxes, bars: Boxes)] = [
    32: ([(7, 11, 18, 8), (4, 14, 3, 3), (25, 14, 3, 3), (8, 19, 2, 4), (12, 19, 2, 4), (18, 19, 2, 4), (22, 19, 2, 4)],
         [(12, 12, 2, 3), (18, 12, 2, 3)], [(9, 4, 2, 24), (21, 4, 2, 24)]),
]
func color(_ red: CGFloat, _ green: CGFloat, _ blue: CGFloat, _ alpha: CGFloat = 1) -> NSColor {
    NSColor(srgbRed: red / 255, green: green / 255, blue: blue / 255, alpha: alpha)
}

try FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true)

// Without 16x16 and 32x32 for ordinary screens: macOS 26 puts images that small
// on a grey plate, and draws those sizes from the larger ones otherwise.
for (name, size) in [("icon_16x16@2x", 32), ("icon_32x32@2x", 64), ("icon_128x128", 128), ("icon_128x128@2x", 256), ("icon_256x256", 256), ("icon_256x256@2x", 512), ("icon_512x512", 512), ("icon_512x512@2x", 1024)] {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    let side = CGFloat(size), scale = side / 1024
    // Below 64 pixels the margin of the Mac grid would leave too few for the crab.
    let margin = size < 64 ? (side / 16).rounded() : (100 * scale).rounded()
    let plate = NSRect(x: margin, y: margin, width: side - 2 * margin, height: side - 2 * margin)
    let radius = plate.width * 185.4 / 824
    NSGradient(starting: color(240, 235, 225), ending: color(252, 250, 245))!.draw(in: NSBezierPath(roundedRect: plate, xRadius: radius, yRadius: radius), angle: 90)
    // A hairline inside the edge, so the plate holds its shape on light backgrounds.
    let line = max(1, 2 * scale)
    color(0, 0, 0, 46 / 255).setStroke()
    let edge = NSBezierPath(roundedRect: plate.insetBy(dx: line / 2, dy: line / 2), xRadius: radius - line / 2, yRadius: radius - line / 2)
    edge.lineWidth = line
    edge.stroke()

    NSGraphicsContext.current?.shouldAntialias = false
    let unit = plate.width * 0.7253 / 76
    func draw(_ boxes: Boxes, _ fill: NSColor) {
        fill.setFill()
        for (x, y, width, height) in boxes {
            if small[size] != nil { NSRect(x: x, y: side - y - height, width: width, height: height).fill(); continue }
            let left = (side / 2 + (x - 50) * unit).rounded(), right = (side / 2 + (x + width - 50) * unit).rounded()
            let top = (side / 2 + (y - 49) * unit).rounded(), bottom = (side / 2 + (y + height - 49) * unit).rounded()
            NSRect(x: left, y: side - bottom, width: right - left, height: bottom - top).fill()
        }
    }
    draw(small[size]?.crab ?? crab, color(240, 112, 64))
    draw(small[size]?.eyes ?? eyes, color(40, 40, 40))
    draw(small[size]?.bars ?? bars, color(28, 28, 31))
    NSGraphicsContext.restoreGraphicsState()
    try rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: folder + "/" + name + ".png"))
}
