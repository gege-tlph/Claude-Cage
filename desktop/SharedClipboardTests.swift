import Cocoa
import UniformTypeIdentifiers

private final class LazyProbeProvider: NSObject, NSPasteboardItemDataProvider {
    let values: [NSPasteboard.PasteboardType: Data]
    var requested: [NSPasteboard.PasteboardType] = []

    init(_ values: [NSPasteboard.PasteboardType: Data]) {
        self.values = values
    }

    func pasteboard(_ pasteboard: NSPasteboard?, item: NSPasteboardItem, provideDataForType type: NSPasteboard.PasteboardType) {
        requested.append(type)
        if let data = values[type] {
            item.setData(data, forType: type)
        }
    }
}

// Another program copies something while this one reads the picture.
private final class InterruptingProvider: NSObject, NSPasteboardItemDataProvider {
    let picture: Data

    init(_ picture: Data) { self.picture = picture }

    func pasteboard(_ pasteboard: NSPasteboard?, item: NSPasteboardItem, provideDataForType type: NSPasteboard.PasteboardType) {
        item.setData(picture, forType: type)
        pasteboard?.clearContents()
        pasteboard?.setString("newer", forType: .string)
    }
}

private struct SharedClipboardTestFailure: Error, CustomStringConvertible {
    let description: String
}

@main
enum SharedClipboardTests {
    static func check(_ condition: Bool, _ message: String, line: UInt = #line) throws {
        if !condition { throw SharedClipboardTestFailure(description: "SharedClipboardTests failed at line \(line): \(message)") }
    }

    static func makeBoard() -> NSPasteboard {
        let board = NSPasteboard.withUniqueName()
        board.clearContents()
        return board
    }

    static func main() throws {
        let pngHeader = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])
        let tiffHeader = Data([0x49, 0x49, 0x2A, 0x00])
        let objDesc = NSPasteboard.PasteboardType("com.microsoft.Object-Descriptor")
        let biff12 = NSPasteboard.PasteboardType("com.microsoft.Excel-Biff-12")

        // 1. Excel-like cell copy WITHOUT public.rtf (exact #1566 scenario):
        // must return text and NEVER materialize lazy TIFF/PNG previews.
        do {
            let board = makeBoard()
            defer { board.releaseGlobally() }
            let provider = LazyProbeProvider([
                .string: Data("A\tB\r\n1\t2".utf8),
                .html: Data("<table><tr><td>A</td><td>B</td></tr></table>".utf8),
                .tiff: tiffHeader,
                .png: pngHeader,
                objDesc: Data([1, 2, 3]),
            ])
            let item = NSPasteboardItem()
            item.setDataProvider(provider, forTypes: [.string, .html, .tiff, .png, objDesc])
            try check(board.writeObjects([item]), "write Excel-like lazy item")

            try check(CageSharedClipboard.text(board) == "A\tB\r\n1\t2", "Excel cells without RTF must read as text")
            try check(!provider.requested.contains(.tiff), "Excel cells must not read lazy public.tiff")
            try check(!provider.requested.contains(.png), "Excel cells must not read lazy public.png")

            // Echoing the same text with Unix or classic Mac newlines must preserve host ownership.
            try check(CageSharedClipboard.shouldPreserveHostRichText(board, incomingText: "A\tB\n1\t2"), "preserve host Excel clipboard on LF echo")
            try check(CageSharedClipboard.shouldPreserveHostRichText(board, incomingText: "A\tB\r1\t2"), "preserve host Excel clipboard on CR echo")
            try check(!CageSharedClipboard.shouldPreserveHostRichText(board, incomingText: "different guest text"), "allow overwrite for different guest text")
        }

        // 2. Empty formatted Excel cell with Biff12 + TIFF preview must stay text ("") and never read TIFF.
        do {
            let board = makeBoard()
            defer { board.releaseGlobally() }
            let provider = LazyProbeProvider([
                .string: Data(),
                .tiff: tiffHeader,
                biff12: Data([0x01]),
            ])
            let item = NSPasteboardItem()
            item.setDataProvider(provider, forTypes: [.string, .tiff, biff12])
            try check(board.writeObjects([item]), "write empty formatted Excel cell")

            try check(CageSharedClipboard.text(board) == "", "empty formatted cell must not fall back to image")
            try check(!provider.requested.contains(.tiff), "empty formatted cell must not materialize TIFF preview")
            try check(CageSharedClipboard.shouldPreserveHostRichText(board, incomingText: ""), "preserve empty formatted cell on empty echo")
        }

        // 3. Browser "Copy Image" (PNG + HTML + plain-text URL) must remain an image (text == nil).
        do {
            let board = makeBoard()
            defer { board.releaseGlobally() }
            let item = NSPasteboardItem()
            item.setString("https://example.com/photo.png", forType: .string)
            item.setString("<img src=\"https://example.com/photo.png\">", forType: .html)
            item.setData(pngHeader, forType: .png)
            try check(board.writeObjects([item]), "write web image item")

            try check(CageSharedClipboard.text(board) == nil, "web image with HTML and URL must stay image")
        }

        // 4. Pure Office picture/shape copy (Object-Descriptor + TIFF, no plain text) must remain an image.
        do {
            let board = makeBoard()
            defer { board.releaseGlobally() }
            let item = NSPasteboardItem()
            item.setData(tiffHeader, forType: .tiff)
            item.setData(Data([1, 2, 3]), forType: objDesc)
            try check(board.writeObjects([item]), "write Office picture item")

            try check(CageSharedClipboard.text(board) == nil, "Office picture without plain text must stay image")
        }

        // 5. Plain text copy continues to read as text and is not treated as rich text.
        do {
            let board = makeBoard()
            defer { board.releaseGlobally() }
            board.setString("plain hello", forType: .string)
            try check(CageSharedClipboard.text(board) == "plain hello", "plain text reads normally")
            try check(!CageSharedClipboard.shouldPreserveHostRichText(board, incomingText: "plain hello"), "plain text is not rich text")
        }

        print("PASS: macOS shared clipboard Excel/spreadsheet, lazy-provider isolation, web image priority, and host preservation tests")
        try otherCells()
        try html()
        try rewrittenPictures()
        try differentPictures()
        try writtenPictures()
        try pictureFormats()
        try revisions()
        try limits()
        print("PASS: macOS shared clipboard cells and HTML kept, pictures recognized after a rewrite, picture formats and limits")
    }

    // Types that the spreadsheet of upstream's tests does not use.
    static func otherCells() throws {
        let native = NSPasteboard.PasteboardType("com.apple.iWork.TSPNativeData")
        let board = makeBoard()
        defer { board.releaseGlobally() }
        for type in [NSPasteboard.PasteboardType.tabularText, NSPasteboard.PasteboardType("public.comma-separated-values-text"), native] {
            let provider = LazyProbeProvider([.string: Data("A\tB".utf8), type: Data("A\tB".utf8), .png: Data([1])])
            let item = NSPasteboardItem()
            item.setDataProvider(provider, forTypes: [type, .png, .string])
            board.clearContents()
            try check(board.writeObjects([item]), "write cells with \(type.rawValue)")
            let sync = CageClipboardSync()
            try check(sync.read(board, revision: 1, initial: true).reply?["text"] as? String == "A\tB", "\(type.rawValue) next to a picture is text")
            let before = board.changeCount
            try check(sync.write(text: "A\tB", to: board) && board.changeCount == before, "an echo keeps \(type.rawValue)")
            // Also a picture from the guest is written without reading the preview.
            let written = sync.write(png: png(picture(8, 8, srgb)), to: board)
            try check(written.written && written.error == nil && board.changeCount != before, "a picture replaces cells")
            try check(!provider.requested.contains(.png), "\(type.rawValue) must not render its preview")
        }
        // Keynote pictures have the type of Numbers cells, but no text.
        board.clearContents()
        board.declareTypes([native, .png], owner: nil)
        board.setData(Data([1]), forType: native)
        board.setData(png(picture(8, 8, srgb)), forType: .png)
        try check(CageSharedClipboard.text(board) == nil, "an iWork picture without text stays a picture")
    }

    static func html() throws {
        let board = makeBoard()
        defer { board.releaseGlobally() }
        let sync = CageClipboardSync()
        func copy(_ html: String, _ text: String?, _ image: Data? = nil) {
            board.clearContents()
            let item = NSPasteboardItem()
            item.setString(html, forType: .html)
            if let text { item.setString(text, forType: .string) }
            if let image { item.setData(image, forType: .png) }
            board.writeObjects([item])
        }
        // Figma: layers as HTML, and their names as text.
        for echo in ["Title\r\nBody", "Title\nBody"] {
            copy("<span data-metadata=\"figma\">Layer</span>", "Title\r\nBody")
            try check(CageSharedClipboard.richText(board) == nil, "HTML changed the read-side rule")
            try check(sync.read(board, revision: 7, initial: false).reply?["text"] as? String == "Title\r\nBody", "HTML with text is read as text")
            let before = board.changeCount
            try check(sync.write(text: echo, to: board), "write an echo")
            try check(board.changeCount == before && board.string(forType: .html) != nil, "an echo replaced the HTML")
        }
        try check(sync.write(text: "Other text", to: board), "write new text over HTML")
        try check(board.string(forType: .string) == "Other text" && board.string(forType: .html) == nil, "new guest text did not replace the HTML")
        copy("<b>x</b>", nil)
        try check(sync.write(text: "", to: board) && board.string(forType: .html) == nil, "empty guest text did not clear HTML without text")
        // The same letters in another Unicode form are new text.
        copy("<b>\u{e9}</b>", "\u{e9}")
        try check(sync.write(text: "e\u{301}", to: board) && board.string(forType: .html) == nil, "text in another Unicode form was taken for an echo")
        // The guest got the picture, so the text of its URL is no echo.
        copy("<img src=\"https://example.com/photo.png\">", "https://example.com/photo.png", png(picture(8, 8, srgb)))
        try check(sync.read(board, revision: 7, initial: false).reply?["png"] != nil, "a web image with HTML and URL is read as an image")
        try check(sync.write(text: "https://example.com/photo.png", to: board) && board.data(forType: .png) == nil, "a copied URL did not replace the image")
        // Plain text is not kept, and new text replaces it.
        board.clearContents()
        board.setString("plain hello", forType: .string)
        try check(sync.write(text: "new text", to: board) && board.string(forType: .string) == "new text", "new guest text did not replace plain text")
    }

    static let srgb = CGColorSpace(name: CGColorSpace.sRGB)!, displayP3 = CGColorSpace(name: CGColorSpace.displayP3)!

    // Random colours, which conversions between colour spaces round the most.
    // `clear` makes them more transparent to the left.
    static func picture(_ width: Int, _ height: Int, _ space: CGColorSpace, clear: Bool = false, seed: UInt32 = 1,
                        change: (inout [UInt8]) -> Void = { _ in }) -> CGImage {
        var seed = seed, bytes = [UInt8](repeating: 255, count: width * height * 4)
        for index in bytes.indices {
            if index % 4 == 3 { if clear { bytes[index] = UInt8(255 * (index / 4 % width) / width) }; continue }
            seed = seed &* 1_664_525 &+ 1_013_904_223
            bytes[index] = UInt8(seed >> 24)
        }
        change(&bytes)
        return CGImage(width: width, height: height, bitsPerComponent: 8, bitsPerPixel: 32, bytesPerRow: width * 4, space: space,
                       bitmapInfo: CGBitmapInfo(rawValue: (clear ? CGImageAlphaInfo.last : .noneSkipLast).rawValue),
                       provider: CGDataProvider(data: Data(bytes) as CFData)!, decode: nil, shouldInterpolate: false, intent: .defaultIntent)!
    }

    static func file(_ images: [CGImage], _ type: UTType, _ options: [CFString: Any] = [:]) -> Data {
        let data = NSMutableData()
        let destination = CGImageDestinationCreateWithData(data, type.identifier as CFString, images.count, nil)!
        for image in images { CGImageDestinationAddImage(destination, image, options as CFDictionary) }
        CGImageDestinationFinalize(destination)
        return data as Data
    }

    static func png(_ image: CGImage) -> Data { file([image], .png) }

    static func redrawn(_ image: CGImage, _ space: CGColorSpace, bits: Int = 8, alpha: CGImageAlphaInfo = .premultipliedLast) -> CGImage {
        let context = CGContext(data: nil, width: image.width, height: image.height, bitsPerComponent: bits, bytesPerRow: 0,
                                space: space, bitmapInfo: alpha.rawValue)!
        context.draw(image, in: CGRect(x: 0, y: 0, width: image.width, height: image.height))
        return context.makeImage()!
    }

    static func chunks(_ png: Data) -> [String] {
        var names: [String] = [], start = 8
        while start + 12 <= png.count {
            names.append(String(decoding: png[start + 4..<start + 8], as: UTF8.self))
            start += 12 + png[start..<start + 4].reduce(0) { $0 << 8 | Int($1) }
        }
        return names
    }

    // The same samples without a colour profile, as a remote desktop leaves them.
    static func unprofiled(_ image: CGImage) -> Data {
        let png = png(image)
        var plain = png.prefix(8), start = 8
        for name in chunks(png) {
            let end = start + 12 + png[start..<start + 4].reduce(0) { $0 << 8 | Int($1) }
            if !["iCCP", "sRGB", "gAMA", "cHRM", "cICP"].contains(name) { plain.append(png[start..<end]) }
            start = end
        }
        return plain
    }

    static func rewrittenPictures() throws {
        for (name, space, clear) in [("sRGB", srgb, false), ("Display P3", displayP3, false), ("transparent sRGB", srgb, true), ("transparent P3", displayP3, true)] {
            let image = picture(320, 200, space, clear: clear), original = png(image)
            let bitmap = NSBitmapImageRep(data: original)!, decoded = bitmap.cgImage!
            let adobe = CGColorSpace(name: CGColorSpace.adobeRGB1998)!
            var rewrites: [(String, NSPasteboard.PasteboardType, Data?)] = [
                ("the same file", .png, original),
                ("NSImage as TIFF", .tiff, NSImage(data: original)!.tiffRepresentation),
                ("compressed TIFF", .tiff, bitmap.tiffRepresentation(using: .lzw, factor: 0)),
                ("encoded again as PNG", .png, bitmap.representation(using: .png, properties: [:])),
                ("premultiplied TIFF", .tiff, file([redrawn(decoded, space)], .tiff)),
                ("premultiplied BGRA", .png, png(redrawn(decoded, space, alpha: .premultipliedFirst))),
                ("converted to sRGB", .png, png(redrawn(decoded, srgb))),
                ("converted to Display P3", .tiff, file([redrawn(decoded, displayP3)], .tiff)),
                ("converted to Adobe RGB", .png, png(redrawn(decoded, adobe))),
                ("16 bits", .png, png(redrawn(decoded, space, bits: 16))),
                ("16 bits in Display P3", .tiff, file([redrawn(decoded, displayP3, bits: 16)], .tiff)),
                ("without a profile", .png, unprofiled(decoded)),
                ("with another profile", .tiff, bitmap.retagging(with: .genericRGB)?.tiffRepresentation),
                ("another resolution", .png, file([decoded], .png, [kCGImagePropertyDPIWidth: 300, kCGImagePropertyDPIHeight: 300])),
            ]
            if !clear { rewrites.append(("without transparency", .tiff, file([redrawn(decoded, space, alpha: .noneSkipLast)], .tiff))) }
            let board = makeBoard()
            defer { board.releaseGlobally() }
            for fromGuest in [true, false] {
                for (what, type, data) in rewrites {
                    let title = "\(name), \(fromGuest ? "guest" : "host"), \(what)", sync = CageClipboardSync()
                    var known = original.base64EncodedString()
                    board.clearContents()
                    if fromGuest {
                        let written = sync.write(png: original, to: board)
                        try check(written.written && written.error == nil, "\(title): write")
                        try check(board.data(forType: .png) == original, "\(title): the clipboard has the PNG of the guest")
                        try check(NSBitmapImageRep(data: board.data(forType: .tiff) ?? Data()) != nil, "\(title): the system offers it as TIFF")
                        try check(sync.read(board, revision: 3, initial: false).reply?["unchanged"] as? Bool == true, "\(title): reading it back")
                    } else {
                        board.setData(original, forType: .png)
                        known = sync.read(board, revision: 3, initial: false).reply?["png"] as? String ?? ""
                        try check(!known.isEmpty, "\(title): first read")
                    }
                    guard let data else { throw SharedClipboardTestFailure(description: "\(title): not made") }
                    board.clearContents()
                    board.setData(data, forType: type)
                    let again = sync.read(board, revision: 4, initial: false)
                    try check(again.error == nil && again.reply?["unchanged"] as? Bool == true, "\(title): shared again")
                    try check(again.reply?["revision"] as? Int == 4 && again.reply?["png"] == nil, "\(title): reply")
                    // Asked for all of it, the page gets the bytes it knows.
                    let whole = sync.read(board, revision: 5, initial: true).reply
                    try check(whole?["png"] as? String == known && whole?["unchanged"] == nil, "\(title): initial read")
                }
            }
        }
    }

    static func differentPictures() throws {
        let board = makeBoard()
        defer { board.releaseGlobally() }
        let sync = CageClipboardSync()
        func shared(_ data: Data, _ type: NSPasteboard.PasteboardType = .png) -> Bool {
            board.clearContents()
            board.setData(data, forType: type)
            return sync.read(board, revision: 1, initial: false).reply?["png"] != nil
        }
        let first = picture(200, 120, srgb)
        try check(shared(png(first)), "the first picture")
        try check(!shared(file([first], .tiff), .tiff), "the first picture again")
        // One channel of one pixel, at the start, in the middle and at the end.
        for at in [0, 200 * 60 * 4 + 1, 200 * 120 * 4 - 2] {
            let other = picture(200, 120, srgb) { $0[at] = $0[at] > 127 ? $0[at] - 4 : $0[at] + 4 }
            try check(shared(file([other], .tiff), .tiff), "a picture with another pixel at \(at)")
            try check(!shared(png(other)), "that picture again")
            try check(shared(png(first)), "the first picture after it")
        }
        try check(shared(png(picture(120, 200, srgb))), "the same pixels in another shape")
        // Black icons differ only in their transparency.
        let icons = [0, 90].map { shift in
            picture(64, 64, srgb, clear: true) { bytes in
                for index in bytes.indices { bytes[index] = index % 4 == 3 && (index / 4 % 64 + shift) % 97 < 40 ? 255 : 0 }
            }
        }
        try check(shared(png(icons[0])) && shared(png(icons[1])) && !shared(file([icons[1]], .tiff), .tiff), "black icons")
        // Two icons with one palette entry each: only the palette differs.
        func icon(_ red: UInt8, _ green: UInt8, _ blue: UInt8) -> Data {
            let palette = CGColorSpace(indexedBaseSpace: srgb, last: 0, colorTable: [red, green, blue])!
            return png(CGImage(width: 32, height: 32, bitsPerComponent: 8, bitsPerPixel: 8, bytesPerRow: 32, space: palette, bitmapInfo: [],
                               provider: CGDataProvider(data: Data(count: 32 * 32) as CFData)!, decode: nil, shouldInterpolate: false, intent: .defaultIntent)!)
        }
        try check(chunks(icon(255, 0, 0)).contains("PLTE"), "a picture with a palette")
        try check(shared(icon(255, 0, 0)) && shared(icon(0, 0, 255)) && !shared(icon(0, 0, 255)), "icons that differ in their palette")
        try check(!shared(file([NSBitmapImageRep(data: icon(0, 0, 255))!.cgImage!], .tiff), .tiff), "a palette picture as TIFF")
        // Colours next to each other, as in two swatches.
        let swatches = [UInt8(0x1E), 0x1F, 0x20].map { level in
            png(picture(64, 64, srgb) { bytes in for index in bytes.indices where index % 4 != 3 { bytes[index] = level } })
        }
        for swatch in swatches { try check(shared(swatch) && !shared(swatch), "near colours") }
        // Other content in between makes an earlier picture a new copy.
        try check(shared(png(first)), "a picture before text")
        board.clearContents()
        board.setString("text", forType: .string)
        try check(sync.read(board, revision: 1, initial: false).reply?["text"] as? String == "text", "text between pictures")
        try check(shared(png(first)), "the picture after text from this computer")
        try check(sync.write(text: "guest text", to: board) && shared(png(first)), "the picture after text from the guest")
        sync.forgetImage()
        try check(shared(png(first)), "the picture after files")
    }

    static func writtenPictures() throws {
        let board = makeBoard()
        defer { board.releaseGlobally() }
        let image = picture(200, 120, displayP3), guest = png(redrawn(NSBitmapImageRep(data: unprofiled(image))!.cgImage!, srgb)), sync = CageClipboardSync()
        // A guest program copies the picture that it got from a web page here.
        let item = NSPasteboardItem()
        item.setString("<img src=\"https://example.com/photo.png\">", forType: .html)
        item.setString("https://example.com/photo.png", forType: .string)
        item.setData(file([image], .tiff), forType: .tiff)
        board.writeObjects([item])
        try check(sync.read(board, revision: 1, initial: false).reply?["png"] != nil, "read the web image")
        var before = board.changeCount
        let echo = sync.write(png: guest, to: board)
        try check(echo.written && echo.error == nil && board.changeCount == before && board.string(forType: .html) != nil, "the picture that the clipboard shows was written again")
        try check(sync.read(board, revision: 1, initial: false).reply?["unchanged"] as? Bool == true, "the web image after its echo")
        try check(sync.read(board, revision: 1, initial: true).reply?["png"] as? String == guest.base64EncodedString(), "the page knows the echo by its bytes")
        try check(sync.write(png: png(picture(200, 120, srgb, seed: 2)), to: board).written && board.changeCount != before && board.string(forType: .html) == nil, "another picture was not written")
        // Something is copied here while the pictures are compared.
        let provider = InterruptingProvider(guest)
        let interrupted = NSPasteboardItem()
        interrupted.setDataProvider(provider, forTypes: [.png])
        board.clearContents()
        try check(board.writeObjects([interrupted]), "copy a picture that is provided late")
        let late = sync.write(png: guest, to: board)
        try check(!late.written && late.error == nil && board.string(forType: .string) == "newer", "a newer copy was taken for the picture of the guest")
        try check(sync.read(board, revision: 1, initial: false).reply?["text"] as? String == "newer", "read the newer copy")
        // A copied file is not the picture in it.
        let url = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".png")
        try guest.write(to: url)
        defer { try? FileManager.default.removeItem(at: url) }
        board.clearContents()
        try check(board.writeObjects([url as NSURL]), "copy a file")
        before = board.changeCount
        try check(sync.write(png: guest, to: board).written && board.changeCount != before && board.data(forType: .png) == guest, "a picture did not replace a copied file")
    }

    static func pictureFormats() throws {
        let board = makeBoard()
        defer { board.releaseGlobally() }
        func read(_ data: Data, _ type: NSPasteboard.PasteboardType) -> NSBitmapImageRep? {
            board.clearContents()
            board.setData(data, forType: type)
            let reply = CageClipboardSync().read(board, revision: 1, initial: false).reply, paste = CageSharedClipboard.paste(board)
            guard let encoded = reply?["png"] as? String, paste.error == nil, paste.reply?["png"] as? String == encoded, paste.reply?.count == 1 else { return nil }
            return Data(base64Encoded: encoded).flatMap { NSBitmapImageRep(data: $0) }
        }
        func size(_ bitmap: NSBitmapImageRep?) -> [Int] { bitmap.map { [$0.pixelsWide, $0.pixelsHigh] } ?? [] }
        let image = picture(60, 40, srgb)
        for type in [UTType.tiff, .jpeg, .gif, .heic] {
            try check(size(read(file([image], type), NSPasteboard.PasteboardType(type.identifier))) == [60, 40], type.identifier)
        }
        // A Retina copy has one picture in two sizes. The sharper one is shared.
        let retina = NSMutableData(), destination = CGImageDestinationCreateWithData(retina, UTType.tiff.identifier as CFString, 2, nil)!
        for (image, dpi) in [(image, 72), (picture(120, 80, srgb), 144)] {
            CGImageDestinationAddImage(destination, image, [kCGImagePropertyDPIWidth: dpi, kCGImagePropertyDPIHeight: dpi] as CFDictionary)
        }
        CGImageDestinationFinalize(destination)
        try check(size(read(retina as Data, .tiff)) == [120, 80], "Retina TIFF")
        let page = NSMutableData()
        var box = CGRect(x: 0, y: 0, width: 60, height: 40)
        let pdf = CGContext(consumer: CGDataConsumer(data: page)!, mediaBox: &box, nil)!
        pdf.beginPDFPage(nil)
        pdf.fill(CGRect(x: 0, y: 0, width: 30, height: 20))
        pdf.endPDFPage()
        pdf.closePDF()
        try check(size(read(page as Data, .pdf)) == [60, 40], "PDF")
        // A PNG passes as it is, but text, dates and places stay here.
        let details: [CFString: Any] = [
            kCGImagePropertyExifDictionary: [kCGImagePropertyExifDateTimeOriginal: "2026:12:22 10:00:00", kCGImagePropertyExifOffsetTimeOriginal: "+08:00"],
            kCGImagePropertyGPSDictionary: [kCGImagePropertyGPSLatitude: 31.2, kCGImagePropertyGPSLatitudeRef: "N"],
            kCGImagePropertyPNGDictionary: [kCGImagePropertyPNGDescription: "private"],
        ]
        let detailed = file([picture(60, 40, displayP3)], .png, details)
        try check(Set(chunks(detailed)).isSuperset(of: ["iCCP", "eXIf", "iTXt"]), "a PNG with metadata")
        board.clearContents()
        board.setData(detailed, forType: .png)
        let clean = Data(base64Encoded: CageSharedClipboard.paste(board).reply?["png"] as? String ?? "") ?? Data()
        try check(Set(chunks(clean)).isDisjoint(with: ["eXIf", "iTXt", "tEXt", "tIME"]) && chunks(clean).contains("iCCP"), "metadata of a PNG: \(chunks(clean))")
        try check(size(NSBitmapImageRep(data: clean)) == [60, 40], "a PNG without its metadata")
        // The orientation is metadata as well: a turned picture is shared upright.
        try check(size(read(file([image], .png, [kCGImagePropertyOrientation: 6]), .png)) == [40, 60], "a turned PNG")
        for text in ["", "hello"] {
            board.clearContents()
            board.setString(text, forType: .string)
            try check(CageSharedClipboard.paste(board).reply as? [String: String] == ["text": text], "paste text")
        }
        board.clearContents()
        try check(CageSharedClipboard.paste(board).reply as? [String: String] == ["text": ""], "paste nothing")
        // As text it would be "", and empty the other side's clipboard.
        for (type, data) in [(NSPasteboard.PasteboardType.png, png(image).prefix(200)), (.init(UTType.jpeg.identifier), Data("not a picture".utf8))] {
            board.clearContents()
            board.setData(data, forType: type)
            let read = CageClipboardSync().read(board, revision: 1, initial: false), paste = CageSharedClipboard.paste(board)
            try check(read.reply == nil && read.error == "图片无法读取，请重新复制或选择图片" && paste.reply == nil && paste.error == read.error, "an unreadable \(type.rawValue): \(read)")
        }
    }

    // NSImage puts its picture on the clipboard a while after emptying it.
    static func revisions() throws {
        let board = makeBoard()
        defer { board.releaseGlobally() }
        var seen: Set<Int> = [], copies: [(String, () -> Void)] = []
        let image = NSImage(data: png(picture(60, 40, srgb)))!
        copies = [("NSImage", { board.writeObjects([image]) }), ("PNG", { board.setData(png(picture(60, 40, srgb)), forType: .png) }), ("text", { board.setString("text", forType: .string) })]
        for (name, copy) in copies {
            board.clearContents()
            try check(seen.insert(CageSharedClipboard.revision(board)).inserted, "\(name): emptying the clipboard")
            copy()
            let revision = CageSharedClipboard.revision(board)
            try check(seen.insert(revision).inserted, "\(name): the copy that follows")
            _ = CageClipboardSync().read(board, revision: revision, initial: false)
            _ = board.data(forType: .tiff)
            try check(CageSharedClipboard.revision(board) == revision, "\(name): reading it is no copy")
        }
    }

    static func limits() throws {
        let board = makeBoard()
        defer { board.releaseGlobally() }
        let sync = CageClipboardSync()
        let context = CGContext(data: nil, width: 8000, height: 5001, bitsPerComponent: 8, bytesPerRow: 0,
                                space: CGColorSpace(name: CGColorSpace.genericGrayGamma2_2)!, bitmapInfo: CGImageAlphaInfo.none.rawValue)!
        let wide = png(context.makeImage()!), noise = png(picture(2700, 2700, srgb)), small = png(picture(60, 40, srgb))
        try check(wide.count < 1024 * 1024 && noise.count > 20 * 1024 * 1024, "pictures over one limit each")
        for (name, data) in [("pixels", wide), ("bytes", noise)] {
            board.clearContents()
            board.setData(data, forType: .png)
            let read = sync.read(board, revision: 1, initial: false), paste = CageSharedClipboard.paste(board)
            try check(read.reply == nil && read.error == "图片不能超过 20 MB 或 4000 万像素", "read over the limit of \(name)")
            try check(paste.reply == nil && paste.error == read.error, "paste over the limit of \(name)")
        }
        // What cannot be used leaves the clipboard alone.
        board.clearContents()
        board.setString("kept", forType: .string)
        let before = board.changeCount
        for (name, data) in [("pixels", wide), ("bytes", noise), ("a cut file", small.prefix(small.count / 2)), ("no picture", Data("hello".utf8)), ("nothing", Data())] {
            let result = sync.write(png: data, to: board)
            try check(!result.written && result.error == "剪贴板内容格式或大小无效", "write \(name)")
        }
        try check(board.changeCount == before && board.string(forType: .string) == "kept", "a refused picture changed the clipboard")
    }
}
