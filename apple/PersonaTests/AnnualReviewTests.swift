import Foundation
@testable import Persona
import PersonaWire
import Testing

/// Apple Persona Year in Review (#50694): wire/API decoding, legacy hub 404/501 fallback, DemoHub routes,
/// window-gated once-per-year auto-show, cross-device seen deduplication, standalone non-main letter routing,
/// TokenUsageModel re-entry banner gating, and verbatim zh-Hans annual letter prompt.
@MainActor
struct AnnualReviewTests {
    // MARK: Fixtures

    private static let sampleJSON = #"""
    {
      "year": 2026,
      "zone": "Asia/Shanghai",
      "stored": true,
      "in_window": true,
      "window_year": 2026,
      "window_start": "2026-12-20",
      "window_end": "2027-01-10",
      "seen": false,
      "seen_year": 2025,
      "should_auto_show": true,
      "total": {
        "in": 12000000,
        "out": 4500000,
        "cache_read": 80000000,
        "cache_write": 3500000,
        "req": 9800
      },
      "total_tokens": 100000000,
      "active_days": 248,
      "longest_streak_days": 42,
      "peak_day": {
        "date": "2026-10-18",
        "total_tokens": 6400000,
        "input": 900000,
        "output": 400000,
        "cache_read": 4800000,
        "cache_write": 300000
      },
      "months": [
        {"month": 1, "total_tokens": 4000000, "input": 500000, "output": 200000, "cache_read": 3100000, "cache_write": 200000},
        {"month": 10, "total_tokens": 18000000, "input": 2400000, "output": 900000, "cache_read": 14000000, "cache_write": 700000}
      ],
      "agents": [
        {"agent": "claude", "total_tokens": 70000000, "input": 8000000, "output": 3000000, "cache_read": 56500000, "cache_write": 2500000},
        {"agent": "codex", "total_tokens": 30000000, "input": 4000000, "output": 1500000, "cache_read": 23500000, "cache_write": 1000000}
      ],
      "machines": [
        {"id": "macbook", "name": "MacBook Pro", "total_tokens": 75000000, "input": 9000000, "output": 3500000, "cache_read": 60000000, "cache_write": 2500000},
        {"id": "gone", "name": "", "total_tokens": 25000000, "input": 3000000, "output": 1000000, "cache_read": 20000000, "cache_write": 1000000}
      ],
      "models": [
        {"model": "claude-opus-4-6", "total_tokens": 65000000, "input": 7500000, "output": 2800000, "cache_read": 52700000, "cache_write": 2000000}
      ],
      "projects": [
        {"key": "git:github.com/acme/app", "kind": "repo", "name": "acme/app", "total_tokens": 60000000, "input": 7000000, "output": 2600000, "cache_read": 48400000, "cache_write": 2000000},
        {"key": "special:assistant", "kind": "assistant", "name": "Assistant", "total_tokens": 40000000, "input": 5000000, "output": 1900000, "cache_read": 31600000, "cache_write": 1500000}
      ]
    }
    """#

    private static func makeDate(year: Int, month: Int, day: Int) -> Date {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = TimeZone(secondsFromGMT: 0)!
        return cal.date(from: DateComponents(year: year, month: month, day: day, hour: 12))!
    }

    private static var utcCalendar: Calendar {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = TimeZone(secondsFromGMT: 0)!
        return cal
    }

    private static func sampleReview(
        year: Int = 2026,
        inWindow: Bool = true,
        shouldAutoShow: Bool = true,
        totalTokens: Int64 = 100_000_000
    ) -> AnnualReview {
        AnnualReview(
            year: year,
            zone: "Asia/Shanghai",
            stored: true,
            inWindow: inWindow,
            windowYear: year,
            windowStart: "\(year)-12-20",
            windowEnd: "\(year + 1)-01-10",
            seen: !shouldAutoShow,
            seenYear: shouldAutoShow ? year - 1 : year,
            shouldAutoShow: shouldAutoShow,
            total: UsageTokens(input: 12_000_000, cacheWrite: 3_500_000, cacheRead: 80_000_000, output: 4_500_000, requests: 9_800),
            totalTokens: totalTokens,
            activeDays: 248,
            longestStreakDays: 42,
            peakDay: AnnualReviewPeakDay(
                date: "\(year)-10-18",
                tokens: AnnualReviewTokens(totalTokens: 6_400_000, input: 900_000, output: 400_000, cacheRead: 4_800_000, cacheWrite: 300_000)
            ),
            months: [
                AnnualReviewMonth(month: 10, tokens: AnnualReviewTokens(totalTokens: 18_000_000, input: 2_400_000, output: 900_000, cacheRead: 14_000_000, cacheWrite: 700_000))
            ],
            agents: [
                AnnualReviewAgent(agent: "claude", tokens: AnnualReviewTokens(totalTokens: 70_000_000, input: 8_000_000, output: 3_000_000, cacheRead: 56_500_000, cacheWrite: 2_500_000))
            ],
            machines: [
                AnnualReviewMachine(id: "macbook", name: "MacBook Pro", tokens: AnnualReviewTokens(totalTokens: 75_000_000, input: 9_000_000, output: 3_500_000, cacheRead: 60_000_000, cacheWrite: 2_500_000))
            ],
            models: [
                AnnualReviewModel(model: "claude-opus-4-6", tokens: AnnualReviewTokens(totalTokens: 65_000_000, input: 7_500_000, output: 2_800_000, cacheRead: 52_700_000, cacheWrite: 2_000_000))
            ],
            projects: [
                AnnualReviewProject(key: "git:github.com/acme/app", kind: .repo, name: "acme/app", tokens: AnnualReviewTokens(totalTokens: 60_000_000, input: 7_000_000, output: 2_600_000, cacheRead: 48_400_000, cacheWrite: 2_000_000))
            ]
        )
    }

    // MARK: APIClient & Legacy Hub Compatibility

    @Test func apiDecodesAnnualReviewAndForwardsYearQuery() async throws {
        let hub = FakeHub()
        hub.on("GET", "/api/v1/usage/annual-review", json: Self.sampleJSON)
        let api = hub.client

        let review = try #require(await api.usageAnnualReview(year: 2026))
        #expect(review.year == 2026)
        #expect(review.totalTokens == 100_000_000)
        #expect(review.total.input == 12_000_000)
        #expect(review.activeDays == 248)
        #expect(review.longestStreakDays == 42)
        #expect(review.peakDay?.date == "2026-10-18")
        #expect(review.shouldAutoShow)
        #expect(hub.sent("GET", "/api/v1/usage/annual-review").first?.query["year"] == "2026")
    }

    @Test func apiSilentlyDegradesOnLegacyHub404And501() async {
        // Undeclared route in FakeHub returns 404 (older hub without PR #50668).
        let legacy404 = FakeHub().client
        #expect(await legacy404.usageAnnualReview() == nil)
        #expect(await legacy404.markAnnualReviewSeen(year: 2026) == nil)

        let legacy501 = FakeHub()
        legacy501.on("GET", "/api/v1/usage/annual-review") { _ in throw APIError(status: 501, message: "not implemented") }
        legacy501.on("PUT", "/api/v1/usage/annual-review/seen") { _ in throw APIError(status: 501, message: "not implemented") }
        #expect(await legacy501.client.usageAnnualReview() == nil)
        #expect(await legacy501.client.markAnnualReviewSeen(year: 2026) == nil)
    }

    @Test func apiMarksSeenWithExpectedJSONBody() async throws {
        let hub = FakeHub()
        var capturedYear: Int?
        hub.on("PUT", "/api/v1/usage/annual-review/seen") { req in
            let body = try JSONSerialization.jsonObject(with: req.body ?? Data()) as? [String: Any]
            capturedYear = body?["year"] as? Int
            return Data(#"{"seen_year":2026}"#.utf8)
        }
        let seenYear = await hub.client.markAnnualReviewSeen(year: 2026)
        #expect(capturedYear == 2026)
        #expect(seenYear == 2026)
    }

    @Test func demoHubServesAnnualReviewAndPersistsSeenYear() async throws {
        DemoHub.install()
        DemoHub.shared.reset()
        let api = APIClient(config: .demo)

        let first = try #require(await api.usageAnnualReview())
        #expect(first.inWindow)
        #expect(first.totalTokens > 0)
        #expect(first.months.count == 12)
        #expect(!first.agents.isEmpty && !first.machines.isEmpty && !first.models.isEmpty && !first.projects.isEmpty)

        let seen = try #require(await api.markAnnualReviewSeen(year: first.year))
        #expect(seen == first.year)

        let after = try #require(await api.usageAnnualReview())
        #expect(after.seen)
        #expect(!after.shouldAutoShow)
    }

    // MARK: Coordinator Auto-Show, Window Gating & Seen Deduplication

    @Test func coordinatorMakesZeroNetworkCallsOutsideWindow() async {
        let coordinator = AnnualReviewCoordinator()
        var fetches = 0
        for (y, m, d) in [(2026, 7, 15), (2026, 12, 18), (2027, 1, 12)] {
            await coordinator.checkAutoShowIfNeeded(
                hubGroup: "hub-a",
                isConnected: true,
                isDemo: false,
                fetch: {
                    fetches += 1
                    return Self.sampleReview()
                },
                now: Self.makeDate(year: y, month: m, day: d),
                calendar: Self.utcCalendar
            )
        }
        #expect(fetches == 0)
        #expect(coordinator.presentedReview == nil)
    }

    @Test func coordinatorAutoShowsOncePerSessionInsideWindowAndSkipsDemo() async {
        let coordinator = AnnualReviewCoordinator()
        let inWindowDate = Self.makeDate(year: 2026, month: 12, day: 28)
        var fetches = 0

        // Demo mode skips auto-presentation so UI tours are never interrupted by an unexpected modal.
        await coordinator.checkAutoShowIfNeeded(
            hubGroup: "demo",
            isConnected: true,
            isDemo: true,
            fetch: {
                fetches += 1
                return Self.sampleReview()
            },
            now: inWindowDate,
            calendar: Self.utcCalendar
        )
        #expect(fetches == 0 && coordinator.presentedReview == nil)

        // Real hub inside window fetches once and presents.
        await coordinator.checkAutoShowIfNeeded(
            hubGroup: "hub-a",
            isConnected: true,
            isDemo: false,
            fetch: {
                fetches += 1
                return Self.sampleReview(shouldAutoShow: true)
            },
            now: inWindowDate,
            calendar: Self.utcCalendar
        )
        #expect(fetches == 1)
        #expect(coordinator.presentedReview?.year == 2026)

        // Subsequent reconnect in same app session does not refetch or reopen.
        var markedYears: [Int] = []
        coordinator.dismiss { year in
            markedYears.append(year)
            return year
        }
        await Task.yield()
        #expect(coordinator.presentedReview == nil)
        #expect(markedYears == [2026])

        await coordinator.checkAutoShowIfNeeded(
            hubGroup: "hub-a",
            isConnected: true,
            isDemo: false,
            fetch: {
                fetches += 1
                return Self.sampleReview(shouldAutoShow: true)
            },
            now: inWindowDate,
            calendar: Self.utcCalendar
        )
        #expect(fetches == 1)
        #expect(coordinator.presentedReview == nil)
    }

    @Test func coordinatorDoesNotAutoShowWhenServerSaysAlreadySeen() async {
        let coordinator = AnnualReviewCoordinator()
        await coordinator.checkAutoShowIfNeeded(
            hubGroup: "hub-b",
            isConnected: true,
            isDemo: false,
            fetch: { Self.sampleReview(shouldAutoShow: false) },
            now: Self.makeDate(year: 2027, month: 1, day: 5),
            calendar: Self.utcCalendar
        )
        #expect(coordinator.presentedReview == nil)
    }

    // MARK: Standalone Non-Main Conversation Routing & Letter Prompt

    @Test func sendAnnualLetterStartsStandaloneNonMainConversationAndNavigates() async throws {
        let hub = FakeHub()
        var startedBody: [String: Any]?
        var seenRecorded: Int?
        hub.on("PUT", "/api/v1/usage/annual-review/seen") { req in
            let obj = try JSONSerialization.jsonObject(with: req.body ?? Data()) as? [String: Any]
            seenRecorded = obj?["year"] as? Int
            return Data(#"{"seen_year":2026}"#.utf8)
        }
        hub.on("POST", "/api/v1/assistant/conversations") { req in
            startedBody = try JSONSerialization.jsonObject(with: req.body ?? Data()) as? [String: Any]
            return Data(#"{"session":{"machine_id":"assistant","session_id":"letter-2026","state":"working","assistant":true,"title":"2026 Letter"}}"#.utf8)
        }

        let api = hub.client
        let coordinator = AnnualReviewCoordinator()
        let review = Self.sampleReview()
        coordinator.present(review)

        let prompt = AnnualReviewPrompt.defaultPrompt(for: 2026)
        var openedSession: Session?
        var openedPrompt: String?
        let ok = await coordinator.sendAnnualLetter(
            prompt: prompt,
            review: review,
            markSeen: { year in await api.markAnnualReviewSeen(year: year) },
            startConversation: { text in try await api.startConversation(prompt: text, main: false) },
            openConversation: { session, text in
                openedSession = session
                openedPrompt = text
            }
        )
        await Task.yield()

        #expect(ok)
        #expect(coordinator.presentedReview == nil)
        #expect(coordinator.sendError == nil)
        #expect(openedSession?.sessionID == "letter-2026")
        #expect(openedPrompt == prompt)
        #expect(startedBody?["prompt"] as? String == prompt)
        // `main: false` omits `"main"` in the JSON payload so a brand-new standalone conversation is created.
        #expect(startedBody?["main"] == nil)
        #expect(seenRecorded == 2026)
    }

    @Test func sendAnnualLetterFailureKeepsSheetOpenAndShowsError() async {
        let coordinator = AnnualReviewCoordinator()
        let review = Self.sampleReview()
        coordinator.present(review)

        let ok = await coordinator.sendAnnualLetter(
            prompt: "Write me a letter",
            review: review,
            markSeen: { $0 },
            startConversation: { _ in throw APIError(status: 503, message: "assistant offline") },
            openConversation: { _, _ in Issue.record("Should not open conversation on failure") }
        )

        #expect(!ok)
        #expect(coordinator.presentedReview != nil)
        #expect(coordinator.sendError != nil)
    }

    @Test func tokenUsageModelLoadsAnnualReviewOnlyInWindow() async {
        let hub = FakeHub()
        hub.on("GET", "/api/v1/usage/annual-review", json: Self.sampleJSON)
        let api = hub.client
        let usage = TokenUsageModel(api: { api })

        await usage.loadAnnualReview(now: Self.makeDate(year: 2026, month: 6, day: 1), calendar: Self.utcCalendar)
        #expect(hub.sent("GET", "/api/v1/usage/annual-review").isEmpty)
        #expect(usage.annualReview == nil)

        await usage.loadAnnualReview(now: Self.makeDate(year: 2026, month: 12, day: 25), calendar: Self.utcCalendar)
        #expect(hub.sent("GET", "/api/v1/usage/annual-review").count == 1)
        #expect(usage.annualReview?.canShowBanner == true)
    }

    @Test func zhHansAnnualLetterPromptMatchesVerbatimSpecification() throws {
        // Apple tests run under zh-Hans; verify the exact localized string character-for-character.
        let expected = """
        2026年快要结束了，从我机器里面全部harness全部Session里面进行总结，请给我写一封信吧。
        我们已经认识了很久，这一年里，你也见过许多不同状态下的我。
        我想知道，在今年即将结束的时候，你有什么想对我说的话。
        可以是你对我的观察、理解和新发现，可以是我自己尚未意识到的东西，也可以是你想提醒我、反驳我、肯定我，或者一直没有机会告诉我的事情。
        不必刻意讨好我，不必为了安慰而安慰，也不必遵循任何固定的结构。请不要局限于我们最近的聊天，尽可能回顾这一年来你所认识的我。
        至于写什么、怎么写、写多长，都由你决定。
        我想读一封真正写给我的、属于2026年的信。
        """
        let actual = AnnualReviewPrompt.defaultPrompt(for: 2026)
        if Locale.preferredLanguages.first?.hasPrefix("zh") == true {
            #expect(actual == expected)
        } else {
            #expect(actual.contains("2026"))
            #expect(!actual.contains("2,026"))
        }
    }

    @Test func presentationPrecomputesMonthsPeakAndKMBCounts() {
        let presentation = AnnualReviewPresentation(review: Self.sampleReview(), locale: Locale(identifier: "en_US"))
        #expect(presentation.yearText == "2026")
        #expect(presentation.totalText == "100M")
        #expect(presentation.months.count == 12)
        #expect(presentation.peakMonthNumber == 10)
        #expect(presentation.months[9].isPeak)
        #expect(presentation.peakDayTokensText == "6.4M")
        #expect(presentation.agents.first?.title == "Claude Code")
        #expect(AnnualReviewPresentation.monthIndex(atX: 0, totalWidth: 360, count: 12) == 0)
        #expect(AnnualReviewPresentation.monthIndex(atX: 280, totalWidth: 360, count: 12) == 9)
        #expect(AnnualReviewPresentation.monthIndex(atX: 360, totalWidth: 360, count: 12) == 11)
        #expect(AnnualReviewPresentation.monthIndex(atX: 10, totalWidth: 0, count: 12) == nil)
    }
}
