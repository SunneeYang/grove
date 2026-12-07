#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
tmp=$(mktemp -d "${TMPDIR:-/tmp}/grove-icon.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
master=$tmp/Grove.png
iconset=$tmp/Grove.iconset
unpacked=$tmp/Verified.iconset
mkdir "$iconset"

# Capture the SVG itself on a transparent canvas, since Quick Look adds a background.
/usr/bin/swift - assets/icon/Grove.svg "$master" <<'SWIFT'
import AppKit
import WebKit

func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data("Grove icon: \(message)\n".utf8))
    exit(1)
}

let svg = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))
let output = URL(fileURLWithPath: CommandLine.arguments[2])
let webView = WKWebView(frame: .zero)
webView.setValue(false, forKey: "drawsBackground")
webView.callAsyncJavaScript("""
    const image = new Image();
    image.src = 'data:image/svg+xml;base64,' + svg;
    await image.decode();
    if (image.naturalWidth !== 1024 || image.naturalHeight !== 1024) {
        throw new Error('expected a 1024×1024 SVG');
    }
    const canvas = document.createElement('canvas');
    canvas.width = canvas.height = 1024;
    canvas.getContext('2d').drawImage(image, 0, 0);
    return canvas.toDataURL('image/png').split(',')[1];
    """, arguments: ["svg": svg.base64EncodedString()], in: nil, in: .page) { result in
    do {
        guard let encoded = try result.get() as? String, let png = Data(base64Encoded: encoded) else {
            fail("WebKit returned no PNG")
        }
        try png.write(to: output)
        exit(0)
    } catch {
        fail(error.localizedDescription)
    }
}
DispatchQueue.main.asyncAfter(deadline: .now() + 30) {
    fail("WebKit rasterization timed out")
}
withExtendedLifetime(webView) { RunLoop.main.run() }
SWIFT

for size in 16 32 128 256 512; do
    retina=$((size * 2))
    /usr/bin/sips -z "$size" "$size" "$master" --out "$iconset/icon_${size}x${size}.png" >/dev/null
    /usr/bin/sips -z "$retina" "$retina" "$master" --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
done
/usr/bin/iconutil -c icns "$iconset" -o "$tmp/Grove.icns"
/usr/bin/iconutil -c iconset "$tmp/Grove.icns" -o "$unpacked"

/usr/bin/swift - "$master" "$unpacked" <<'SWIFT'
import AppKit

func verify(_ url: URL, size: Int) throws {
    func fail(_ message: String) -> Never {
        FileHandle.standardError.write(Data("\(url.lastPathComponent): \(message)\n".utf8))
        exit(1)
    }
    guard let image = NSBitmapImageRep(data: try Data(contentsOf: url)),
          image.pixelsWide == size, image.pixelsHigh == size,
          image.hasAlpha, image.samplesPerPixel == 4, image.bitsPerSample == 8 else {
        fail("expected a \(size)×\(size) RGBA PNG")
    }
    let edge = size - 1
    for (x, y) in [(0, 0), (edge, 0), (0, edge), (edge, edge)] {
        guard image.colorAt(x: x, y: y)?.alphaComponent == 0 else {
            fail("expected alpha = 0 at (\(x), \(y))")
        }
    }
    guard let center = image.colorAt(x: size / 2, y: size / 2)?.usingColorSpace(.sRGB),
          center.alphaComponent > 0, center.greenComponent > center.redComponent else {
        fail("expected colored artwork inside the squircle")
    }
    print("\(url.lastPathComponent): \(size)×\(size) RGBA, all corner alpha = 0")
}

try verify(URL(fileURLWithPath: CommandLine.arguments[1]), size: 1024)
let unpacked = URL(fileURLWithPath: CommandLine.arguments[2], isDirectory: true)
for size in [16, 32, 128, 256, 512] {
    try verify(unpacked.appendingPathComponent("icon_\(size)x\(size).png"), size: size)
    try verify(unpacked.appendingPathComponent("icon_\(size)x\(size)@2x.png"), size: 2 * size)
}
SWIFT

cp "$unpacked/icon_512x512@2x.png" /tmp/grove-icns-verify-1024.png
cp "$unpacked/icon_32x32.png" /tmp/grove-icns-verify-32.png
mv "$tmp/Grove.icns" assets/icon/Grove.icns
printf 'Built %s\n' assets/icon/Grove.icns
printf 'Extracted %s\n' /tmp/grove-icns-verify-1024.png /tmp/grove-icns-verify-32.png
