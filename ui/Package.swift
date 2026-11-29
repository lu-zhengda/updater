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
            swiftSettings: [.swiftLanguageMode(.v5)],
            linkerSettings: [
                .unsafeFlags(["-install_name", "@rpath/libUpdaterUI.dylib"]),
            ]
        ),
        .testTarget(
            name: "UpdaterUITests",
            dependencies: ["UpdaterUI"],
            swiftSettings: [
                .swiftLanguageMode(.v5),
                .defaultIsolation(MainActor.self),
            ]
        ),
    ]
)
