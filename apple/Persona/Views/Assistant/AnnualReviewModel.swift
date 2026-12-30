import Foundation
import Observation
import PersonaWire

// Persona Year in Review (annual usage summary and annual letter, #50668 / #50694):
// Precomputes all formatted display values once per `AnnualReview` payload (P4) and coordinates once-per-year
// automatic presentation, cross-device `seen_year` persistence, and standalone non-main conversation routing.

// MARK: - Annual Letter Prompt

nonisolated enum AnnualReviewPrompt {
    /// Localized default prompt asking Persona to write a personal letter reflecting on the user's entire year across
    /// all harnesses and sessions. Uses plain unformatted year strings ("2026", never "2,026").
    static func defaultPrompt(for year: Int) -> String {
        let y = String(year)
        return String(
            localized: "\(y) is almost over. Please look back across every harness and every session on my machines and write me a letter.\nWe have known each other for a long time, and over this past year you have seen me in many different states.\nAs this year comes to a close, I want to know what you would like to say to me.\nIt can be your observations, understanding, or new discoveries about me—things I may not have noticed myself, or things you want to remind me of, push back on, affirm, or never had the chance to tell me.\nPlease don't try to flatter me, don't comfort me just for the sake of comforting, and don't follow any fixed structure. Please look beyond our recent chats and reflect on the person you have come to know over this whole year.\nWhat to write, how to write it, and how long it should be are entirely up to you.\nI want to read a genuine letter written for me, belonging to \(y).",
            comment: "Annual review default letter prompt sent to Persona in a new standalone conversation; both placeholders are the four-digit year."
        )
    }
}

// MARK: - Precomputed Presentation Snapshot (P4)

/// Pure, Equatable display projection computed once per `AnnualReview` so SwiftUI `body` only arranges views (P4).
nonisolated struct AnnualReviewPresentation: Equatable, Sendable {
    struct KindShare: Identifiable, Equatable, Sendable {
        var kind: UsageKind
        var share: Double
        var countText: String
        var percentText: String
        var id: String { kind.id }
    }

    struct MonthBar: Identifiable, Equatable, Sendable {
        var month: Int
        var shortLabel: String
        var fullLabel: String
        var totalTokens: Int64
        var totalText: String
        var heightFraction: Double
        var isPeak: Bool
        var breakdownText: String
        var id: Int { month }
    }

    struct BreakdownRow: Identifiable, Equatable, Sendable {
        var id: String
        var title: String
        var countText: String
        var shareText: String
        var barFraction: Double
        var agentKind: AgentKind?
        var projectKind: UsageProjectKind?
    }

    var year: Int
    var yearText: String
    var totalTokens: Int64
    var totalText: String
    var activeDays: Int
    var longestStreakDays: Int
    var peakDayDateText: String?
    var peakDayTokensText: String?
    var kindShares: [KindShare]
    var months: [MonthBar]
    var peakMonthNumber: Int?
    var agents: [BreakdownRow]
    var machines: [BreakdownRow]
    var models: [BreakdownRow]
    var projects: [BreakdownRow]

    init(review: AnnualReview, locale: Locale = .autoupdatingCurrent) {
        year = review.year
        yearText = String(review.year)
        totalTokens = review.totalTokens
        totalText = TokenFormat.count(review.totalTokens)
        activeDays = review.activeDays
        longestStreakDays = review.longestStreakDays

        let cal = TokenCalendarLayout.calendar(locale: locale)
        if let peak = review.peakDay, peak.tokens.totalTokens > 0 {
            if let date = TokenCalendarLayout.date(peak.date, cal) {
                peakDayDateText = date.formatted(
                    Date.FormatStyle(locale: locale, calendar: cal, timeZone: .gmt).month(.abbreviated).day()
                )
            } else {
                peakDayDateText = peak.date
            }
            peakDayTokensText = TokenFormat.count(peak.tokens.totalTokens)
        } else {
            peakDayDateText = nil
            peakDayTokensText = nil
        }

        let totalDouble = Double(max(review.totalTokens, 1))
        let kindOrder: [UsageKind] = [.cacheRead, .input, .output, .cacheWrite]
        kindShares = kindOrder.map { kind in
            let amount = review.total.value(kind)
            let share = Double(amount) / totalDouble
            return KindShare(
                kind: kind,
                share: share,
                countText: TokenFormat.count(amount),
                percentText: TokenProjectText.share(share)
            )
        }

        let calendarMonths = review.calendarMonths
        let maxMonthTokens = Double(max(calendarMonths.map(\.tokens.totalTokens).max() ?? 0, 1))
        let peakMonth = review.peakMonth?.month
        peakMonthNumber = peakMonth

        let shortMonthStyle = Date.FormatStyle(locale: locale, calendar: cal, timeZone: .gmt).month(.narrow)
        let fullMonthStyle = Date.FormatStyle(locale: locale, calendar: cal, timeZone: .gmt).month(.wide)

        months = calendarMonths.map { item in
            let date = cal.date(from: DateComponents(year: review.year, month: item.month, day: 1))
            let shortLabel = date.map { $0.formatted(shortMonthStyle) } ?? String(item.month)
            let fullLabel = date.map { $0.formatted(fullMonthStyle) } ?? String(item.month)
            let fraction = item.tokens.totalTokens > 0 ? Double(item.tokens.totalTokens) / maxMonthTokens : 0
            let breakdown = [UsageKind.input, .output, .cacheRead, .cacheWrite]
                .map { "\($0.title) \(TokenFormat.count(item.tokens.value($0)))" }
                .joined(separator: " · ")
            return MonthBar(
                month: item.month,
                shortLabel: shortLabel,
                fullLabel: fullLabel,
                totalTokens: item.tokens.totalTokens,
                totalText: TokenFormat.count(item.tokens.totalTokens),
                heightFraction: fraction,
                isPeak: peakMonth == item.month && item.tokens.totalTokens > 0,
                breakdownText: breakdown
            )
        }

        let activeAgents = review.agents.filter { $0.tokens.totalTokens > 0 }
        let topAgent = Double(max(activeAgents.map(\.tokens.totalTokens).max() ?? 0, 1))
        agents = activeAgents.map { item in
            let kind = AgentKind(usageAgent: item.agent)
            let title: String
            if let kind {
                title = kind.name
            } else if !item.agent.isEmpty {
                title = item.agent
            } else {
                title = String(
                    localized: "Not Split (Before the Update)",
                    comment: "Token usage page, By Agent: usage the hub kept before it counted each agent apart"
                )
            }
            return BreakdownRow(
                id: item.agent.isEmpty ? "__unsplit__" : item.agent,
                title: title,
                countText: TokenFormat.count(item.tokens.totalTokens),
                shareText: TokenProjectText.share(Double(item.tokens.totalTokens) / totalDouble),
                barFraction: Double(item.tokens.totalTokens) / topAgent,
                agentKind: kind,
                projectKind: nil
            )
        }

        let activeMachines = review.machines.filter { $0.tokens.totalTokens > 0 }
        let topMachine = Double(max(activeMachines.map(\.tokens.totalTokens).max() ?? 0, 1))
        machines = activeMachines.map { item in
            BreakdownRow(
                id: item.id,
                title: item.name.isEmpty ? String(localized: "Removed Computer") : item.name,
                countText: TokenFormat.count(item.tokens.totalTokens),
                shareText: TokenProjectText.share(Double(item.tokens.totalTokens) / totalDouble),
                barFraction: Double(item.tokens.totalTokens) / topMachine,
                agentKind: nil,
                projectKind: nil
            )
        }

        let activeModels = review.models.filter { $0.tokens.totalTokens > 0 }
        let topModel = Double(max(activeModels.map(\.tokens.totalTokens).max() ?? 0, 1))
        models = activeModels.map { item in
            BreakdownRow(
                id: item.model,
                title: item.model,
                countText: TokenFormat.count(item.tokens.totalTokens),
                shareText: TokenProjectText.share(Double(item.tokens.totalTokens) / totalDouble),
                barFraction: Double(item.tokens.totalTokens) / topModel,
                agentKind: nil,
                projectKind: nil
            )
        }

        let activeProjects = review.projects.filter { $0.tokens.totalTokens > 0 }
        let topProject = Double(max(activeProjects.map(\.tokens.totalTokens).max() ?? 0, 1))
        projects = activeProjects.map { item in
            let title = Self.projectTitle(kind: item.kind, name: item.name)
            return BreakdownRow(
                id: item.key,
                title: title,
                countText: TokenFormat.count(item.tokens.totalTokens),
                shareText: TokenProjectText.share(Double(item.tokens.totalTokens) / totalDouble),
                barFraction: Double(item.tokens.totalTokens) / topProject,
                agentKind: nil,
                projectKind: item.kind
            )
        }
    }

    static func projectTitle(kind: UsageProjectKind, name: String) -> String {
        switch kind {
        case .home:
            String(localized: "Home Folder [Token Project]", comment: "Token usage by project: sessions started in the home folder itself")
        case .temp:
            String(localized: "Temporary Folders", comment: "Token usage by project: sessions started in a temporary folder")
        case .assistant:
            String(localized: "Assistant [Token Project]", comment: "Token usage by project: the Persona assistant's own conversations")
        case .unknown:
            String(localized: "Unknown Folder", comment: "Token usage by project: usage whose folder no computer could tell")
        case .repo, .local, .folder:
            name.isEmpty
                ? String(localized: "Unknown Folder", comment: "Token usage by project: usage whose folder no computer could tell")
                : name
        }
    }

    /// Maps a local horizontal tap coordinate across the 12-month bar chart to a 0-based month index.
    static func monthIndex(atX x: Double, totalWidth: Double, count: Int) -> Int? {
        guard count > 0, totalWidth.isFinite, totalWidth > 0, x.isFinite else { return nil }
        let clamped = min(max(x, 0), max(totalWidth - 0.001, 0))
        let idx = Int((clamped / totalWidth) * Double(count))
        return min(max(idx, 0), count - 1)
    }
}

// MARK: - Coordinator

/// Owns the annual review sheet presentation, session-scoped auto-show deduplication, cross-device `seen_year`
/// writes, and launching the annual letter in a new standalone non-main Persona conversation.
@MainActor @Observable final class AnnualReviewCoordinator {
    static let shared = AnnualReviewCoordinator()

    var presentedReview: AnnualReview?
    var isSendingLetter = false
    var sendError: String?

    /// Prevents duplicate auto-show fetches/popups within the same app session for a given `(hubGroup, candidateYear)`.
    @ObservationIgnored private var checkedKeys: Set<String> = []
    /// Years already dismissed or acted on in this app session, preventing re-popup even if the seen write failed.
    @ObservationIgnored private var suppressedYears: Set<Int> = []
    /// Tracks the review currently open so swipe-to-dismiss reliably records `seen_year`.
    @ObservationIgnored private var activeYear: Int?

    init() {}

    /// Opens the annual review sheet on demand (for example from the Token Usage re-entry banner).
    func present(_ review: AnnualReview) {
        sendError = nil
        isSendingLetter = false
        activeYear = review.year
        presentedReview = review
    }

    /// Checks whether the annual review should auto-present once the hub connection is ready.
    /// Guarantees zero network calls outside the conservative local window (Dec 19 – Jan 11) and at most one check
    /// per `(hubGroup, candidateYear)` within an app session.
    func checkAutoShowIfNeeded(
        hubGroup: String,
        isConnected: Bool,
        isDemo: Bool,
        fetch: () async -> AnnualReview?,
        now: Date = .now,
        calendar: Calendar = .autoupdatingCurrent
    ) async {
        guard isConnected, !isDemo, !hubGroup.isEmpty else { return }
        guard AnnualReviewWindow.mayBeInWindow(date: now, calendar: calendar) else { return }
        let candidateYear = AnnualReviewWindow.candidateYear(date: now, calendar: calendar)
        let key = "\(hubGroup)|\(candidateYear)"
        guard !checkedKeys.contains(key) else { return }
        checkedKeys.insert(key)

        guard let review = await fetch() else { return }
        guard review.shouldAutoShow, !suppressedYears.contains(review.year) else { return }
        guard presentedReview == nil else { return }
        activeYear = review.year
        presentedReview = review
    }

    /// Dismisses the sheet and persists `seen_year` asynchronously without blocking UI teardown.
    func dismiss(markSeen: @escaping (Int) async -> Int?) {
        let year = presentedReview?.year ?? activeYear
        presentedReview = nil
        sendError = nil
        recordDismissal(year: year, markSeen: markSeen)
    }

    /// Called from `.sheet(onDismiss:)` so interactive swipe dismissal also persists `seen_year`.
    func handleSheetDismissed(markSeen: @escaping (Int) async -> Int?) {
        let year = activeYear
        activeYear = nil
        sendError = nil
        recordDismissal(year: year, markSeen: markSeen)
    }

    private func recordDismissal(year: Int?, markSeen: @escaping (Int) async -> Int?) {
        guard let year else { return }
        let inserted = suppressedYears.insert(year).inserted
        guard inserted else { return }
        Task { _ = await markSeen(year) }
    }

    /// Marks the year seen asynchronously, starts a new standalone non-main conversation with `prompt`, dismisses
    /// the sheet, and opens the newly created conversation immediately.
    @discardableResult
    func sendAnnualLetter(
        prompt: String,
        review: AnnualReview,
        markSeen: @escaping (Int) async -> Int?,
        startConversation: @escaping (String) async throws -> Session,
        openConversation: @escaping (Session, String) -> Void
    ) async -> Bool {
        let trimmed = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !isSendingLetter else { return false }

        isSendingLetter = true
        sendError = nil
        if suppressedYears.insert(review.year).inserted {
            Task { _ = await markSeen(review.year) }
        }

        do {
            let session = try await startConversation(trimmed)
            isSendingLetter = false
            activeYear = nil
            presentedReview = nil
            openConversation(session, trimmed)
            return true
        } catch {
            isSendingLetter = false
            sendError = error.shown ?? error.localizedDescription
            return false
        }
    }

    // MARK: AppModel Bridge

    func checkAutoShow(in model: AppModel, now: Date = .now) async {
        guard let api = model.api, let group = model.hub?.group else { return }
        await checkAutoShowIfNeeded(
            hubGroup: group,
            isConnected: model.connection.shown == .online,
            isDemo: model.isDemo,
            fetch: { await api.usageAnnualReview() },
            now: now
        )
    }

    func dismiss(in model: AppModel) {
        let api = model.api
        dismiss(markSeen: { year in await api?.markAnnualReviewSeen(year: year) })
    }

    func handleSheetDismissed(in model: AppModel) {
        let api = model.api
        handleSheetDismissed(markSeen: { year in await api?.markAnnualReviewSeen(year: year) })
    }

    func sendLetter(prompt: String, review: AnnualReview, in model: AppModel) async {
        guard let api = model.api else {
            sendError = String(localized: "Not connected to your hub yet. Try again in a moment.")
            return
        }
        if let offline = model.assistantManagerOffline {
            sendError = ManagerOfflineNote.text(offline)
            return
        }
        let receipts = model.hubFeatures.contains(AssistantStart.feature)
        let ok = await sendAnnualLetter(
            prompt: prompt,
            review: review,
            markSeen: { year in await api.markAnnualReviewSeen(year: year) },
            startConversation: { text in
                try await AssistantStart.run(receipts: receipts) { op in
                    try await api.startConversation(prompt: text, main: false, opID: op)
                }
            },
            openConversation: { session, text in
                model.began(session, text: text)
                model.openAssistantConversation(session.key)
            }
        )
        if ok {
            Haptics.success()
        }
    }
}
