import SwiftUI

struct PanelView: View {
    @ObservedObject var store: PanelStore
    var chrome = true
    @Environment(\.colorScheme) private var scheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    init(store: PanelStore, chrome: Bool = true) {
        _store = ObservedObject(wrappedValue: store)
        self.chrome = chrome
        store.includesIgnoredSection = true
    }

    private var listsExpanded: Bool {
        !store.snapshot.updateRows.isEmpty || store.failuresExpanded || store.upToDateExpanded || store.ignoredExpanded
    }

    var body: some View {
        Group {
            if chrome {
                stack.modifier(PanelChrome(listsExpanded: listsExpanded))
            } else {
                stack
            }
        }
    }

    private var stack: some View {
        VStack(alignment: .leading, spacing: 10) {
            header
            if let progress = store.snapshot.progress {
                ProgressLine(value: progress)
            }
            if store.snapshot.showsUpdateAll {
                updateAll
            }
            if store.snapshot.phase == .upToDate {
                allClear
            }
            if store.snapshot.checkFailed {
                TimelineView(.everyMinute) { context in
                    if let notice = store.snapshot.checkNotice(now: context.date) {
                        if store.snapshot.canInspectFailures {
                            Button(action: store.toggleFailures) {
                                checkNotice(notice)
                            }
                            .buttonStyle(PanelPlainStyle())
                            .accessibilityValue(store.failuresExpanded ? "Expanded" : "Collapsed")
                            .accessibilityHint("Show or hide failed checks")
                        } else {
                            checkNotice(notice)
                        }
                    }
                }
            }
            if store.snapshot.canInspectFailures && store.failuresExpanded {
                FlatCard(anchorID: "card-failures") {
                    ForEach(store.snapshot.failures.indices, id: \.self) { index in
                        let failure = store.snapshot.failures[index]
                        let name = Text(singleLine(failure.name))
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(primaryInk(scheme))
                        let detail = Text(singleLine(failure.detail))
                            .font(.system(size: 12))
                            .foregroundStyle(secondaryInk(scheme))
                        ViewThatFits(in: .horizontal) {
                            HStack(spacing: 8) {
                                name.fixedSize()
                                Spacer(minLength: 0)
                                detail.fixedSize()
                            }
                            VStack(alignment: .leading, spacing: 2) {
                                name
                                detail
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .fixedSize(horizontal: false, vertical: true)
                            .padding(.vertical, 6)
                        }
                        .padding(.horizontal, 12)
                        .frame(minHeight: 32)
                        .accessibilityElement(children: .combine)
                    }
                }
            }
            if !store.snapshot.updateRows.isEmpty {
                FlatCard(anchorID: "card-updates") {
                    ForEach(store.snapshot.updateRows) { row in
                        updateRow(row)
                        if row.outcome == .pending && row.recheckFailed {
                            Text("Couldn’t recheck \(singleLine(row.name)). Select Check Now to retry.")
                                .font(.system(size: 12))
                                .foregroundStyle(primaryInk(scheme))
                                .fixedSize(horizontal: false, vertical: true)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(.horizontal, 8)
                                .padding(.bottom, 8)
                        }
                    }
                }
            }
            upToDateSection
            if store.includesIgnoredSection, !store.snapshot.ignoredRows.isEmpty {
                ignoredSection
            }
        }
        .padding(12)
        .transformAnchorPreference(key: PanelFrameKey.self, value: .bounds) { slots, anchor in
            slots["panel-stack"] = anchor
        }
        .frame(width: Metrics.panelWidth, alignment: .topLeading)
        .frame(maxHeight: store.panelLimit, alignment: .top)
        .fixedSize(horizontal: false, vertical: true)
    }

    private var header: some View {
        HStack(spacing: 8) {
            Text(singleLine(store.snapshot.title))
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(primaryInk(scheme))
                .lineLimit(1)
                .fixedSize()
                .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["header-title": $0] }
            if let live = store.snapshot.liveValue {
                Text(singleLine(live))
                    .font(.system(size: 12))
                    .foregroundStyle(Color.primary.opacity(valueOpacity(scheme)))
                    .monospacedDigit()
                    .lineLimit(1)
                    .fixedSize()
            } else if store.snapshot.lastChecked != nil {
                TimelineView(.everyMinute) { context in
                    if let age = store.snapshot.checkedAge(now: context.date) {
                        Text(age)
                            .font(.system(size: 12))
                            .foregroundStyle(secondaryInk(scheme))
                            .monospacedDigit()
                            .lineLimit(1)
                            .fixedSize()
                            .accessibilityLabel("Last checked \(age)")
                            .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["header-checked": $0] }
                    }
                }
            }
            Spacer(minLength: 8)
            HStack(spacing: 2) {
                PanelIconButton(store: store, id: "check", symbol: "arrow.clockwise", label: "Check Now", disabled: store.snapshot.isBusy) {
                    store.onCommand(.check)
                }
                PanelIconButton(store: store, id: "settings", symbol: "gearshape", label: "Settings") {
                    store.onCommand(.settings)
                }
                PanelIconButton(store: store, id: "quit", symbol: "power", label: "Quit Updater") {
                    store.onCommand(.quit)
                }
            }
        }
        .padding(.leading, 6)
        .frame(height: 30)
    }

    private var updateAll: some View {
        Button {
            store.onCommand(.updateAll)
        } label: {
            Text("Update All")
                .font(.system(size: 14, weight: .bold))
                .foregroundStyle(.white)
                .lineLimit(1)
                .fixedSize()
                .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["update-all": $0] }
                .frame(maxWidth: .infinity, minHeight: 34)
                .background {
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(Solid.updateBlue)
                    if let pressed = store.pointer.plate("all") {
                        HoverPlate(pressed: pressed)
                    }
                }
                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        }
        .buttonStyle(PanelPlainStyle())
        .transformAnchorPreference(key: PanelFrameKey.self, value: .bounds) { slots, anchor in
            slots["update-all-frame"] = anchor
        }
        .environment(\.pressTarget, "all")
        .accessibilityLabel("Update All")
        .onContinuousHover { phase in
            hover(phase, id: "all")
        }
    }

    private var allClear: some View {
        Image(systemName: "checkmark.circle.fill")
            .font(.system(size: 34, weight: .regular))
            .foregroundStyle(.white, Solid.green(scheme))
            .frame(maxWidth: .infinity, minHeight: 76)
            .accessibilityLabel("Up to date")
    }

    private func checkNotice(_ text: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 13))
                .foregroundStyle(primaryInk(scheme))
                .accessibilityHidden(true)
            Text(text)
                .font(.system(size: 12))
                .foregroundStyle(primaryInk(scheme))
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
            if store.snapshot.canInspectFailures {
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .bold))
                    .foregroundStyle(secondaryInk(scheme))
                    .rotationEffect(.degrees(store.failuresExpanded ? 90 : 0))
                    .accessibilityHidden(true)
            }
        }
        .padding(.horizontal, 6)
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
        .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["check-notice": $0] }
    }

    private func updateRow(_ row: PanelRow) -> some View {
        HStack(spacing: 8) {
            Button {
                store.activate(row)
            } label: {
                HStack(spacing: 10) {
                    AppIcon(path: row.iconPath, size: 30, dimmed: row.outcome == .queued)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(singleLine(row.name))
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(primaryInk(scheme))
                            .lineLimit(1)
                            .truncationMode(.tail)
                            .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["name-\(row.id)": $0] }
                        Text(singleLine(versionLine(row)))
                            .font(.system(size: 11))
                            .foregroundStyle(secondaryInk(scheme))
                            .monospacedDigit()
                            .lineLimit(1)
                            .truncationMode(.tail)
                            .fixedSize(horizontal: true, vertical: false)
                            .layoutPriority(1)
                            .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["version-\(row.id)": $0] }
                    }
                    .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
                    .layoutPriority(-1)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(PanelPlainStyle())
            .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
            .layoutPriority(-1)
            HStack(spacing: 8) {
                revealedActions(row)
                rowSymbol(row)
            }
            .transformAnchorPreference(key: PanelFrameKey.self, value: .bounds) { slots, anchor in
                slots["trail-\(row.id)"] = anchor
            }
        }
        .padding(.horizontal, 8)
        .frame(height: 46)
        .frame(maxWidth: .infinity, alignment: .leading)
        .environment(\.pressTarget, row.id)
        .contentShape(Rectangle())
        .background { if let pressed = store.pointer.plate(row.id) { HoverPlate(pressed: pressed) } }
        .onContinuousHover { phase in hover(phase, id: row.id) }
        .contextMenu { rowMenu(row) }
        .accessibilityElement(children: .contain)
        .accessibilityLabel(row.name)
        .accessibilityValue(rowValue(row))
        .accessibilityActions { rowActions(row) }
    }

    @ViewBuilder
    private func revealedActions(_ row: PanelRow) -> some View {
        if showsRowActions(row) {
            HStack(spacing: 8) {
                if row.ignored {
                    actionButton("eye", row: row.id, label: "Unignore") {
                        store.apply(.unignore(row.id))
                    }
                } else {
                    actionButton(row.pinned ? "pin.slash" : "pin", row: row.id, label: row.pinned ? "Unpin" : "Pin") {
                        store.apply(row.pinned ? .unpin(row.id) : .pin(row.id))
                    }
                    actionButton("eye.slash", row: row.id, label: "Ignore") {
                        store.apply(.ignore(row.id))
                    }
                }
            }
        }
    }

    private func actionButton(_ symbol: String, row: String, label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(Color.primary.opacity(valueOpacity(scheme)))
                .frame(width: 24, height: 24)
                .contentShape(Rectangle())
        }
        .buttonStyle(PanelPlainStyle())
        .accessibilityLabel(label)
        .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["action-\(row)-\(label)": $0] }
        .preference(key: ActionPresenceKey.self, value: ["\(row)|\(label)"])
    }

    @ViewBuilder
    private func rowActions(_ row: PanelRow) -> some View {
        if row.outcome == .pending || row.outcome == .queued {
            Button("Update") { store.activate(row) }
        }
        Button(row.pinned ? "Unpin" : "Pin") {
            store.apply(row.pinned ? .unpin(row.id) : .pin(row.id))
        }
        Button(row.ignored ? "Unignore" : "Ignore") {
            store.apply(row.ignored ? .unignore(row.id) : .ignore(row.id))
        }
    }

    private func rowValue(_ row: PanelRow) -> String {
        if row.ignored { return "Ignored" }
        if row.pinned { return "Pinned, \(spokenVersion(row))" }
        return spokenVersion(row)
    }

    @ViewBuilder
    private func rowSymbol(_ row: PanelRow) -> some View {
        switch row.outcome {
        case .pending:
            Button {
                store.activate(row)
            } label: {
                Image(systemName: "arrow.down.circle")
                    .font(.system(size: 17))
                    .foregroundStyle(Color.primary.opacity(valueOpacity(scheme)))
                    .frame(width: 26, height: 26)
                    .contentShape(Rectangle())
            }
            .buttonStyle(PanelPlainStyle())
            .accessibilityLabel("Update \(row.name)")
            .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["update-\(row.id)": $0] }
        case .active:
            ProgressRing(progress: row.progress)
        case .queued:
            Color.clear.frame(width: 26, height: 26)
        case .done:
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 17))
                .foregroundStyle(.white, Solid.green(scheme))
                .frame(width: 26, height: 26)
                .accessibilityLabel("Updated")
        case .current:
            EmptyView()
        }
    }

    private var upToDateSection: some View {
        VStack(alignment: .leading, spacing: 4) {
            sectionHeader(
                title: store.snapshot.sectionTitle,
                count: store.snapshot.upToDateRows.count,
                id: "uptodate",
                expanded: store.upToDateExpanded
            ) {
                store.toggleUpToDate()
            }
            if store.upToDateExpanded {
                FlatCard(anchorID: "card-uptodate") {
                    ForEach(store.snapshot.upToDateRows) { row in
                        listRow(row)
                    }
                }
            }
        }
    }

    private var ignoredSection: some View {
        VStack(alignment: .leading, spacing: 4) {
            sectionHeader(
                title: "IGNORED",
                count: store.snapshot.ignoredRows.count,
                id: "ignored",
                expanded: store.ignoredExpanded
            ) {
                store.toggleIgnored()
            }
            if store.ignoredExpanded {
                FlatCard(anchorID: "card-ignored") {
                    ForEach(store.snapshot.ignoredRows) { row in
                        listRow(row)
                    }
                }
            }
        }
    }

    private func sectionHeader(title: String, count: Int, id: String, expanded: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 6) {
                Text(singleLine(title))
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(primaryInk(scheme))
                    .lineLimit(1)
                    .fixedSize()
                    .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["section-\(id)": $0] }
                Text("\(count)")
                    .font(.system(size: 11))
                    .foregroundStyle(secondaryInk(scheme))
                    .monospacedDigit()
                    .lineLimit(1)
                    .fixedSize()
                    .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["count-\(id)": $0] }
                Spacer(minLength: 8)
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .bold))
                    .foregroundStyle(Color.primary.opacity(store.pointer.plate(id) == nil ? valueOpacity(scheme) : 1))
                    .rotationEffect(.degrees(expanded ? 90 : 0))
                    .animation(reduceMotion ? nil : .easeInOut(duration: 0.15), value: expanded)
            }
            .padding(.horizontal, 14)
            .frame(height: 24)
            .contentShape(Rectangle())
            .preference(key: SectionPresenceKey.self, value: [title])
        }
        .buttonStyle(PanelPlainStyle())
        .accessibilityLabel(title)
        .accessibilityValue(expanded ? "Expanded" : "Collapsed")
        .onContinuousHover { phase in hover(phase, id: id) }
    }

    private func listRow(_ row: PanelRow) -> some View {
        HStack(spacing: 8) {
            AppIcon(path: row.iconPath, size: 24, dimmed: row.ignored)
                .preference(key: ActionPresenceKey.self, value: row.ignored ? ["\(row.id)|dimmed-icon"] : [])
            Text(singleLine(row.name))
                .font(.system(size: 13))
                .foregroundStyle(primaryInk(scheme))
                .lineLimit(1)
                .truncationMode(.tail)
                .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["name-\(row.id)": $0] }
                .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
                .layoutPriority(-1)
            Spacer(minLength: 8)
            if AppControls.showsPin(row.pinned), !showsRowActions(row) {
                Image(systemName: "pin.fill")
                    .font(.system(size: 11))
                    .foregroundStyle(Color.primary.opacity(valueOpacity(scheme)))
                    .accessibilityLabel("Pinned")
                    .preference(key: ActionPresenceKey.self, value: ["\(row.id)|pin-glyph"])
            }
            if row.ignored, !showsRowActions(row) {
                Image(systemName: "eye.slash")
                    .font(.system(size: 11))
                    .foregroundStyle(Color.primary.opacity(valueOpacity(scheme)))
                    .accessibilityLabel("Ignored")
                    .preference(key: ActionPresenceKey.self, value: ["\(row.id)|ignored-glyph"])
            }
            revealedActions(row)
                .layoutPriority(1)
            Text(singleLine(row.current))
                .font(.system(size: 11))
                .foregroundStyle(secondaryInk(scheme))
                .monospacedDigit()
                .lineLimit(1)
                .truncationMode(.tail)
                .fixedSize(horizontal: true, vertical: false)
                .layoutPriority(1)
                .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["version-\(row.id)": $0] }
        }
        .padding(.horizontal, 8)
        .frame(height: 34)
        .frame(maxWidth: .infinity, alignment: .leading)
        .environment(\.pressTarget, row.id)
        .contentShape(Rectangle())
        .simultaneousGesture(pressGesture(row.id))
        .background { if let pressed = store.pointer.plate(row.id) { HoverPlate(pressed: pressed) } }
        .onContinuousHover { phase in hover(phase, id: row.id) }
        .contextMenu { rowMenu(row) }
        .accessibilityElement(children: .contain)
        .accessibilityLabel(row.name)
        .accessibilityValue(rowValue(row))
        .accessibilityActions { rowActions(row) }
    }

    @ViewBuilder
    private func rowMenu(_ row: PanelRow) -> some View {
        ForEach(AppControls.menu(id: row.id, pinned: row.pinned, ignored: row.ignored)) { command in
            Button(command.title) { store.apply(command) }
        }
    }

    func showsRowActions(_ row: PanelRow) -> Bool {
        store.revealsActions(for: row.id)
    }

    private func pressGesture(_ id: String) -> some Gesture {
        LongPressGesture(minimumDuration: 0, maximumDistance: 40)
            .sequenced(before: DragGesture(minimumDistance: 0))
            .onChanged { value in
                switch value {
                case .first(true), .second(true, _):
                    store.pointerPressed(id, down: true)
                case .first(false), .second(false, _):
                    break
                }
            }
            .onEnded { _ in
                store.pointerPressed(id, down: false)
            }
    }

    private func hover(_ phase: HoverPhase, id: String) {
        switch phase {
        case .active(let location):
            store.pointerMoved(over: id, at: location)
        case .ended:
            store.pointerEnded(id)
        }
    }
}

struct PanelIconButton: View {
    @ObservedObject var store: PanelStore
    var id: String
    var symbol: String
    var label: String
    var disabled = false
    var action: () -> Void
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(Color.primary.opacity(disabled ? 0.35 : valueOpacity(scheme)))
                .frame(width: 30, height: 30)
                .background { if let pressed = store.pointer.plate(id) { HoverPlate(pressed: pressed) } }
                .contentShape(Rectangle())
        }
        .buttonStyle(PanelPlainStyle())
        .environment(\.pressTarget, id)
        .disabled(disabled)
        .accessibilityLabel(label)
        .anchorPreference(key: PanelFrameKey.self, value: .bounds) { ["glyph-\(id)": $0] }
        .onContinuousHover { phase in
            switch phase {
            case .active(let location):
                store.pointerMoved(over: id, at: location)
            case .ended:
                store.pointerEnded(id)
            }
        }
    }
}

struct PanelPlainStyle: ButtonStyle {
    @Environment(\.panelPress) private var panelPress
    @Environment(\.pressTarget) private var pressTarget

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .onChange(of: configuration.isPressed) { _, down in
                let id = pressTarget
                let press = panelPress
                DispatchQueue.main.async {
                    press(id, down)
                }
            }
    }
}

struct ProgressRing: View {
    var progress: Double?
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        ZStack {
            Circle().stroke(Color.primary.opacity(0.12), lineWidth: 2.5)
            Circle()
                .trim(from: 0, to: progress ?? 0.3)
                .stroke(Solid.accent(scheme), style: StrokeStyle(lineWidth: 2.5, lineCap: .round))
                .rotationEffect(.degrees(-90))
        }
        .frame(width: 17, height: 17)
        .accessibilityLabel("Updating")
        .accessibilityValue(progress.map { "\(Int($0 * 100)) percent" } ?? "Updating")
    }
}

struct ProgressLine: View {
    var value: Double
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        GeometryReader { proxy in
            ZStack(alignment: .leading) {
                Capsule().fill(Color.primary.opacity(0.08))
                Capsule()
                    .fill(Solid.accent(scheme))
                    .frame(width: max(4, proxy.size.width * min(1, max(0, value))))
            }
        }
        .frame(height: 4)
        .padding(.horizontal, 6)
        .accessibilityElement()
        .accessibilityLabel("Progress")
        .accessibilityValue("\(Int(min(1, max(0, value)) * 100)) percent")
    }
}

struct PanelChrome: ViewModifier {
    var listsExpanded: Bool
    @Environment(\.colorScheme) private var scheme
    @Environment(\.colorSchemeContrast) private var contrast
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: Metrics.panelRadius, style: .continuous)
        filled(content, shape: shape)
            .mask(shape)
            .overlay {
                if contrast == .increased {
                    shape.strokeBorder(Color.primary, lineWidth: 1)
                }
            }
    }

    private func underlaid<S: InsettableShape>(_ content: Content, shape: S) -> some View {
        let glass: Glass = scheme == .dark ? .regular : panelGlass(scheme: scheme, listsExpanded: listsExpanded)
        let underlay = scheme == .dark ? PanelFit.darkUnderlay : 0
        return content
            .background {
                if underlay > 0 {
                    shape.fill(Color.black.opacity(underlay))
                        .allowsHitTesting(false)
                }
            }
            .background {
                shape.fill(Color.clear)
                    .glassEffect(glass, in: shape)
                    .wrappedInGlassContainer()
            }
    }

    @ViewBuilder
    private func filled<S: InsettableShape>(_ content: Content, shape: S) -> some View {
        if reduceTransparency {
            content.background(Color(nsColor: .windowBackgroundColor), in: shape)
        } else {
            underlaid(content, shape: shape)
        }
    }
}

extension View {
    func wrappedInGlassContainer() -> some View { GlassEffectContainer { self } }
}
