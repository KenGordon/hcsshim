// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "vzvmm",
    platforms: [.macOS(.v13)],
    products: [
        .executable(name: "vzvmm", targets: ["vzvmm"]),
    ],
    targets: [
        .executableTarget(name: "vzvmm", path: "Sources/vzvmm"),
    ],
    swiftLanguageVersions: [.v5]
)
