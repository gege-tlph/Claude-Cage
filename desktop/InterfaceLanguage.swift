import Foundation

enum CageLanguage {
    private struct Catalog: Decodable {
        let messages: [String: String]
    }
    // Startup and native preference refresh run on the application thread.
    private static var messages: [String: String] = [:]

    // executable: a backend other than this App's own, for the update helper,
    // which refreshes once, before anything reads a text.
    static func refresh(_ executable: URL? = nil, limit: TimeInterval = 10) {
        guard let executable = executable ?? Bundle.main.url(forResource: "cage", withExtension: nil) else { return }
        let process = Process()
        process.executableURL = executable
        process.arguments = ["interface-language", "--json"]
        let output = Pipe()
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        do {
            try process.run()
            // A backend that does not answer leaves the source language, not a
            // window that never opens. The limit is generous: macOS checks a
            // program the first time it runs.
            var data = Data()
            let finished = DispatchSemaphore(value: 0)
            DispatchQueue.global(qos: .userInitiated).async {
                let read = (try? output.fileHandleForReading.readToEnd()) ?? Data()
                process.waitUntilExit()
                data = read
                finished.signal()
            }
            guard finished.wait(timeout: .now() + limit) == .success else { kill(process.processIdentifier, SIGKILL); return }
            if process.terminationStatus == 0 {
                messages = try JSONDecoder().decode(Catalog.self, from: data).messages
            }
        } catch {
            // An incomplete installation can still display the recovery UI.
        }
    }

    static func text(_ source: String) -> String { messages[source] ?? source }
    // What the backend printed, line by line. A line can have a detail in it.
    static func output(_ lines: String) -> String {
        lines.components(separatedBy: "\n").map { line in
            if let known = messages[line] { return known }
            for source in messages.keys {
                let ends = source.components(separatedBy: "{0}")
                guard ends.count == 2, !ends[0].isEmpty, line.count > ends[0].count + ends[1].count, line.hasPrefix(ends[0]), line.hasSuffix(ends[1]) else { continue }
                return format(source, String(line.dropFirst(ends[0].count).dropLast(ends[1].count)))
            }
            return line
        }.joined(separator: "\n")
    }
    // Translations are whole sentences; only the {0} detail is inserted, so word order, spacing and punctuation stay per-language.
    static func format(_ source: String, _ detail: String) -> String { text(source).replacingOccurrences(of: "{0}", with: detail) }
}
