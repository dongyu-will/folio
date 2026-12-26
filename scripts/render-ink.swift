import AppKit
import Foundation
import PencilKit

private func encodePNG(image: NSImage, expectedWidth: Int, expectedHeight: Int) -> Data? {
    var proposedRect = CGRect(x: 0, y: 0, width: expectedWidth, height: expectedHeight)
    if let cg = image.cgImage(forProposedRect: &proposedRect, context: nil, hints: nil),
       cg.width == expectedWidth,
       cg.height == expectedHeight {
        let bitmap = NSBitmapImageRep(cgImage: cg)
        if let png = bitmap.representation(using: .png, properties: [:]) {
            return png
        }
    }
    guard let tiff = image.tiffRepresentation,
          let bitmap = NSBitmapImageRep(data: tiff) else {
        return nil
    }
    return bitmap.representation(using: .png, properties: [:])
}

private func renderDrawing(data: Data, width: Double, height: Double, target: Double) -> Data? {
    guard let drawing = try? PKDrawing(data: data) else {
        return nil
    }
    let rect = width > 0 && height > 0
        ? CGRect(x: 0, y: 0, width: width, height: height)
        : drawing.bounds.insetBy(dx: -4, dy: -4).integral
    let scale = target > 0 ? target / rect.width : 2
    guard !drawing.strokes.isEmpty, !rect.isEmpty, !rect.isInfinite,
          scale.isFinite, scale > 0,
          rect.width * rect.height * scale * scale <= 28_000_000 else {
        return nil
    }
    let expectedWidth = Int((rect.width * scale).rounded())
    let expectedHeight = Int((rect.height * scale).rounded())
    guard expectedWidth > 0, expectedHeight > 0 else {
        return nil
    }
    let image = drawing.image(from: rect, scale: scale)
    return encodePNG(image: image, expectedWidth: expectedWidth, expectedHeight: expectedHeight)
}

private func readHeaderLine() -> String? {
    var bytes: [UInt8] = []
    bytes.reserveCapacity(64)
    while true {
        let ch = fgetc(stdin)
        if ch == EOF {
            return bytes.isEmpty ? nil : String(bytes: bytes, encoding: .utf8)
        }
        if ch == 0x0A { // '\n'
            return String(bytes: bytes, encoding: .utf8)
        }
        if ch != 0x0D { // ignore '\r'
            bytes.append(UInt8(ch))
        }
    }
}

private func readExact(count: Int) -> Data? {
    if count == 0 {
        return Data()
    }
    guard count > 0, count <= 64 * 1024 * 1024 else {
        return nil
    }
    var data = Data(count: count)
    let ok = data.withUnsafeMutableBytes { rawBuf -> Bool in
        guard let base = rawBuf.baseAddress else { return false }
        var offset = 0
        while offset < count {
            let n = fread(base.advanced(by: offset), 1, count - offset, stdin)
            if n == 0 {
                return false
            }
            offset += n
        }
        return true
    }
    return ok ? data : nil
}

private func writeAll(_ data: Data) -> Bool {
    if data.isEmpty {
        return true
    }
    return data.withUnsafeBytes { rawBuf -> Bool in
        guard let base = rawBuf.baseAddress else { return false }
        var offset = 0
        let count = data.count
        while offset < count {
            let n = fwrite(base.advanced(by: offset), 1, count - offset, stdout)
            if n == 0 {
                return false
            }
            offset += n
        }
        return true
    }
}

private func runOneShot(args: [String]) throws {
    guard args.count >= 4 else {
        exit(1)
    }
    let width = Double(args[1]) ?? 0
    let height = Double(args[2]) ?? 0
    let target = Double(args[3]) ?? 0
    let data = try FileHandle.standardInput.readToEnd() ?? Data()
    var pngData: Data?
    autoreleasepool {
        pngData = renderDrawing(data: data, width: width, height: height, target: target)
    }
    guard let png = pngData, !png.isEmpty else {
        exit(1)
    }
    try FileHandle.standardOutput.write(contentsOf: png)
}

private func runDaemon() {
    let ready = Data("READY\n".utf8)
    guard writeAll(ready), fflush(stdout) == 0 else {
        exit(1)
    }
    while let line = readHeaderLine() {
        let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            continue
        }
        let parts = trimmed.split(separator: " ")
        guard parts.count == 4,
              let width = Double(parts[0]),
              let height = Double(parts[1]),
              let target = Double(parts[2]),
              let byteCount = Int(parts[3]),
              byteCount >= 0 else {
            exit(1)
        }
        guard let payload = readExact(count: byteCount) else {
            exit(1)
        }
        var pngData: Data?
        autoreleasepool {
            pngData = renderDrawing(data: payload, width: width, height: height, target: target)
        }
        if let png = pngData, !png.isEmpty {
            let header = Data("OK \(png.count)\n".utf8)
            guard writeAll(header), writeAll(png), fflush(stdout) == 0 else {
                exit(1)
            }
        } else {
            let header = Data("ERR 0\n".utf8)
            guard writeAll(header), fflush(stdout) == 0 else {
                exit(1)
            }
        }
    }
}

let args = CommandLine.arguments
if args.count == 2 && args[1] == "--daemon" {
    runDaemon()
} else {
    do {
        try runOneShot(args: args)
    } catch {
        exit(1)
    }
}
