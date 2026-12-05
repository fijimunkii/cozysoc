import Foundation

/// Finds the one-time URL in the standard output of `cozysoc web`, which prints
/// `cozysoc web ready: http://127.0.0.1:PORT/#bootstrap=TOKEN` once it listens.
///
/// Output arrives in arbitrary chunks, so the parser buffers a partial line.
/// It accepts only a loopback `http` URL whose fragment is a well-formed
/// bootstrap value; anything else on the line, or a line that grows past
/// `maxLineBytes`, is ignored rather than opened.
public struct WebReadyURLParser: Sendable {
    public static let prefix = "cozysoc web ready: "
    public static let maxLineBytes = 4096

    private var pending: [UInt8] = []
    private var discardingLongLine = false

    public init() {}

    /// Adds a chunk of output and returns the URL from the first complete
    /// ready line, if this chunk completes one.
    public mutating func consume(_ chunk: Data) -> URL? {
        for byte in chunk {
            if byte == UInt8(ascii: "\n") {
                defer {
                    pending.removeAll(keepingCapacity: true)
                    discardingLongLine = false
                }
                if discardingLongLine {
                    continue
                }
                if let url = Self.parseLine(String(decoding: pending, as: UTF8.self)) {
                    return url
                }
                continue
            }
            if discardingLongLine {
                continue
            }
            if pending.count >= Self.maxLineBytes {
                pending.removeAll(keepingCapacity: true)
                discardingLongLine = true
                continue
            }
            pending.append(byte)
        }
        return nil
    }

    /// Parses one line without its newline. A trailing carriage return is
    /// tolerated.
    public static func parseLine(_ line: String) -> URL? {
        var text = Substring(line)
        if text.hasSuffix("\r") {
            text = text.dropLast()
        }
        guard text.hasPrefix(prefix) else {
            return nil
        }
        return validatedBootstrapURL(String(text.dropFirst(prefix.count)))
    }

    /// Returns the URL only when it is exactly the shape `cozysoc web` prints.
    public static func validatedBootstrapURL(_ text: String) -> URL? {
        guard !text.isEmpty, text.unicodeScalars.allSatisfy({ $0.isASCII && $0.value > 0x20 && $0.value != 0x7f }),
              let components = URLComponents(string: text),
              components.scheme == "http",
              components.user == nil, components.password == nil,
              components.query == nil,
              components.path == "/",
              let host = components.host, isLoopbackLiteral(host),
              let port = components.port, (1...65535).contains(port),
              let fragment = components.fragment, isBootstrapFragment(fragment),
              let url = components.url
        else {
            return nil
        }
        return url
    }

    /// The same local origin without the one-time value, for reopening a web
    /// process whose bootstrap value the browser has already used.
    public static func origin(of url: URL) -> URL? {
        guard var components = URLComponents(url: url, resolvingAgainstBaseURL: false) else {
            return nil
        }
        components.fragment = nil
        components.query = nil
        components.path = "/"
        return components.url
    }

    static func isLoopbackLiteral(_ host: String) -> Bool {
        let bare = host.hasPrefix("[") && host.hasSuffix("]") ? String(host.dropFirst().dropLast()) : host
        if bare == "::1" {
            return true
        }
        let octets = bare.split(separator: ".", omittingEmptySubsequences: false)
        guard octets.count == 4 else {
            return false
        }
        let values = octets.compactMap { part -> Int? in
            guard (1...3).contains(part.count), part.allSatisfy(\.isASCIIDigit) else { return nil }
            return Int(part)
        }
        return values.count == 4 && values[0] == 127 && values.allSatisfy { $0 <= 255 }
    }

    static func isBootstrapFragment(_ fragment: String) -> Bool {
        let name = "bootstrap="
        guard fragment.hasPrefix(name) else {
            return false
        }
        let token = fragment.dropFirst(name.count)
        // 32 random bytes, base64url without padding, as cozysoc web makes it.
        return token.count == 43 && token.unicodeScalars.allSatisfy { scalar in
            switch scalar {
            case "A"..."Z", "a"..."z", "0"..."9", "-", "_": true
            default: false
            }
        }
    }
}

private extension Character {
    var isASCIIDigit: Bool { isASCII && isNumber }
}
