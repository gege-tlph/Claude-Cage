import Cocoa

// Draws the App's icon, the one Windows has (packaging/windows/make-icons.py,
// plate C): the crab behind two bars on a cream plate. The plate has the size
// and corners of a Mac icon; the crab keeps its proportion to it and lies on
// the pixels of each size. Coordinates are those of the 100-unit grid of
// ui/src/cage-logo.jsx, from the top left.
//
// With "disk" after the folder it draws the icon of the disk image's volume
// instead: an installation disk with the same crab on its top
// (scripts/create-macos-dmg.sh).
let folder = CommandLine.arguments[1]
let disk = CommandLine.arguments.dropFirst(2).first == "disk"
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

// The disk, on a grid of 1024 from the top left, as the disks of other Mac
// installers stand: the top faces the viewer, a little narrower at the back,
// with the front edge under it. Back edge of the top, then its front edge.
let diskTop = [CGPoint(x: 158, y: 104), CGPoint(x: 866, y: 104), CGPoint(x: 922, y: 742), CGPoint(x: 102, y: 742)]
// The smallest size, also on the grid, of which a pixel takes 32: the bars and
// the crab keep to the pixels. It has no light: two pixels on one side only
// made the disk in a window's title look crooked.
let smallTop = [CGPoint(x: 128, y: 64), CGPoint(x: 896, y: 64), CGPoint(x: 960, y: 736), CGPoint(x: 64, y: 736)]
let smallDisk: (crab: Boxes, eyes: Boxes, bars: Boxes) =
    ([(8, 8, 16, 8), (5, 11, 3, 3), (24, 11, 3, 3), (9, 16, 2, 3), (13, 16, 2, 3), (17, 16, 2, 3), (21, 16, 2, 3)],
     [(13, 10, 2, 3), (17, 10, 2, 3)], [(10, 4, 2, 17), (20, 4, 2, 17)])

func rounded(_ points: [CGPoint], _ radii: [CGFloat]) -> CGPath {
    let path = CGMutablePath(), count = points.count
    path.move(to: CGPoint(x: (points[count - 1].x + points[0].x) / 2, y: (points[count - 1].y + points[0].y) / 2))
    for i in 0..<count { path.addArc(tangent1End: points[i], tangent2End: points[(i + 1) % count], radius: radii[i]) }
    path.closeSubpath()
    return path
}

func drawDisk(_ context: CGContext, small: Bool) {
    let top = small ? smallTop : diskTop, thickness: CGFloat = small ? 192 : 158
    // As wide as the disks of other installers; the smallest one is already.
    if !small { context.translateBy(x: 512, y: 502); context.scaleBy(x: 1.08, y: 1.08); context.translateBy(x: -512, y: -502) }
    let space = CGColorSpace(name: CGColorSpace.sRGB)!
    func fill(_ path: CGPath, _ from: NSColor, _ to: NSColor, _ start: CGFloat, _ end: CGFloat) {
        context.saveGState()
        context.addPath(path); context.clip()
        context.drawLinearGradient(CGGradient(colorsSpace: space, colors: [from.cgColor, to.cgColor] as CFArray, locations: [0, 1])!,
                                   start: CGPoint(x: 0, y: start), end: CGPoint(x: 0, y: end), options: [.drawsBeforeStartLocation, .drawsAfterEndLocation])
        context.restoreGState()
    }
    let front = top[3].y, bottom = front + thickness
    let face = rounded(top, [64, 64, 22, 22])
    // The body: it begins under the top, along whose sides it runs.
    let slope = (top[0].x - top[3].x) / (front - top[0].y) * 60
    let body = rounded([CGPoint(x: top[3].x + slope + 2, y: front - 60), CGPoint(x: top[2].x - slope - 2, y: front - 60), CGPoint(x: top[2].x, y: front),
                        CGPoint(x: top[2].x - 10, y: bottom), CGPoint(x: top[3].x + 10, y: bottom), CGPoint(x: top[3].x, y: front)], [1, 1, 20, 44, 44, 20])

    context.saveGState()
    context.setShadow(offset: CGSize(width: 0, height: -14 * context.ctm.a), blur: 30 * context.ctm.a, color: color(0, 0, 0, 0.32).cgColor)
    context.addPath(body); context.setFillColor(color(190, 190, 194).cgColor); context.fillPath()
    context.restoreGState()
    fill(body, color(226, 226, 229), color(172, 172, 177), front, bottom)
    func outline(_ path: CGPath) { context.addPath(path); context.setStrokeColor(color(0, 0, 0, 0.13).cgColor); context.setLineWidth(3); context.strokePath() }
    outline(body)
    fill(face, color(240, 235, 225), color(253, 251, 247), top[0].y, front)
    // Light on its edge, and a hairline round it.
    context.saveGState()
    context.addPath(face); context.clip()
    context.addPath(face); context.setStrokeColor(color(255, 255, 255, 0.95).cgColor); context.setLineWidth(10); context.strokePath()
    context.restoreGState()
    outline(face)

    if small {
        context.setShouldAntialias(false)
        for (boxes, ink) in [(smallDisk.crab, color(240, 112, 64)), (smallDisk.eyes, color(40, 40, 40)), (smallDisk.bars, color(28, 28, 31))] {
            context.setFillColor(ink.cgColor)
            for (x, y, width, height) in boxes { context.fill(CGRect(x: x * 32, y: y * 32, width: width * 32, height: height * 32)) }
        }
        return
    }
    // The crab and its bars stand upright: in perspective they look crooked.
    let unit: CGFloat = 6.4, middle = (top[0].y + front) / 2
    for (boxes, ink) in [(crab, color(240, 112, 64)), (eyes, color(40, 40, 40)), (bars, color(28, 28, 31))] {
        context.setFillColor(ink.cgColor)
        for (x, y, width, height) in boxes { context.fill(CGRect(x: 512 + (x - 50) * unit, y: middle + (y - 49) * unit, width: width * unit, height: height * unit)) }
    }

    // Its light.
    context.setFillColor(color(240, 112, 64).cgColor)
    context.fillEllipse(in: CGRect(x: 818, y: front + 62, width: 40, height: 40))
}

try FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true)

// Without 16x16 and 32x32 for ordinary screens: macOS 26 puts images that small
// on a grey plate, and draws those sizes from the larger ones otherwise.
for (name, size) in [("icon_16x16@2x", 32), ("icon_32x32@2x", 64), ("icon_128x128", 128), ("icon_128x128@2x", 256), ("icon_256x256", 256), ("icon_256x256@2x", 512), ("icon_512x512", 512), ("icon_512x512@2x", 1024)] {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    let side = CGFloat(size), scale = side / 1024
    if disk {
        let context = NSGraphicsContext.current!.cgContext
        context.translateBy(x: 0, y: side); context.scaleBy(x: scale, y: -scale)
        drawDisk(context, small: size == 32)
        NSGraphicsContext.restoreGraphicsState()
        try rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: folder + "/" + name + ".png"))
        continue
    }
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
