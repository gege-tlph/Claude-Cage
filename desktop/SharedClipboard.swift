import Cocoa
import UniformTypeIdentifiers

enum CageSharedClipboard {
    // Spreadsheet and Office cell formats that publish a rendered picture (TIFF,
    // PNG or PDF) next to the text of the cells. Reading the picture would make
    // the spreadsheet render it, end its copy selection and replace formulas
    // with a bitmap (upstream #1566).
    private static let spreadsheetTypes: Set<String> = [
        "com.microsoft.Excel-Biff-12",
        "com.microsoft.Excel-Biff-8",
        "com.microsoft.Excel-Biff-5",
        "com.microsoft.XML-Spreadsheet",
        "Biff12",
        "Biff8",
        "Biff5",
        "XML Spreadsheet",
        "org.oasis-open.opendocument.spreadsheet",
    ]

    // Object descriptors of Office for Mac, for example Excel 16 cells copied
    // without RTF. With plain text the copy is text; a picture or shape without
    // plain text stays a picture.
    private static let officeObjectTypes: Set<String> = [
        "com.microsoft.Object-Descriptor",
        "com.microsoft.DataObject",
        "com.microsoft.Link-Source-Descriptor",
    ]

    static func hasSpreadsheetFormat(_ types: [NSPasteboard.PasteboardType]) -> Bool {
        types.contains { type in
            spreadsheetTypes.contains(type.rawValue)
                || UTType(type.rawValue)?.conforms(to: .delimitedText) == true
                // Numbers cells. Keynote and Pages use this type for pictures
                // and shapes too, and those have no plain text.
                || type.rawValue == "com.apple.iWork.TSPNativeData" && types.contains(.string)
        }
    }

    static func hasRichOrOfficeTextFormat(_ types: [NSPasteboard.PasteboardType]) -> Bool {
        if hasSpreadsheetFormat(types) || types.contains(.rtf) || types.contains(.rtfd) { return true }
        return types.contains(.string) && types.contains { officeObjectTypes.contains($0.rawValue) }
    }

    // The text of cells or rich text, without touching a picture next to it.
    // An empty formatted cell is text too, so that it keeps its native formats.
    static func richText(_ board: NSPasteboard) -> String? {
        guard let types = board.types, hasRichOrOfficeTextFormat(types) else { return nil }
        if let text = board.string(forType: .string), !text.isEmpty { return text }
        return hasSpreadsheetFormat(types) ? "" : nil
    }

    // Word processors and spreadsheets publish a rendered preview (PDF or a
    // bitmap) next to the text they copied. Such a copy is text: sharing the
    // preview would replace the text with a picture on both sides. nil when
    // the clipboard has a picture, or nothing to share.
    static func text(_ board: NSPasteboard) -> String? {
        if let rich = richText(board) { return rich }
        guard let types = board.types, !types.contains(where: { UTType($0.rawValue)?.conforms(to: .image) == true }),
              let text = board.string(forType: .string), !text.isEmpty else { return nil }
        return text
    }

    // changeCount alone rises when a program empties the clipboard, not when it
    // then puts its copy there: a large picture takes a tenth of a second or
    // more. Read in between, the copy would count as seen.
    static func revision(_ board: NSPasteboard) -> Int {
        board.changeCount << 8 | min(255, board.types?.count ?? 0)
    }

    static func normalizeLineEndings(_ value: String) -> String {
        value.replacingOccurrences(of: "\r\n", with: "\n")
             .replacingOccurrences(of: "\r", with: "\n")
    }

    // Write side only. A guest may echo the text of a copy with Unix line
    // endings: keep the original owner, formulas and formatting then. HTML
    // (Figma layers, a browser selection) counts here but not in richText,
    // because an image copied with HTML and its URL is read as an image.
    static func shouldPreserveHostRichText(_ board: NSPasteboard, incomingText: String) -> Bool {
        guard let existing = richText(board) ?? (board.types?.contains(.html) == true ? text(board) : nil) else { return false }
        return normalizeLineEndings(existing).utf8.elementsEqual(normalizeLineEndings(incomingText).utf8)
    }

    // nil when the clipboard has text, nothing, or no picture that can be read.
    fileprivate static func picture(_ board: NSPasteboard) -> CageClipboardPicture? {
        text(board) == nil ? CageClipboardPicture(board) : nil
    }

    // What a clipboard without a picture shares, also when that is nothing. nil
    // when it has only a picture that cannot be read: "" would empty the guest's.
    fileprivate static func textWithoutPicture(_ board: NSPasteboard) -> String? {
        if let text = board.string(forType: .string), !text.isEmpty { return text }
        return board.types?.contains { UTType($0.rawValue)?.conforms(to: .image) == true } == true && richText(board) == nil ? nil : ""
    }
    static let unreadable = "图片无法读取，请重新复制或选择图片"

    // For a paste without clipboard sharing.
    static func paste(_ board: NSPasteboard) -> (reply: [String: Any]?, error: String?) {
        guard let picture = picture(board) else {
            guard let text = textWithoutPicture(board) else { return (nil, unreadable) }
            return (["text": text], nil)
        }
        let png = picture.png()
        return (png.data.map { ["png": $0.base64EncodedString()] }, png.error)
    }
}

private struct CageClipboardPicture {
    static let tooLarge = "图片不能超过 20 MB 或 4000 万像素"
    static let byteLimit = 20 * 1024 * 1024

    private let bitmap: NSBitmapImageRep
    // The PNG on the clipboard. It is passed on without being decoded.
    private let original: Data?

    init?(png data: Data) {
        guard let clean = Self.withoutMetadata(data), let bitmap = NSBitmapImageRep(data: data),
              let source = CGImageSourceCreateWithData(data as CFData, nil) else { return nil }
        let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any]
        let orientation = properties?[kCGImagePropertyOrientation] as? Int ?? 1
        self.bitmap = bitmap
        // The orientation is metadata too, so a turned picture is encoded again.
        original = orientation == 1 ? clean : nil
    }

    init?(_ board: NSPasteboard) {
        if let data = board.data(forType: .png), let picture = Self(png: data) { self = picture; return }
        guard let image = NSImage(pasteboard: board) else { return nil }
        // AppKit chooses among several sizes, and draws a PDF.
        let only = image.representations.count == 1 ? image.representations[0] as? NSBitmapImageRep : nil
        guard let bitmap = only ?? image.tiffRepresentation.flatMap({ NSBitmapImageRep(data: $0) }) else { return nil }
        self.bitmap = bitmap
        original = nil
    }

    var fits: Bool { bitmap.pixelsWide > 0 && bitmap.pixelsHigh > 0 && bitmap.pixelsWide <= 40_000_000 / bitmap.pixelsHigh }

    // Without data, why: too large, or a file that breaks off.
    func png() -> (data: Data?, error: String?) {
        guard fits else { return (nil, Self.tooLarge) }
        if let original, original.count <= Self.byteLimit { return (original, nil) }
        guard let png = bitmap.representation(using: .png, properties: [:]) else { return (nil, CageSharedClipboard.unreadable) }
        return png.count <= Self.byteLimit ? (png, nil) : (nil, Self.tooLarge)
    }

    // Whether it shows what `png` shows. A program that writes a picture again
    // may choose another format, bit depth or resolution, store transparency
    // in another way, and drop, replace or convert the colour profile. The
    // bytes say nothing then, and converted pixels differ by rounding, so a
    // hash of either would take it for another picture.
    func shows(_ png: Data) -> Bool {
        if original == png { return true }
        guard let shared = NSBitmapImageRep(data: png), shared.pixelsWide == bitmap.pixelsWide, shared.pixelsHigh == bitmap.pixelsHigh,
              let mine = bitmap.cgImage, let theirs = shared.cgImage else { return false }
        // 8-bit pixels were rounded in their own colours and are compared there.
        let own = mine.colorSpace.flatMap { mine.bitsPerComponent <= 8 && $0.model == .rgb && $0.supportsOutput ? $0 : nil }
        let colors = own ?? CGColorSpace(name: CGColorSpace.sRGB)!
        // The colours of a palette are in its colour space: relabelled, a blue
        // icon would show the red one before it.
        let palette = mine.colorSpace?.model == .indexed
        // Nothing converts opaque 8-bit pixels, so that near colours stay apart.
        let whole = mine.bitsPerComponent == 8 && theirs.bitsPerComponent == 8
        if !palette, let relabelled = mine.colorSpace.flatMap({ theirs.copy(colorSpace: $0) }),
           Self.samePixels(mine, relabelled, in: colors, exact: whole) { return true }
        return (palette || mine.colorSpace != theirs.colorSpace) && Self.samePixels(mine, theirs, in: colors)
    }

    // At most 16 million pixels at a time: a whole picture can take 160 MB.
    // exact: opaque pixels have to be equal, others may differ by rounding.
    private static func samePixels(_ first: CGImage, _ second: CGImage, in colors: CGColorSpace, exact: Bool = false) -> Bool {
        let width = first.width, height = first.height, rows = max(1, min(height, 16_000_000 / width))
        let canvases = [first, second].compactMap { _ in
            CGContext(data: nil, width: width, height: rows, bitsPerComponent: 8, bytesPerRow: width * 4,
                      space: colors, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)
        }
        // The pointers do not keep the canvases.
        defer { withExtendedLifetime(canvases) { } }
        let pixels = canvases.compactMap { $0.data?.assumingMemoryBound(to: UInt8.self) }
        guard pixels.count == 2 else { return false }
        for canvas in canvases { canvas.setBlendMode(.copy) }
        for top in stride(from: 0, to: height, by: rows) {
            let place = CGRect(x: 0, y: rows - height + top, width: width, height: height)
            canvases[0].draw(first, in: place)
            canvases[1].draw(second, in: place)
            var difference: UInt8 = 0
            for index in 0..<width * 4 * rows {
                let a = pixels[0][index], b = pixels[1][index]
                difference = max(difference, a > b ? a - b : b - a)
            }
            if difference > 2 { return false }
            if exact && difference > 0 {
                for pixel in 0..<width * rows where pixels[0][pixel * 4 + 3] == 255 && pixels[1][pixel * 4 + 3] == 255 {
                    for index in pixel * 4..<pixel * 4 + 3 where pixels[0][index] != pixels[1][index] { return false }
                }
            }
        }
        return true
    }

    // What internal/transfermeta keeps in a PNG: the pixels and how to show
    // them, without text, dates and EXIF. nil for a file that breaks off, or one
    // that only some programs can read. The pixels are not checked.
    private static let chunks: Set<String> = [
        "IHDR", "PLTE", "IDAT", "IEND", "cHRM", "gAMA", "iCCP", "sRGB", "pHYs", "sBIT", "bKGD", "tRNS", "hIST",
        "acTL", "fcTL", "fdAT", "cICP", "mDCV", "cLLI",
    ]
    private static func withoutMetadata(_ png: Data) -> Data? {
        guard png.starts(with: [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]) else { return nil }
        var clean = png.prefix(8), start = png.startIndex + 8
        while start + 12 <= png.endIndex {
            let end = start + 12 + png[start..<start + 4].reduce(0) { $0 << 8 | Int($1) }
            let name = String(decoding: png[start + 4..<start + 8], as: UTF8.self)
            guard end <= png.endIndex else { return nil }
            if chunks.contains(name) { clean.append(png[start..<end]) }
            else if name.first?.isUppercase == true { return nil }
            if name == "IEND" { return clean }
            start = end
        }
        return nil
    }
}

// Remembers the picture that both sides last had. Clipboard managers and remote
// desktops write a copied picture again. It is not shared again then, and not
// written again when the clipboard already shows it.
final class CageClipboardSync {
    private var shared: Data?

    func forgetImage() { shared = nil }

    func read(_ board: NSPasteboard, revision: Int, initial: Bool) -> (reply: [String: Any]?, error: String?) {
        guard let picture = CageSharedClipboard.picture(board) else {
            forgetImage()
            guard let text = CageSharedClipboard.textWithoutPicture(board) else { return (nil, CageSharedClipboard.unreadable) }
            return (["revision": revision, "text": text], nil)
        }
        if let shared, picture.shows(shared) {
            if !initial { return (["revision": revision, "unchanged": true], nil) }
            // A page that asks for all of it recognizes the bytes it had.
            return (["revision": revision, "png": shared.base64EncodedString()], nil)
        }
        let png = picture.png()
        shared = png.data
        return (png.data.map { ["revision": revision, "png": $0.base64EncodedString()] }, png.error)
    }

    func write(text: String, to board: NSPasteboard) -> Bool {
        forgetImage()
        if CageSharedClipboard.shouldPreserveHostRichText(board, incomingText: text) { return true }
        board.clearContents()
        return board.setString(text, forType: .string)
    }

    func write(png data: Data, to board: NSPasteboard) -> (written: Bool, error: String?) {
        guard data.count <= CageClipboardPicture.byteLimit, CageClipboardPicture(png: data)?.fits == true else {
            return (false, "剪贴板内容格式或大小无效")
        }
        forgetImage()
        let revision = board.changeCount
        let shown = board.types?.contains(.fileURL) != true && CageSharedClipboard.picture(board)?.shows(data) == true
        // Comparing takes a moment. What is copied here meanwhile is newer.
        guard board.changeCount == revision else { return (false, nil) }
        if !shown {
            // Only the PNG, like a screenshot: the system offers it as TIFF too.
            board.clearContents()
            guard board.setData(data, forType: .png) else { return (false, nil) }
        }
        shared = data
        return (true, nil)
    }
}
