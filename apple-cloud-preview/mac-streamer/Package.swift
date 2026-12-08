// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "MacStreamer",
    platforms: [
        .macOS(.v13) // ScreenCaptureKit window + per-app audio capture requires macOS 13+
    ],
    products: [
        .executable(name: "mac-streamer", targets: ["MacStreamer"])
    ],
    targets: [
        .executableTarget(
            name: "MacStreamer",
            path: "Sources/MacStreamer",
            linkerSettings: [
                .linkedFramework("ScreenCaptureKit"),
                .linkedFramework("VideoToolbox"),
                .linkedFramework("CoreMedia"),
                .linkedFramework("CoreVideo"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("ApplicationServices")
            ]
        )
    ]
)
