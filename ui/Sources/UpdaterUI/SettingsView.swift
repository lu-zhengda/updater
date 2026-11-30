import AppKit
import SwiftUI

enum SettingsPage: String, CaseIterable, Identifiable {
    case apps
    case general

    var id: String { rawValue }
    var title: String { self == .apps ? "Apps" : "General" }
    var symbol: String { self == .apps ? "square.grid.2x2.fill" : "gearshape.fill" }
    var color: NSColor { self == .apps ? .systemBlue : .systemGray }
}

struct SettingsView: View {
    @ObservedObject var store: PanelStore
    @Environment(\.colorScheme) private var scheme
    @State private var page: SettingsPage = .apps
    @State private var selection: String?
    @State private var query = ""

    var body: some View {
        HStack(spacing: 0) {
            sidebar
            Divider()
            Group {
                switch page {
                case .apps:
                    appsPage
                case .general:
                    generalPage
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .focusable()
        .focusEffectDisabled()
        .onKeyPress(phases: .down) { press in
            guard press.modifiers.contains(.command) else { return .ignored }
            switch press.characters {
            case "1":
                page = .apps
                return .handled
            case "2":
                page = .general
                return .handled
            default:
                return .ignored
            }
        }
    }

    private var sidebar: some View {
        VStack(alignment: .leading, spacing: 4) {
            ForEach(SettingsPage.allCases) { item in
                sidebarRow(item)
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.top, 16)
        .frame(width: 200, alignment: .topLeading)
        .frame(maxHeight: .infinity, alignment: .top)
        .background(Color.primary.opacity(0.04))
    }

    private func sidebarRow(_ item: SettingsPage) -> some View {
        let tint = Solid.color(item.color, scheme)
        return Button {
            page = item
        } label: {
            HStack(spacing: 10) {
                Image(systemName: item.symbol)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: 24, height: 24)
                    .background(
                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                            .fill(LinearGradient(colors: [tint, tint.opacity(0.72)], startPoint: .top, endPoint: .bottom))
                    )
                Text(item.title)
                    .font(.system(size: 13, weight: page == item ? .semibold : .regular))
                    .foregroundStyle(Color.primary)
                    .lineLimit(1)
                    .fixedSize()
                Spacer(minLength: 8)
            }
            .padding(.horizontal, 10)
            .frame(height: 36)
            .background {
                if page == item {
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(Color.primary.opacity(0.10))
                }
            }
        }
        .buttonStyle(PanelPlainStyle())
        .accessibilityAddTraits(page == item ? [.isSelected] : [])
    }

    private var apps: [PanelRow] {
        store.snapshot.rows.sorted {
            $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending
        }
    }

    private var appsPage: some View {
        ScrollViewReader { proxy in
            ScrollView {
                settingsCard {
                    ForEach(Array(apps.enumerated()), id: \.element.id) { index, row in
                        if index > 0 { Divider().padding(.leading, 38) }
                        appRow(row)
                            .id(row.id)
                    }
                }
                .padding(.horizontal, 24)
                .padding(.top, 16)
                .padding(.bottom, 24)
            }
            .onKeyPress(.space) {
                toggleSelection()
                return .handled
            }
            .onKeyPress(phases: .down) { press in
                typeSelect(press, proxy: proxy)
            }
        }
    }

    private func appRow(_ row: PanelRow) -> some View {
        HStack(spacing: 10) {
            AppIcon(path: row.iconPath, size: 26, dimmed: row.ignored)
            Text(singleLine(row.name))
                .font(.system(size: 13))
                .foregroundStyle(Color.primary)
                .lineLimit(1)
                .fixedSize()
                .layoutPriority(1)
            Spacer(minLength: 8)
            if AppControls.showsPin(row.pinned) {
                Image(systemName: "pin.fill")
                    .font(.system(size: 10))
                    .foregroundStyle(Color.primary.opacity(valueOpacity(scheme)))
                    .accessibilityLabel("Pinned")
            }
            Text(singleLine(row.current))
                .font(.system(size: 11))
                .foregroundStyle(Color.primary.opacity(valueOpacity(scheme)))
                .monospacedDigit()
                .lineLimit(1)
                .fixedSize()
            Toggle(row.name, isOn: Binding(
                get: { !row.ignored },
                set: { isOn in
                    selection = row.id
                    store.apply(AppControls.settingsSwitch(id: row.id, isOn: isOn))
                }
            ))
            .labelsHidden()
            .toggleStyle(.switch)
            .accessibilityLabel(row.name)
        }
        .padding(.horizontal, 14)
        .frame(height: 40)
        .background {
            if selection == row.id {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(Color.primary.opacity(0.06))
            }
        }
        .contextMenu {
            ForEach(AppControls.menu(id: row.id, pinned: row.pinned, ignored: row.ignored)) { command in
                Button(command.title) { store.apply(command) }
            }
        }
    }

    private var generalPage: some View {
        VStack(alignment: .leading, spacing: 16) {
            settingsCard {
                generalRow("bolt.fill", .systemOrange, "Update Automatically") {
                    Toggle("Update Automatically", isOn: Binding(
                        get: { store.snapshot.updateAutomatically },
                        set: { on in
                            store.snapshot.updateAutomatically = on
                            store.onCommand(.auto(on))
                        }
                    ))
                    .labelsHidden()
                    .toggleStyle(.switch)
                }
                Divider().padding(.leading, 38)
                generalRow("clock.fill", .systemBlue, "Check") {
                    Picker("Check", selection: Binding(
                        get: { store.snapshot.checkHours },
                        set: { hours in
                            store.snapshot.checkHours = hours
                            store.onCommand(.interval(hours))
                        }
                    )) {
                        Text("Hourly").tag(1)
                        Text("Every 6 Hours").tag(6)
                        Text("Daily").tag(24)
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .fixedSize()
                }
                Divider().padding(.leading, 38)
                generalRow("power", .systemGreen, "Open at Login") {
                    Toggle("Open at Login", isOn: Binding(
                        get: { store.snapshot.openAtLogin },
                        set: { on in
                            store.snapshot.openAtLogin = on
                            store.onCommand(.login(on))
                        }
                    ))
                    .labelsHidden()
                    .toggleStyle(.switch)
                }
            }
        }
        .padding(.horizontal, 24)
        .padding(.top, 16)
        .padding(.bottom, 24)
    }

    private func generalRow<Control: View>(_ symbol: String, _ color: NSColor, _ title: String, @ViewBuilder control: () -> Control) -> some View {
        let tint = Solid.color(color, scheme)
        return HStack(spacing: 10) {
            Image(systemName: symbol)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(.white)
                .frame(width: 26, height: 26)
                .background(
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(LinearGradient(colors: [tint, tint.opacity(0.72)], startPoint: .top, endPoint: .bottom))
                )
            Text(singleLine(title))
                .font(.system(size: 13))
                .foregroundStyle(Color.primary)
                .lineLimit(1)
                .fixedSize()
            Spacer(minLength: 12)
            control()
        }
        .padding(.horizontal, 14)
        .frame(height: 44)
    }

    private func settingsCard<Content: View>(@ViewBuilder _ content: () -> Content) -> some View {
        VStack(spacing: 0) { content() }
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(Color.primary.opacity(Metrics.cardFill))
            )
    }

    private func toggleSelection() {
        guard page == .apps else { return }
        let id = selection ?? apps.first?.id
        guard let id, let row = apps.first(where: { $0.id == id }) else { return }
        selection = id
        store.apply(AppControls.settingsSwitch(id: id, isOn: row.ignored))
    }

    private func typeSelect(_ press: KeyPress, proxy: ScrollViewProxy) -> KeyPress.Result {
        guard page == .apps, press.modifiers.isEmpty else { return .ignored }
        guard press.characters.count == 1, let scalar = press.characters.unicodeScalars.first else { return .ignored }
        guard CharacterSet.letters.contains(scalar) else { return .ignored }
        query.append(press.characters.lowercased())
        if let match = apps.first(where: { $0.name.lowercased().hasPrefix(query) }) {
            selection = match.id
            proxy.scrollTo(match.id, anchor: .center)
        }
        return .handled
    }
}
