import PersonaWire
import SwiftUI

// Persona Year in Review (iOS / iPadOS / Designed-for-iPad macOS): warm archival paper & charcoal editorial sheet
// with dual-appearance cartoon hero (`AnnualReviewHero`), interactive 12-month rhythm chart, multi-dimensional
// breakdowns, and one-tap standalone annual letter creation.

// MARK: - Root Isolated Auto-Presentation Driver (P5)

/// Isolated zero-size background driver mounted in `RootView` so connection/sheet transitions never redraw `RootView`.
struct AnnualReviewPresentationDriver: View {
    @Environment(AppModel.self) private var model
    var coordinator: AnnualReviewCoordinator = .shared

    private var eligible: Bool {
        model.isPaired && model.pairingEngineMachine == nil && !model.showsChecklist && model.extensionOpen == nil
    }

    private var triggerKey: String {
        guard eligible, model.connection.shown == .online, let group = model.hub?.group else { return "" }
        return "\(group)|\(model.hubHellos)"
    }

    var body: some View {
        @Bindable var coordinator = coordinator
        Color.clear
            .frame(width: Theme.Size.nonvisualProbe, height: Theme.Size.nonvisualProbe)
            .allowsHitTesting(false)
            .accessibilityHidden(true)
            .task(id: triggerKey) {
                guard !triggerKey.isEmpty else { return }
                await coordinator.checkAutoShow(in: model)
            }
            #if DEBUG
            .task {
                guard UserDefaults.standard.bool(forKey: "showAnnualReview") else { return }
                if let api = model.api, let review = await api.usageAnnualReview() {
                    coordinator.present(review)
                }
            }
            #endif
            .sheet(
                item: $coordinator.presentedReview,
                onDismiss: { coordinator.handleSheetDismissed(in: model) }
            ) { review in
                AnnualReviewSheet(review: review, coordinator: coordinator)
                    .presentationSizing(.page)
                    .id(model.look)
            }
    }
}

// MARK: - Re-Entry Banner for Token Usage / Resources

/// Lightweight warm-paper re-entry banner shown in `TokenUsageContent` while inside the annual review window with usage.
struct AnnualReviewBannerCard: View {
    let review: AnnualReview
    let expand: () -> Void

    var body: some View {
        let yearText = String(review.year)
        let shape = RoundedRectangle(cornerRadius: Theme.AnnualReview.innerRadius, style: .continuous)
        Button(action: expand) {
            HStack(spacing: Theme.Space.m) {
                Image("AnnualReviewHero")
                    .resizable()
                    .scaledToFill()
                    .frame(
                        width: Theme.AnnualReview.bannerThumbWidth,
                        height: Theme.AnnualReview.bannerThumbHeight,
                        alignment: .trailing
                    )
                    .clipShape(RoundedRectangle(cornerRadius: Theme.Radius.control, style: .continuous))
                    .accessibilityHidden(true)

                VStack(alignment: .leading, spacing: Theme.Space.xxs) {
                    HStack(spacing: Theme.Space.xs) {
                        ThemedIcon(Theme.Icon.persona)
                            .font(Theme.Font.labelStrong)
                            .foregroundStyle(Theme.AnnualReview.accentWarm)
                        Text(
                            "\(yearText) Year in Review",
                            comment: "Annual review re-entry banner title on Token Usage page"
                        )
                        .font(Theme.Font.bodyStrong)
                        .foregroundStyle(Theme.AnnualReview.inkPrimary)
                        .lineLimit(1)
                    }
                    Text(
                        "\(TokenFormat.count(review.totalTokens)) tokens · \(review.activeDays) active days",
                        comment: "Annual review re-entry banner subtitle showing total tokens and active days"
                    )
                    .font(Theme.Font.caption.monospacedDigit())
                    .foregroundStyle(Theme.AnnualReview.inkSecondary)
                    .lineLimit(1)
                }

                Spacer(minLength: Theme.Space.xs)

                HStack(spacing: Theme.Space.xs) {
                    Text("Open [Annual Review]", comment: "Button label to reopen the annual review sheet")
                        .font(Theme.Font.labelStrong)
                        .lineLimit(1)
                    ThemedIcon(Theme.Icon.disclosure)
                        .font(Theme.Font.labelStrong)
                }
                .foregroundStyle(Theme.AnnualReview.accentWarm)
                .padding(.horizontal, Theme.Space.m)
                .padding(.vertical, Theme.Space.sm)
                .background(Theme.AnnualReview.accentWarmSoft, in: Capsule())
            }
            .padding(Theme.Space.m)
            .background(Theme.AnnualReview.letterSurface, in: shape)
            .overlay(shape.strokeBorder(Theme.AnnualReview.letterBorder, lineWidth: Theme.AnnualReview.hairline))
            .contentShape(shape)
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("annual-review-banner")
        .accessibilityHint(String(localized: "Opens your Year in Review summary and annual letter"))
    }
}

// MARK: - Annual Review Editorial Sheet

struct AnnualReviewSheet: View {
    let review: AnnualReview
    @Bindable var coordinator: AnnualReviewCoordinator

    @Environment(AppModel.self) private var model
    @Environment(\.horizontalSizeClass) private var sizeClass

    @State private var presentation: AnnualReviewPresentation
    @State private var selectedMonth: Int?
    @State private var monthChartWidth: CGFloat = 0
    @State private var promptExpanded = false
    @State private var promptText: String

    init(review: AnnualReview, coordinator: AnnualReviewCoordinator) {
        self.review = review
        self.coordinator = coordinator
        let initial = AnnualReviewPresentation(review: review)
        _presentation = State(initialValue: initial)
        _selectedMonth = State(initialValue: initial.peakMonthNumber)
        _promptText = State(initialValue: AnnualReviewPrompt.defaultPrompt(for: review.year))
    }

    private var isRegular: Bool { sizeClass == .regular }
    private var defaultPrompt: String { AnnualReviewPrompt.defaultPrompt(for: review.year) }
    private var isPromptEdited: Bool { promptText != defaultPrompt }

    private var inspectedMonth: AnnualReviewPresentation.MonthBar? {
        if let selectedMonth, let match = presentation.months.first(where: { $0.month == selectedMonth }) {
            return match
        }
        if let peak = presentation.peakMonthNumber,
           let match = presentation.months.first(where: { $0.month == peak }) {
            return match
        }
        return presentation.months.last
    }

    private func dismiss() {
        coordinator.dismiss(in: model)
    }

    private func toggleExpanded() {
        withAnimation(Theme.Motion.standard) {
            promptExpanded.toggle()
        }
    }

    private func restore() {
        promptText = defaultPrompt
    }

    private func sendMessage() {
        Task {
            await coordinator.sendLetter(prompt: promptText, review: review, in: model)
        }
    }

    private func selectMonth(atX x: CGFloat) {
        guard let idx = AnnualReviewPresentation.monthIndex(
            atX: Double(x),
            totalWidth: Double(monthChartWidth),
            count: presentation.months.count
        ) else { return }
        let target = presentation.months[idx].month
        withAnimation(Theme.Motion.standard) {
            selectedMonth = target
        }
    }

    private func stepSelectedMonth(by delta: Int) {
        guard !presentation.months.isEmpty else { return }
        let current = inspectedMonth?.month ?? presentation.months.first?.month ?? 1
        let next = min(max(current + delta, 1), presentation.months.count)
        withAnimation(Theme.Motion.standard) {
            selectedMonth = next
        }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: Theme.Space.xl) {
                    heroCard
                    rhythmTrioCard
                    monthlyRhythmCard
                    breakdownsSection
                    annualLetterCard
                }
                .padding(.horizontal, isRegular ? Theme.Space.xl : Theme.Space.l)
                .padding(.vertical, Theme.Space.l)
                .frame(maxWidth: Theme.AnnualReview.sheetMaxWidth)
                .frame(maxWidth: .infinity)
            }
            .background(Theme.AnnualReview.canvas.ignoresSafeArea())
            .navigationTitle(
                String(
                    localized: "\(presentation.yearText) Year in Review",
                    comment: "Annual review sheet navigation bar title"
                )
            )
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(role: .cancel, action: dismiss) {
                        ThemedIcon(Theme.Icon.close)
                            .font(Theme.Font.bodyStrong)
                            .foregroundStyle(Theme.AnnualReview.inkSecondary)
                    }
                    .accessibilityLabel(String(localized: "Close"))
                    .accessibilityIdentifier("annual-review-close")
                }
            }
        }
        .onChange(of: review) { _, fresh in
            let rebuilt = AnnualReviewPresentation(review: fresh)
            presentation = rebuilt
            selectedMonth = rebuilt.peakMonthNumber
            promptText = AnnualReviewPrompt.defaultPrompt(for: fresh.year)
        }
    }

    // MARK: 1. Hero Card (16:9 Cartoon Illustration + Editorial Left Scrim)

    private var heroCard: some View {
        let shape = RoundedRectangle(cornerRadius: Theme.AnnualReview.cardRadius, style: .continuous)
        return VStack(alignment: .leading, spacing: Theme.Space.flush) {
            ZStack(alignment: .leading) {
                Image("AnnualReviewHero")
                    .resizable()
                    .scaledToFill()
                    .frame(
                        minHeight: isRegular
                            ? Theme.AnnualReview.heroMinHeightRegular
                            : Theme.AnnualReview.heroMinHeightCompact,
                        alignment: .trailing
                    )
                    .frame(maxWidth: .infinity)
                    .aspectRatio(Theme.AnnualReview.heroAspectRatio, contentMode: .fill)
                    .clipped()
                    .accessibilityHidden(true)

                LinearGradient(
                    stops: [
                        .init(color: Theme.AnnualReview.heroScrim, location: 0.0),
                        .init(color: Theme.AnnualReview.heroScrim.opacity(Theme.AnnualReview.heroScrimMidOpacity), location: 0.44),
                        .init(color: Theme.AnnualReview.heroScrim.opacity(Theme.AnnualReview.heroScrimTrailOpacity), location: 0.68),
                    ],
                    startPoint: .leading,
                    endPoint: .trailing
                )
                .accessibilityHidden(true)

                VStack(alignment: .leading, spacing: Theme.Space.s) {
                    HStack(spacing: Theme.Space.xs) {
                        ThemedIcon(Theme.Icon.persona)
                            .font(Theme.Font.labelStrong)
                        Text(
                            "\(presentation.yearText) · Persona",
                            comment: "Annual review hero badge displaying the reviewed year"
                        )
                        .font(Theme.Font.labelStrong)
                        .lineLimit(1)
                    }
                    .foregroundStyle(Theme.AnnualReview.accentWarm)
                    .padding(.horizontal, Theme.Space.m)
                    .padding(.vertical, Theme.Space.xs)
                    .background(Theme.AnnualReview.accentWarmSoft, in: Capsule())

                    Spacer(minLength: Theme.Space.s)

                    VStack(alignment: .leading, spacing: Theme.Space.xxs) {
                        Text(
                            "Total Tokens [Annual Review]",
                            comment: "Annual review hero caption above total yearly tokens"
                        )
                        .font(Theme.Font.captionStrong)
                        .foregroundStyle(Theme.AnnualReview.inkSecondary)

                        Text(presentation.totalText)
                            .font(Theme.Font.presentation.monospacedDigit())
                            .foregroundStyle(Theme.AnnualReview.inkPrimary)
                            .lineLimit(1)
                            .minimumScaleFactor(0.65)

                        Text(
                            "A year of thinking together",
                            comment: "Annual review hero warm editorial subtitle"
                        )
                        .font(Theme.Font.secondary)
                        .foregroundStyle(Theme.AnnualReview.inkSecondary)
                        .lineLimit(2)
                    }
                }
                .padding(isRegular ? Theme.Space.xl : Theme.Space.l)
                .frame(maxWidth: .infinity, alignment: .leading)
            }

            VStack(alignment: .leading, spacing: Theme.Space.m) {
                tokenCompositionRibbon
                tokenCompositionLegend
            }
            .padding(Theme.Space.l)
            .background(Theme.AnnualReview.cardSurface)
        }
        .clipShape(shape)
        .overlay(shape.strokeBorder(Theme.AnnualReview.cardBorder, lineWidth: Theme.AnnualReview.hairline))
        .shadow(
            color: Theme.AnnualReview.cardShadow,
            radius: Theme.AnnualReview.shadowRadius,
            y: Theme.AnnualReview.shadowY
        )
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("annual-review-hero")
    }

    private var tokenCompositionRibbon: some View {
        MeterBar(
            parts: presentation.kindShares.map {
                MeterBar.Part(share: $0.share, color: UsageColor.of($0.kind))
            },
            thickness: Theme.AnnualReview.ribbonHeight
        )
        .accessibilityHidden(true)
    }

    private var tokenCompositionLegend: some View {
        let columns = [GridItem(.adaptive(minimum: Theme.Size.box140), spacing: Theme.Space.l)]
        return LazyVGrid(columns: columns, alignment: .leading, spacing: Theme.Space.s) {
            ForEach(presentation.kindShares) { item in
                HStack(spacing: Theme.Space.xs) {
                    Circle()
                        .fill(UsageColor.of(item.kind))
                        .scaledFrame(width: Theme.Size.dotS, height: Theme.Size.dotS)
                    Text(item.kind.title)
                        .font(Theme.Font.caption)
                        .foregroundStyle(Theme.AnnualReview.inkSecondary)
                        .lineLimit(1)
                    Spacer(minLength: Theme.Space.xs)
                    Text(item.countText)
                        .font(Theme.Font.captionStrong.monospacedDigit())
                        .foregroundStyle(Theme.AnnualReview.inkPrimary)
                        .lineLimit(1)
                }
                .accessibilityElement(children: .combine)
            }
        }
    }

    // MARK: 2. Core Rhythm Trio Card

    private var rhythmTrioCard: some View {
        let columns = Array(
            repeating: GridItem(.flexible(), spacing: Theme.Space.m),
            count: 3
        )
        return ViewThatFits(in: .horizontal) {
            LazyVGrid(columns: columns, spacing: Theme.Space.m) {
                trioTiles
            }
            VStack(spacing: Theme.Space.m) {
                trioTiles
            }
        }
    }

    @ViewBuilder
    private var trioTiles: some View {
        rhythmMetricTile(
            icon: Theme.Icon.calendarView,
            iconColor: Theme.AnnualReview.accentWarm,
            iconBg: Theme.AnnualReview.accentWarmSoft,
            label: String(localized: "Active Days [Annual Review]", comment: "Annual review metric card title for active days"),
            value: String(presentation.activeDays),
            footnote: String(localized: "days with Persona", comment: "Annual review active days unit subtitle")
        )
        rhythmMetricTile(
            icon: Theme.Icon.healthTrends,
            iconColor: Theme.AnnualReview.goldAccent,
            iconBg: Theme.AnnualReview.goldSoft,
            label: String(localized: "Longest Streak [Annual Review]", comment: "Annual review metric card title for longest streak"),
            value: String(presentation.longestStreakDays),
            footnote: String(localized: "days in a row", comment: "Annual review longest streak unit subtitle")
        )
        rhythmMetricTile(
            icon: Theme.Icon.starredMessageFilled,
            iconColor: Theme.AnnualReview.accentWarm,
            iconBg: Theme.AnnualReview.accentWarmSoft,
            label: String(localized: "Peak Day [Annual Review]", comment: "Annual review metric card title for highest-token day"),
            value: presentation.peakDayDateText ?? "—",
            footnote: presentation.peakDayTokensText.map {
                String(localized: "\($0) tokens", comment: "Annual review peak day token count subtitle")
            } ?? String(localized: "No peak recorded", comment: "Annual review fallback when no peak day exists")
        )
    }

    private func rhythmMetricTile(
        icon: String,
        iconColor: Color,
        iconBg: Color,
        label: String,
        value: String,
        footnote: String
    ) -> some View {
        let shape = RoundedRectangle(cornerRadius: Theme.AnnualReview.innerRadius, style: .continuous)
        return VStack(alignment: .leading, spacing: Theme.Space.s) {
            ThemedIcon(icon)
                .font(Theme.Font.captionStrong)
                .foregroundStyle(iconColor)
                .scaledFrame(width: Theme.Size.wellXS, height: Theme.Size.wellXS)
                .background(iconBg, in: Circle())
                .accessibilityHidden(true)

            Text(label)
                .font(Theme.Font.caption)
                .foregroundStyle(Theme.AnnualReview.inkSecondary)
                .lineLimit(1)
                .minimumScaleFactor(0.85)

            Text(value)
                .font(Theme.Font.title.monospacedDigit())
                .foregroundStyle(Theme.AnnualReview.inkPrimary)
                .lineLimit(1)
                .minimumScaleFactor(0.75)

            Text(footnote)
                .font(Theme.Font.label.monospacedDigit())
                .foregroundStyle(Theme.AnnualReview.inkSecondary)
                .lineLimit(1)
                .minimumScaleFactor(0.85)
        }
        .padding(Theme.Space.m)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.AnnualReview.cardSurface, in: shape)
        .overlay(shape.strokeBorder(Theme.AnnualReview.cardBorder, lineWidth: Theme.AnnualReview.hairline))
        .accessibilityElement(children: .combine)
    }

    // MARK: 3. 12-Month Rhythm Chart

    private var monthlyRhythmCard: some View {
        editorialCard(
            title: String(localized: "Monthly Rhythm [Annual Review]", comment: "Annual review 12-month bar chart section title"),
            subtitle: String(localized: "Tap or hover any month to inspect its tokens", comment: "Annual review 12-month chart hint")
        ) {
            VStack(alignment: .leading, spacing: Theme.Space.m) {
                if let month = inspectedMonth {
                    HStack(alignment: .firstTextBaseline, spacing: Theme.Space.s) {
                        Text(month.fullLabel)
                            .font(Theme.Font.heading)
                            .foregroundStyle(Theme.AnnualReview.inkPrimary)
                        if month.isPeak {
                            Text("Peak [Annual Review]", comment: "Badge labeling the busiest month in the annual review")
                                .font(Theme.Font.labelStrong)
                                .foregroundStyle(Theme.AnnualReview.accentWarm)
                                .padding(.horizontal, Theme.Space.s)
                                .padding(.vertical, Theme.Space.xxs)
                                .background(Theme.AnnualReview.accentWarmSoft, in: Capsule())
                        }
                        Spacer(minLength: Theme.Space.s)
                        Text(
                            "\(month.totalText) tokens",
                            comment: "Annual review selected month token count"
                        )
                        .font(Theme.Font.bodyStrong.monospacedDigit())
                        .foregroundStyle(month.isPeak ? Theme.AnnualReview.accentWarm : Theme.AnnualReview.inkPrimary)
                    }
                    if month.totalTokens > 0 {
                        Text(month.breakdownText)
                            .font(Theme.Font.label.monospacedDigit())
                            .foregroundStyle(Theme.AnnualReview.inkSecondary)
                            .lineLimit(2)
                    }
                }

                HStack(alignment: .bottom, spacing: Theme.Space.xs) {
                    ForEach(presentation.months) { item in
                        monthBarColumn(item)
                    }
                }
                .contentShape(Rectangle())
                .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width in
                    if width.isFinite, width > 0 { monthChartWidth = width }
                }
                .onTapGesture(coordinateSpace: .local) { point in
                    selectMonth(atX: point.x)
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(
                    String(localized: "Monthly Rhythm [Annual Review]", comment: "Annual review 12-month bar chart section title")
                )
                .accessibilityValue(
                    inspectedMonth.map {
                        "\($0.fullLabel), \(String(localized: "\($0.totalText) tokens", comment: "Annual review selected month token count"))"
                    } ?? ""
                )
                .accessibilityAdjustableAction { direction in
                    switch direction {
                    case .increment: stepSelectedMonth(by: 1)
                    case .decrement: stepSelectedMonth(by: -1)
                    @unknown default: break
                    }
                }
                .padding(.top, Theme.Space.xs)
            }
        }
    }

    private func monthBarColumn(_ item: AnnualReviewPresentation.MonthBar) -> some View {
        let isSelected = inspectedMonth?.month == item.month
        let barColor: Color = if item.isPeak {
            Theme.AnnualReview.accentWarm
        } else if isSelected {
            Theme.AnnualReview.barSelected
        } else {
            Theme.AnnualReview.barRest
        }
        let barShape = RoundedRectangle(cornerRadius: Theme.AnnualReview.monthBarRadius, style: .continuous)
        let usableHeight = Theme.AnnualReview.monthChartHeight - Theme.AnnualReview.monthBarMinHeight
        let barHeight = item.totalTokens > 0
            ? Theme.AnnualReview.monthBarMinHeight + CGFloat(item.heightFraction) * usableHeight
            : Theme.AnnualReview.monthBarMinHeight

        return VStack(spacing: Theme.Space.sm) {
            ZStack(alignment: .bottom) {
                Capsule()
                    .fill(Theme.AnnualReview.barTrack)
                    .frame(maxWidth: .infinity)
                    .frame(height: Theme.AnnualReview.monthChartHeight)

                barShape
                    .fill(
                        LinearGradient(
                            colors: [barColor, barColor.opacity(isSelected || item.isPeak ? 0.82 : 0.65)],
                            startPoint: .top,
                            endPoint: .bottom
                        )
                    )
                    .frame(maxWidth: .infinity)
                    .frame(height: barHeight)
            }

            Text(item.shortLabel)
                .font(isSelected || item.isPeak ? Theme.Font.labelStrong : Theme.Font.label)
                .foregroundStyle(
                    item.isPeak
                        ? Theme.AnnualReview.accentWarm
                        : (isSelected ? Theme.AnnualReview.inkPrimary : Theme.AnnualReview.inkSecondary)
                )
                .lineLimit(1)
                .minimumScaleFactor(0.7)
        }
        .contentShape(Rectangle())
        .onHover { hovering in
            if hovering {
                selectedMonth = item.month
            }
        }
    }

    // MARK: 4. Multi-Dimensional Breakdowns

    @ViewBuilder
    private var breakdownsSection: some View {
        let hasAny = !presentation.agents.isEmpty
            || !presentation.machines.isEmpty
            || !presentation.models.isEmpty
            || !presentation.projects.isEmpty

        if hasAny {
            let columns = Array(
                repeating: GridItem(.flexible(), spacing: Theme.Space.l, alignment: .top),
                count: isRegular ? 2 : 1
            )
            LazyVGrid(columns: columns, spacing: Theme.Space.l) {
                if !presentation.agents.isEmpty {
                    breakdownCard(
                        title: String(localized: "Top Agents & Harnesses", comment: "Annual review breakdown card title for agents"),
                        icon: Theme.Icon.ai,
                        rows: presentation.agents,
                        tint: Theme.AnnualReview.accentWarm
                    )
                }
                if !presentation.machines.isEmpty {
                    breakdownCard(
                        title: String(localized: "Top Computers", comment: "Annual review breakdown card title for machines"),
                        icon: Theme.Icon.machines,
                        rows: presentation.machines,
                        tint: UsageColor.input
                    )
                }
                if !presentation.models.isEmpty {
                    breakdownCard(
                        title: String(localized: "Top Models", comment: "Annual review breakdown card title for AI models"),
                        icon: Theme.Icon.cpu,
                        rows: presentation.models,
                        tint: UsageColor.cacheWrite
                    )
                }
                if !presentation.projects.isEmpty {
                    breakdownCard(
                        title: String(localized: "Top Projects", comment: "Annual review breakdown card title for projects"),
                        icon: Theme.Icon.folder,
                        rows: presentation.projects,
                        tint: UsageColor.cacheRead
                    )
                }
            }
        }
    }

    private func breakdownCard(
        title: String,
        icon: String,
        rows: [AnnualReviewPresentation.BreakdownRow],
        tint: Color
    ) -> some View {
        editorialCard(title: title, icon: icon) {
            VStack(alignment: .leading, spacing: Theme.Space.m) {
                ForEach(rows) { row in
                    VStack(alignment: .leading, spacing: Theme.Space.xs) {
                        HStack(spacing: Theme.Space.s) {
                            if let agentKind = row.agentKind {
                                AgentMark(kind: agentKind)
                                    .accessibilityHidden(true)
                            } else if let projectKind = row.projectKind {
                                ThemedIcon(TokenProjectText.icon(projectKind))
                                    .font(Theme.Font.caption)
                                    .foregroundStyle(Theme.AnnualReview.inkSecondary)
                                    .accessibilityHidden(true)
                            }
                            Text(row.title)
                                .font(Theme.Font.secondaryStrong)
                                .foregroundStyle(Theme.AnnualReview.inkPrimary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                            Spacer(minLength: Theme.Space.s)
                            Text("\(row.countText) · \(row.shareText)")
                                .font(Theme.Font.caption.monospacedDigit())
                                .foregroundStyle(Theme.AnnualReview.inkSecondary)
                                .lineLimit(1)
                                .fixedSize()
                                .layoutPriority(1)
                        }
                        GeometryReader { proxy in
                            let filledWidth = max(
                                Theme.AnnualReview.progressBarHeight,
                                proxy.size.width * CGFloat(min(max(row.barFraction, 0), 1))
                            )
                            ZStack(alignment: .leading) {
                                Capsule()
                                    .fill(Theme.AnnualReview.barTrack)
                                Capsule()
                                    .fill(
                                        LinearGradient(
                                            colors: [tint, tint.opacity(0.68)],
                                            startPoint: .leading,
                                            endPoint: .trailing
                                        )
                                    )
                                    .frame(width: filledWidth)
                            }
                        }
                        .frame(height: Theme.AnnualReview.progressBarHeight)
                    }
                    .accessibilityElement(children: .combine)
                }
            }
        }
    }

    // MARK: 5. Annual Letter Stationery Card

    private var annualLetterCard: some View {
        let shape = RoundedRectangle(cornerRadius: Theme.AnnualReview.cardRadius, style: .continuous)
        let editorShape = RoundedRectangle(cornerRadius: Theme.AnnualReview.innerRadius, style: .continuous)

        return VStack(alignment: .leading, spacing: Theme.Space.l) {
            HStack(alignment: .top, spacing: Theme.Space.m) {
                ThemedIcon(Theme.Icon.mail)
                    .font(Theme.Font.heading)
                    .foregroundStyle(Theme.AnnualReview.accentWarm)
                    .scaledFrame(width: Theme.Size.wellL, height: Theme.Size.wellL)
                    .background(Theme.AnnualReview.accentWarmSoft, in: Circle())
                    .accessibilityHidden(true)

                VStack(alignment: .leading, spacing: Theme.Space.xs) {
                    Text(
                        "A Letter for \(presentation.yearText)",
                        comment: "Annual review letter stationery section title"
                    )
                    .font(Theme.Font.title)
                    .foregroundStyle(Theme.AnnualReview.inkPrimary)

                    Text(
                        "Invite Persona to look back across your whole year and write you an honest, personal letter in a fresh conversation.",
                        comment: "Annual review letter stationery description"
                    )
                    .font(Theme.Font.secondary)
                    .foregroundStyle(Theme.AnnualReview.inkSecondary)
                    .lineHeight(.secondary)
                }
            }

            VStack(alignment: .leading, spacing: Theme.Space.s) {
                Button(action: toggleExpanded) {
                    HStack(spacing: Theme.Space.s) {
                        Text(
                            "Preview or edit letter prompt",
                            comment: "Annual review collapsible toggle to inspect or customize the letter prompt"
                        )
                        .font(Theme.Font.secondaryStrong)
                        .foregroundStyle(Theme.AnnualReview.inkPrimary)
                        .lineLimit(1)
                        Spacer(minLength: Theme.Space.s)
                        ThemedIcon(promptExpanded ? Theme.Icon.collapse : Theme.Icon.expand)
                            .font(Theme.Font.captionStrong)
                            .foregroundStyle(Theme.AnnualReview.inkSecondary)
                    }
                    .padding(.vertical, Theme.Space.xs)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("annual-review-prompt-toggle")

                if promptExpanded {
                    VStack(alignment: .leading, spacing: Theme.Space.s) {
                        TextEditor(text: $promptText)
                            .font(Theme.Font.secondary)
                            .foregroundStyle(Theme.AnnualReview.inkPrimary)
                            .scrollContentBackground(.hidden)
                            .frame(minHeight: Theme.AnnualReview.letterEditorMinHeight)
                            .padding(Theme.Space.m)
                            .background(Theme.AnnualReview.editorSurface, in: editorShape)
                            .overlay(
                                editorShape.strokeBorder(
                                    Theme.AnnualReview.letterBorder,
                                    lineWidth: Theme.AnnualReview.hairline
                                )
                            )
                            .accessibilityIdentifier("annual-review-prompt-editor")

                        if isPromptEdited {
                            HStack {
                                Spacer()
                                Button(action: restore) {
                                    Label {
                                        Text("Reset to default", comment: "Annual review button to restore default letter prompt")
                                            .lineLimit(1)
                                    } icon: {
                                        ThemedIcon(Theme.Icon.undo)
                                    }
                                    .font(Theme.Font.captionStrong)
                                    .foregroundStyle(Theme.AnnualReview.accentWarm)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                    .transition(.opacity)
                }
            }

            if let sendError = coordinator.sendError {
                HStack(spacing: Theme.Space.s) {
                    ThemedIcon(Theme.Icon.error)
                        .foregroundStyle(Theme.danger)
                    Text(sendError)
                        .font(Theme.Font.caption)
                        .foregroundStyle(Theme.danger)
                }
            }

            Button(action: sendMessage) {
                HStack(spacing: Theme.Space.s) {
                    if coordinator.isSendingLetter {
                        ProgressView()
                            .controlSize(.small)
                    } else {
                        ThemedIcon(Theme.Icon.sendMail)
                    }
                    Text(
                        "Ask Persona to Write My \(presentation.yearText) Letter",
                        comment: "Annual review primary action button to send the annual letter prompt in a new conversation"
                    )
                    .font(Theme.Font.bodyStrong)
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)
                }
                .frame(maxWidth: .infinity)
            }
            .themedButton(prominent: true)
            .controlSize(.large)
            .tint(Theme.AnnualReview.accentWarm)
            .disabled(coordinator.isSendingLetter || promptText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            .accessibilityIdentifier("annual-review-send-letter")
        }
        .padding(isRegular ? Theme.Space.xl : Theme.Space.l)
        .background(Theme.AnnualReview.letterSurface, in: shape)
        .overlay(shape.strokeBorder(Theme.AnnualReview.letterBorder, lineWidth: Theme.AnnualReview.hairline))
        .shadow(
            color: Theme.AnnualReview.cardShadow,
            radius: Theme.AnnualReview.shadowRadius,
            y: Theme.AnnualReview.shadowY
        )
    }

    // MARK: Shared Card Chrome

    private func editorialCard<Content: View>(
        title: String,
        subtitle: String? = nil,
        icon: String? = nil,
        @ViewBuilder content: () -> Content
    ) -> some View {
        let shape = RoundedRectangle(cornerRadius: Theme.AnnualReview.cardRadius, style: .continuous)
        return VStack(alignment: .leading, spacing: Theme.Space.m) {
            VStack(alignment: .leading, spacing: Theme.Space.xxs) {
                HStack(spacing: Theme.Space.s) {
                    if let icon {
                        ThemedIcon(icon)
                            .font(Theme.Font.captionStrong)
                            .foregroundStyle(Theme.AnnualReview.accentWarm)
                            .accessibilityHidden(true)
                    }
                    Text(title)
                        .font(Theme.Font.heading)
                        .foregroundStyle(Theme.AnnualReview.inkPrimary)
                        .accessibilityAddTraits(.isHeader)
                }
                if let subtitle {
                    Text(subtitle)
                        .font(Theme.Font.caption)
                        .foregroundStyle(Theme.AnnualReview.inkSecondary)
                }
            }
            content()
        }
        .padding(Theme.Space.l)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.AnnualReview.cardSurface, in: shape)
        .overlay(shape.strokeBorder(Theme.AnnualReview.cardBorder, lineWidth: Theme.AnnualReview.hairline))
    }
}
