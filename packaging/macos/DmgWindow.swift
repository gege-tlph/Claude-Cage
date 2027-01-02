import Cocoa

// The window Finder opens for Cage's disk image: its picture, and where the
// icons lie on it. Used by scripts/create-macos-dmg.sh.
//
//   dmg-window draw PICTURE.tiff [TAG]   the picture, with a small tag such as 内部测试版
//   dmg-window arrange VOLUME            the window of the volume mounted there
//
// Finder keeps a window's look in the folder's .DS_Store. It is written here
// and not by Finder through AppleScript, which needs a desktop, a permission,
// and luck with its timing.

// In points, from the top left of the picture.
enum Layout {
    static let window = CGSize(width: 680, height: 440)
    // As of macOS 26; earlier ones have 4 points less, and show more picture.
    static let titleBar: CGFloat = 32
    static let iconSize = 128
    static let app = CGPoint(x: 180, y: 214), applications = CGPoint(x: 500, y: 214)
    static let picture = ".background/window.tiff"
    // Larger than the window, which can be made larger.
    static let canvas = CGSize(width: 1280, height: 900)
}

func color(_ red: CGFloat, _ green: CGFloat, _ blue: CGFloat) -> NSColor { NSColor(srgbRed: red / 255, green: green / 255, blue: blue / 255, alpha: 1) }
let ink = color(38, 34, 32), orange = color(240, 112, 64)

func text(_ string: String, size: CGFloat, weight: NSFont.Weight, _ fill: NSColor) -> NSAttributedString {
    NSAttributedString(string: string, attributes: [.font: NSFont.systemFont(ofSize: size, weight: weight), .foregroundColor: fill])
}
func gradient(_ stops: [(NSColor, CGFloat)]) -> CGGradient {
    CGGradient(colorsSpace: CGColorSpace(name: CGColorSpace.sRGB)!, colors: stops.map(\.0.cgColor) as CFArray, locations: stops.map(\.1))!
}

// Light and quiet, so that the two icons are what there is to see: a soft glow
// behind each in its own colour, a line drawn from one to the other, and a few
// waves of the disk's orange along the bottom.
func draw(_ tag: String?, in context: CGContext) {
    let window = Layout.window, width = Layout.canvas.width, bottom = Layout.canvas.height, middle = window.width / 2
    context.drawLinearGradient(gradient([(color(255, 254, 252), 0), (color(253, 246, 239), 1)]), start: .zero, end: CGPoint(x: 0, y: window.height), options: [.drawsAfterEndLocation])
    for (center, tint) in [(Layout.app, orange), (Layout.applications, color(88, 180, 236))] {
        let stops = (0...8).map { step -> (NSColor, CGFloat) in
            let part = CGFloat(step) / 8
            return (tint.withAlphaComponent(0.15 * pow(cos(part * .pi / 2), 2)), part)
        }
        context.drawRadialGradient(gradient(stops), startCenter: center, startRadius: 0, endCenter: center, endRadius: 190, options: [])
    }

    for (base, height, length, phase, tint, strength) in [(366, 9, 520, 0.05, color(255, 226, 207), 0.68), (388, 8, 430, 0.45, color(253, 207, 180), 0.60), (410, 7, 560, 0.80, color(246, 173, 137), 0.55)] as [(CGFloat, CGFloat, CGFloat, CGFloat, NSColor, CGFloat)] {
        let wave = CGMutablePath()
        wave.move(to: CGPoint(x: 0, y: bottom))
        for x in stride(from: CGFloat(0), through: width, by: 2) {
            wave.addLine(to: CGPoint(x: x, y: base + height * (sin((x / length + phase) * 2 * .pi) + 0.35 * sin((x / length * 1.9 + phase * 3) * 2 * .pi))))
        }
        wave.addLine(to: CGPoint(x: width, y: bottom))
        context.addPath(wave)
        context.setFillColor(tint.withAlphaComponent(strength).cgColor)
        context.fillPath()
    }

    // One stroke of a pen: out, round once, and on to the folder.
    let y = Layout.app.y
    context.setLineWidth(3); context.setLineCap(.round); context.setLineJoin(.round)
    context.setStrokeColor(color(84, 78, 75).cgColor)
    context.move(to: CGPoint(x: 270, y: y + 10))
    context.addCurve(to: CGPoint(x: 352, y: y - 14), control1: CGPoint(x: 302, y: y + 14), control2: CGPoint(x: 344, y: y + 10))
    context.addCurve(to: CGPoint(x: 332, y: y - 40), control1: CGPoint(x: 356, y: y - 28), control2: CGPoint(x: 347, y: y - 41))
    context.addCurve(to: CGPoint(x: 320, y: y - 14), control1: CGPoint(x: 318, y: y - 39), control2: CGPoint(x: 313, y: y - 27))
    context.addCurve(to: CGPoint(x: 408, y: y + 2), control1: CGPoint(x: 329, y: y + 9), control2: CGPoint(x: 372, y: y + 12))
    context.strokePath()
    context.addLines(between: [CGPoint(x: 396, y: y - 9), CGPoint(x: 410, y: y + 1.5), CGPoint(x: 399, y: y + 15)])
    context.strokePath()

    for (words, size, weight, strength, y) in [("把 Cage lite 拖到 Applications", 22, .medium, 1, 52), ("Drag Cage lite to your Applications folder", 12.5, .regular, 0.55, 85)] as [(String, CGFloat, NSFont.Weight, CGFloat, CGFloat)] {
        let line = text(words, size: size, weight: weight, ink.withAlphaComponent(strength))
        line.draw(at: NSPoint(x: (middle - line.size().width / 2).rounded(), y: y))
    }

    // The tag, in the corner at the bottom right.
    guard let tag else { return }
    let label = text(tag, size: 11, weight: .medium, color(176, 72, 32)), size = label.size()
    let plate = NSRect(x: window.width - 16 - size.width - 18, y: window.height - 16 - 22, width: size.width + 18, height: 22)
    NSColor(white: 1, alpha: 0.82).setFill()
    NSBezierPath(roundedRect: plate, xRadius: 11, yRadius: 11).fill()
    label.draw(at: NSPoint(x: plate.minX + 9, y: plate.midY - size.height / 2))
}

func picture(_ tag: String?) -> Data {
    let images = [1, 2].map { scale -> NSBitmapImageRep in
        let image = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(Layout.canvas.width) * scale, pixelsHigh: Int(Layout.canvas.height) * scale, bitsPerSample: 8,
                                     samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!.retagging(with: .sRGB)!
        image.size = Layout.canvas
        let context = NSGraphicsContext(bitmapImageRep: image)!.cgContext
        context.translateBy(x: 0, y: Layout.canvas.height)
        context.scaleBy(x: 1, y: -1)
        NSGraphicsContext.current = NSGraphicsContext(cgContext: context, flipped: true)
        draw(tag, in: context)
        NSGraphicsContext.current = nil
        return image
    }
    return NSBitmapImageRep.tiffRepresentationOfImageReps(in: images, using: .lzw, factor: 0)!
}

// The records of a .DS_Store: a name in the folder ("." for itself), what is
// said of it, and the value with its type.
struct Record {
    let name: String, key: String, value: Data
    static func number(_ name: String, _ key: String, _ value: UInt32) -> Record { Record(name: name, key: key, value: Data("long".utf8) + big(value)) }
    static func type(_ name: String, _ key: String, _ value: String) -> Record { Record(name: name, key: key, value: Data("type".utf8) + Data(value.utf8)) }
    static func blob(_ name: String, _ key: String, _ value: Data) -> Record { Record(name: name, key: key, value: Data("blob".utf8) + big(UInt32(value.count)) + value) }
    static func list(_ name: String, _ key: String, _ value: [String: Any]) -> Record {
        blob(name, key, try! PropertyListSerialization.data(fromPropertyList: value, format: .binary, options: 0))
    }
    static func position(_ name: String, _ point: CGPoint) -> Record {
        blob(name, "Iloc", big(UInt32(point.x)) + big(UInt32(point.y)) + Data([255, 255, 255, 255, 255, 255, 0, 0]))
    }
    var data: Data {
        let units = Array(name.utf16)
        return big(UInt32(units.count)) + units.reduce(into: Data()) { $0 += big($1) } + Data(key.utf8) + value
    }
}
func big<T: FixedWidthInteger>(_ value: T) -> Data { withUnsafeBytes(of: value.bigEndian) { Data($0) } }

// The file: a tree of one page, in the blocks of a buddy allocator. Offsets do
// not count the first four bytes.
func store(_ records: [Record]) -> Data {
    let sorted = records.sorted { ($0.name.lowercased(), $0.key) < ($1.name.lowercased(), $1.key) }
    let page = big(UInt32(0)) + big(UInt32(sorted.count)) + sorted.reduce(into: Data()) { $0 += $1.data }
    guard page.count <= 4096 else { fail("The window's settings do not fit in one page.") }
    // Blocks: the list of blocks at 2048, the tree's header at 32, its page at
    // 4096. An address has the size in its low five bits, as a power of two.
    var list = big(UInt32(3)) + big(UInt32(0)) + big(UInt32(2048 | 11)) + big(UInt32(32 | 5)) + big(UInt32(4096 | 12))
    list += Data(count: 253 * 4)
    list += big(UInt32(1)) + Data([4]) + Data("DSDB".utf8) + big(UInt32(1))
    // What is free, by size: one block each from 64 to 1024 and from 8192 up.
    for power in 0..<32 {
        if (6...10).contains(power) || (13...30).contains(power) { list += big(UInt32(1)) + big(UInt32(1) << power) } else { list += big(UInt32(0)) }
    }
    let header = big(UInt32(2)) + big(UInt32(0)) + big(UInt32(sorted.count)) + big(UInt32(1)) + big(UInt32(4096))
    var file = Data(count: 4 + 8192)
    func put(_ data: Data, at offset: Int) { file.replaceSubrange(offset..<offset + data.count, with: data) }
    put(big(UInt32(1)) + Data("Bud1".utf8) + big(UInt32(2048)) + big(UInt32(2048)) + big(UInt32(2048)), at: 0)
    put(header, at: 4 + 32)
    put(list, at: 4 + 2048)
    put(page, at: 4 + 4096)
    return file
}

// The picture as Finder's settings name it: an alias, by its volume and its
// place there. Swift does not import the Alias Manager, which macOS still has.
func alias(_ url: URL) -> Data {
    typealias Handle = UnsafeMutablePointer<UnsafeMutableRawPointer?>
    typealias NewAlias = @convention(c) (UnsafePointer<CChar>?, UnsafePointer<CChar>, UInt32, UnsafeMutablePointer<Handle?>, UnsafeMutablePointer<UInt8>?) -> Int32
    typealias Size = @convention(c) (Handle) -> Int
    let services = dlopen("/System/Library/Frameworks/CoreServices.framework/CoreServices", RTLD_LAZY)
    guard let create = dlsym(services, "FSNewAliasFromPath"), let size = dlsym(services, "GetAliasSize") else { fail("This macOS has no Alias Manager.") }
    var handle: Handle?, directory: UInt8 = 0
    let status = unsafeBitCast(create, to: NewAlias.self)(nil, url.path, 0, &handle, &directory)
    guard status == 0, let handle, let record = handle.pointee else { fail("Could not refer to the picture (\(status)).") }
    return Data(bytes: record, count: unsafeBitCast(size, to: Size.self)(handle))
}

func arrange(_ volume: URL) throws {
    let picture = volume.appendingPathComponent(Layout.picture)
    let names = try FileManager.default.contentsOfDirectory(atPath: volume.path).filter { !$0.hasPrefix(".") }
    guard names.sorted() == ["Applications", "Cage.app"] else { fail("The window has places for Cage.app and Applications, not for \(names.sorted()).") }
    let bounds = NSRect(x: 240, y: 160, width: Layout.window.width, height: Layout.window.height + Layout.titleBar)
    try store([
        .list(".", "bwsp", ["WindowBounds": NSStringFromRect(bounds), "ShowToolbar": false, "ShowSidebar": false, "ContainerShowSidebar": false,
                            "ShowStatusBar": false, "ShowPathbar": false, "ShowTabView": false, "PreviewPaneVisibility": false, "SidebarWidth": 0]),
        .list(".", "icvp", ["viewOptionsVersion": 1, "arrangeBy": "none", "iconSize": Double(Layout.iconSize), "textSize": 13.0, "labelOnBottom": true,
                            "showIconPreview": false, "showItemInfo": false, "gridSpacing": 100.0, "gridOffsetX": 0.0, "gridOffsetY": 0.0, "scrollPositionX": 0.0, "scrollPositionY": 0.0,
                            "backgroundType": 2, "backgroundImageAlias": alias(picture), "backgroundColorRed": 1.0, "backgroundColorGreen": 1.0, "backgroundColorBlue": 1.0]),
        .type(".", "icvl", "icnv"),
        .number(".", "vSrn", 1),
        .position("Cage.app", Layout.app),
        .position("Applications", Layout.applications),
    ]).write(to: volume.appendingPathComponent(".DS_Store"))

    // The volume has the icon in .VolumeIcon.icns (kHasCustomIcon).
    var info = [UInt8](repeating: 0, count: 32)
    _ = getxattr(volume.path, XATTR_FINDERINFO_NAME, &info, info.count, 0, 0)
    info[8] |= 0x04
    guard setxattr(volume.path, XATTR_FINDERINFO_NAME, info, info.count, 0, 0) == 0 else { fail("Could not give the volume its icon.") }
}

func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data((message + "\n").utf8))
    exit(1)
}

@main
enum DmgWindow {
    static func main() throws {
        let arguments = Array(CommandLine.arguments.dropFirst())
        switch arguments.first {
        case "draw" where [2, 3].contains(arguments.count): try picture(arguments.count == 3 ? arguments[2] : nil).write(to: URL(fileURLWithPath: arguments[1]))
        case "arrange" where arguments.count == 2: try arrange(URL(fileURLWithPath: arguments[1], isDirectory: true).resolvingSymlinksInPath())
        default: fail("Usage: dmg-window draw PICTURE.tiff [TAG] | dmg-window arrange VOLUME")
        }
    }
}
