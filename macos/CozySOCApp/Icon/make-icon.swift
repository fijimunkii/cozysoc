// Draws the Cozy SOC app icon: a warm house with a shield-shaped lit window
// on a night-blue tile. It writes the PNG sizes of an .iconset; iconutil
// turns that into Bundle/Resources/AppIcon.icns. Run it with
// macos/CozySOCApp/Icon/make-icon.sh, which does both.
//
//   xcrun swift macos/CozySOCApp/Icon/make-icon.swift OUTPUT.iconset
import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

func color(_ hex: UInt32, _ alpha: CGFloat = 1) -> CGColor {
    CGColor(
        srgbRed: CGFloat((hex >> 16) & 0xFF) / 255,
        green: CGFloat((hex >> 8) & 0xFF) / 255,
        blue: CGFloat(hex & 0xFF) / 255,
        alpha: alpha
    )
}

/// Draws on a 1024-point canvas with the origin at the bottom left.
func draw(_ ctx: CGContext) {
    let space = CGColorSpace(name: CGColorSpace.sRGB)!

    // The tile: the macOS icon grid's 824-point rounded square, with a soft
    // shadow under it.
    let tile = CGRect(x: 100, y: 100, width: 824, height: 824)
    let tilePath = CGPath(roundedRect: tile, cornerWidth: 186, cornerHeight: 186, transform: nil)
    ctx.saveGState()
    ctx.setShadow(offset: CGSize(width: 0, height: -12), blur: 28, color: color(0x000000, 0.35))
    ctx.addPath(tilePath)
    ctx.setFillColor(color(0x1E2647))
    ctx.fillPath()
    ctx.restoreGState()

    ctx.saveGState()
    ctx.addPath(tilePath)
    ctx.clip()
    let sky = CGGradient(colorsSpace: space, colors: [color(0x3B4C8C), color(0x1C2346)] as CFArray, locations: [0, 1])!
    ctx.drawLinearGradient(sky, start: CGPoint(x: 512, y: 924), end: CGPoint(x: 512, y: 100), options: [])

    // A warm glow behind the house.
    let glow = CGGradient(colorsSpace: space, colors: [color(0xFFB547, 0.35), color(0xFFB547, 0)] as CFArray, locations: [0, 1])!
    ctx.drawRadialGradient(glow, startCenter: CGPoint(x: 512, y: 430), startRadius: 0, endCenter: CGPoint(x: 512, y: 430), endRadius: 420, options: [])
    ctx.restoreGState()

    // The house: a pitched roof over a body, with rounded joins.
    let house = CGMutablePath()
    house.move(to: CGPoint(x: 512, y: 770))
    house.addLine(to: CGPoint(x: 786, y: 540))
    house.addLine(to: CGPoint(x: 726, y: 540))
    house.addLine(to: CGPoint(x: 726, y: 232))
    house.addLine(to: CGPoint(x: 298, y: 232))
    house.addLine(to: CGPoint(x: 298, y: 540))
    house.addLine(to: CGPoint(x: 238, y: 540))
    house.closeSubpath()
    let rounded = house.copy(strokingWithWidth: 44, lineCap: .round, lineJoin: .round, miterLimit: 10)
    ctx.saveGState()
    ctx.setShadow(offset: CGSize(width: 0, height: -10), blur: 24, color: color(0x000000, 0.3))
    ctx.addPath(house)
    ctx.addPath(rounded)
    ctx.setFillColor(color(0xF7EEDF))
    ctx.fillPath(using: .winding)
    ctx.restoreGState()

    // A chimney on the right slope.
    let chimney = CGPath(roundedRect: CGRect(x: 640, y: 600, width: 62, height: 130), cornerWidth: 14, cornerHeight: 14, transform: nil)
    ctx.addPath(chimney)
    ctx.setFillColor(color(0xF7EEDF))
    ctx.fillPath()

    // The window: a shield, lit from inside.
    let shield = CGMutablePath()
    let top: CGFloat = 520
    let bottom: CGFloat = 268
    let half: CGFloat = 104
    shield.move(to: CGPoint(x: 512, y: top + 18))
    shield.addQuadCurve(to: CGPoint(x: 512 + half, y: top - 12), control: CGPoint(x: 512 + half * 0.55, y: top + 18))
    shield.addLine(to: CGPoint(x: 512 + half, y: top - 110))
    shield.addQuadCurve(to: CGPoint(x: 512, y: bottom), control: CGPoint(x: 512 + half, y: bottom + 60))
    shield.addQuadCurve(to: CGPoint(x: 512 - half, y: top - 110), control: CGPoint(x: 512 - half, y: bottom + 60))
    shield.addLine(to: CGPoint(x: 512 - half, y: top - 12))
    shield.addQuadCurve(to: CGPoint(x: 512, y: top + 18), control: CGPoint(x: 512 - half * 0.55, y: top + 18))
    shield.closeSubpath()
    ctx.saveGState()
    ctx.addPath(shield)
    ctx.clip()
    let light = CGGradient(colorsSpace: space, colors: [color(0xFFD27A), color(0xF59A2F)] as CFArray, locations: [0, 1])!
    ctx.drawLinearGradient(light, start: CGPoint(x: 512, y: top + 18), end: CGPoint(x: 512, y: bottom), options: [])
    ctx.restoreGState()

    // Window bars.
    ctx.setStrokeColor(color(0xF7EEDF))
    ctx.setLineWidth(16)
    ctx.setLineCap(.butt)
    ctx.move(to: CGPoint(x: 512, y: top + 18))
    ctx.addLine(to: CGPoint(x: 512, y: bottom))
    ctx.move(to: CGPoint(x: 512 - half, y: 410))
    ctx.addLine(to: CGPoint(x: 512 + half, y: 410))
    ctx.strokePath()
}

func writePNG(pixels: Int, to url: URL) throws {
    let space = CGColorSpace(name: CGColorSpace.sRGB)!
    guard let ctx = CGContext(data: nil, width: pixels, height: pixels, bitsPerComponent: 8, bytesPerRow: 0, space: space, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else {
        throw NSError(domain: "make-icon", code: 1, userInfo: [NSLocalizedDescriptionKey: "no bitmap context"])
    }
    ctx.interpolationQuality = .high
    ctx.scaleBy(x: CGFloat(pixels) / 1024, y: CGFloat(pixels) / 1024)
    draw(ctx)
    guard let image = ctx.makeImage(),
          let destination = CGImageDestinationCreateWithURL(url as CFURL, UTType.png.identifier as CFString, 1, nil)
    else {
        throw NSError(domain: "make-icon", code: 2, userInfo: [NSLocalizedDescriptionKey: "cannot encode \(url.path)"])
    }
    CGImageDestinationAddImage(destination, image, nil)
    guard CGImageDestinationFinalize(destination) else {
        throw NSError(domain: "make-icon", code: 3, userInfo: [NSLocalizedDescriptionKey: "cannot write \(url.path)"])
    }
}

let arguments = CommandLine.arguments
guard arguments.count == 2, arguments[1].hasSuffix(".iconset") else {
    FileHandle.standardError.write(Data("usage: make-icon.swift OUTPUT.iconset\n".utf8))
    exit(2)
}
let iconset = URL(fileURLWithPath: arguments[1])
try FileManager.default.createDirectory(at: iconset, withIntermediateDirectories: true)
for points in [16, 32, 128, 256, 512] {
    try writePNG(pixels: points, to: iconset.appendingPathComponent("icon_\(points)x\(points).png"))
    try writePNG(pixels: points * 2, to: iconset.appendingPathComponent("icon_\(points)x\(points)@2x.png"))
}
