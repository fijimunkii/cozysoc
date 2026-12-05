import CozySOCCore
import XCTest

final class WebReadyURLTests: XCTestCase {
    let token = "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde"

    func testParsesTheLineCozysocWebPrints() throws {
        XCTAssertEqual(token.count, 43)
        let url = try XCTUnwrap(WebReadyURLParser.parseLine("cozysoc web ready: http://127.0.0.1:52123/#bootstrap=\(token)"))
        XCTAssertEqual(url.absoluteString, "http://127.0.0.1:52123/#bootstrap=\(token)")
        XCTAssertEqual(WebReadyURLParser.origin(of: url)?.absoluteString, "http://127.0.0.1:52123/")
    }

    func testAcceptsIPv6LoopbackAndCarriageReturn() {
        XCTAssertNotNil(WebReadyURLParser.parseLine("cozysoc web ready: http://[::1]:8080/#bootstrap=\(token)\r"))
        XCTAssertNotNil(WebReadyURLParser.parseLine("cozysoc web ready: http://127.0.0.2:8080/#bootstrap=\(token)"))
    }

    func testRejectsAnythingButALoopbackBootstrapURL() {
        let rejected = [
            "cozysoc web ready: https://127.0.0.1:1/#bootstrap=\(token)",
            "cozysoc web ready: http://192.168.1.1:80/#bootstrap=\(token)",
            "cozysoc web ready: http://localhost:80/#bootstrap=\(token)",
            "cozysoc web ready: http://example.com:80/#bootstrap=\(token)",
            "cozysoc web ready: http://127.0.0.1.example.com:80/#bootstrap=\(token)",
            "cozysoc web ready: http://user@127.0.0.1:80/#bootstrap=\(token)",
            "cozysoc web ready: http://127.0.0.1/#bootstrap=\(token)",
            "cozysoc web ready: http://127.0.0.1:0/#bootstrap=\(token)",
            "cozysoc web ready: http://127.0.0.1:80/x#bootstrap=\(token)",
            "cozysoc web ready: http://127.0.0.1:80/?a=b#bootstrap=\(token)",
            "cozysoc web ready: http://127.0.0.1:80/#bootstrap=short",
            "cozysoc web ready: http://127.0.0.1:80/#bootstrap=\(token)x",
            "cozysoc web ready: http://127.0.0.1:80/#other=\(token)",
            "cozysoc web ready: http://127.0.0.1:80/#bootstrap=\(token) trailing",
            "cozysoc web ready: file:///etc/passwd",
            "cozysoc web ready: ",
            "cozysoc web ready:http://127.0.0.1:80/#bootstrap=\(token)",
            "note: cozysoc web ready: http://127.0.0.1:80/#bootstrap=\(token)",
        ]
        for line in rejected {
            XCTAssertNil(WebReadyURLParser.parseLine(line), line)
        }
    }

    func testFindsTheURLAcrossArbitraryChunks() {
        let output = "some log line\ncozysoc web ready: http://127.0.0.1:61234/#bootstrap=\(token)\nlater\n"
        let bytes = Array(output.utf8)
        for size in [1, 2, 7, 64, bytes.count] {
            var parser = WebReadyURLParser()
            var found: URL?
            var index = 0
            while index < bytes.count, found == nil {
                let end = min(index + size, bytes.count)
                found = parser.consume(Data(bytes[index..<end]))
                index = end
            }
            XCTAssertEqual(found?.port, 61234, "chunk size \(size)")
        }
    }

    func testWaitsForTheNewline() {
        var parser = WebReadyURLParser()
        XCTAssertNil(parser.consume(Data("cozysoc web ready: http://127.0.0.1:61234/#bootstrap=\(token)".utf8)))
        XCTAssertNotNil(parser.consume(Data("\n".utf8)))
    }

    func testDiscardsAnOverlongLineThenRecovers() {
        var parser = WebReadyURLParser()
        let long = String(repeating: "x", count: WebReadyURLParser.maxLineBytes + 10)
        // A ready line glued to the end of an overlong line is not trusted.
        XCTAssertNil(parser.consume(Data((long + "cozysoc web ready: http://127.0.0.1:1/#bootstrap=\(token)\n").utf8)))
        XCTAssertNotNil(parser.consume(Data("cozysoc web ready: http://127.0.0.1:2/#bootstrap=\(token)\n".utf8)))
    }

    func testIgnoresInvalidUTF8() {
        var parser = WebReadyURLParser()
        XCTAssertNil(parser.consume(Data([0xff, 0xfe, 0x0a])))
        XCTAssertNotNil(parser.consume(Data("cozysoc web ready: http://127.0.0.1:2/#bootstrap=\(token)\n".utf8)))
    }
}
