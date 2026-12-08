// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "CloudWindowKit",
    platforms: [
        .iOS(.v17),
        .macOS(.v14)
    ],
    products: [
        .library(
            name: "CloudWindowKit",
            targets: ["CloudWindowKit"]
        )
    ],
    targets: [
        .target(
            name: "CloudWindowKit",
            path: "Sources/CloudWindowKit"
        ),
        .testTarget(
            name: "CloudWindowKitTests",
            dependencies: ["CloudWindowKit"],
            path: "Tests/CloudWindowKitTests"
        )
    ]
)
