// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "UpdaterUI",
    platforms: [.macOS("26.0")],
    products: [
        .library(name: "UpdaterUI", type: .dynamic, targets: ["UpdaterUI"])
    ],
    targets: [
        .target(
            name: "UpdaterUI",
            swiftSettings: [.swiftLanguageMode(.v5)]
        ),
        .target(
            name: "InkCheck",
            path: "Tests/InkCheck",
            publicHeadersPath: "include"
        ),
        .testTarget(
            name: "UpdaterUITests",
            dependencies: ["UpdaterUI", "InkCheck"],
            swiftSettings: [
                .swiftLanguageMode(.v5),
                .defaultIsolation(MainActor.self),
            ]
        ),
    ]
)
