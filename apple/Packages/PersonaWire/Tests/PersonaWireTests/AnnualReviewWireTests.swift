import Foundation
import Testing
@testable import PersonaWire

struct AnnualReviewWireTests {
    @Test func decodesFullServerPayloadWithDistinctTokenShapes() throws {
        let json = """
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
            "in": 1200000,
            "cache_write": 300000,
            "cache_read": 8500000,
            "out": 900000,
            "req": 420
          },
          "total_tokens": 10900000,
          "active_days": 148,
          "longest_streak_days": 21,
          "peak_day": {
            "date": "2026-10-14",
            "total_tokens": 412000,
            "input": 42000,
            "output": 38000,
            "cache_read": 312000,
            "cache_write": 20000
          },
          "months": [
            { "month": 1, "total_tokens": 100000, "input": 10000, "output": 8000, "cache_read": 80000, "cache_write": 2000 },
            { "month": 10, "total_tokens": 2400000, "input": 240000, "output": 200000, "cache_read": 1900000, "cache_write": 60000 }
          ],
          "agents": [
            { "agent": "claude", "total_tokens": 7900000, "input": 800000, "output": 600000, "cache_read": 6300000, "cache_write": 200000 }
          ],
          "machines": [
            { "id": "m1", "name": "Studio", "total_tokens": 10900000, "input": 1200000, "output": 900000, "cache_read": 8500000, "cache_write": 300000 }
          ],
          "models": [
            { "model": "claude-opus-4-6", "total_tokens": 6200000, "input": 600000, "output": 500000, "cache_read": 4900000, "cache_write": 200000 }
          ],
          "projects": [
            { "key": "repo:nwverse/persona", "kind": "repo", "name": "nwverse/persona", "total_tokens": 5500000, "input": 500000, "output": 450000, "cache_read": 4400000, "cache_write": 150000 },
            { "key": "future:x", "kind": "future_kind", "name": "Future", "total_tokens": 1000, "input": 100, "output": 100, "cache_read": 800, "cache_write": 0 }
          ]
        }
        """

        let review = try JSONDecoder().decode(AnnualReview.self, from: Data(json.utf8))
        #expect(review.year == 2026)
        #expect(review.zone == "Asia/Shanghai")
        #expect(review.stored)
        #expect(review.inWindow)
        #expect(review.windowYear == 2026)
        #expect(review.windowStart == "2026-12-20")
        #expect(review.windowEnd == "2027-01-10")
        #expect(!review.seen)
        #expect(review.seenYear == 2025)
        #expect(review.shouldAutoShow)
        #expect(review.canShowBanner)
        #expect(review.total == UsageTokens(input: 1_200_000, cacheWrite: 300_000, cacheRead: 8_500_000, output: 900_000, requests: 420))
        #expect(review.totalTokens == 10_900_000)
        #expect(review.activeDays == 148)
        #expect(review.longestStreakDays == 21)

        let peak = try #require(review.peakDay)
        #expect(peak.date == "2026-10-14")
        #expect(peak.tokens.totalTokens == 412_000)
        #expect(peak.tokens.input == 42_000)
        #expect(peak.tokens.output == 38_000)
        #expect(peak.tokens.cacheRead == 312_000)
        #expect(peak.tokens.cacheWrite == 20_000)

        #expect(review.calendarMonths.count == 12)
        #expect(review.calendarMonths[0].tokens.totalTokens == 100_000)
        #expect(review.calendarMonths[1].tokens.totalTokens == 0)
        #expect(review.peakMonth?.month == 10)

        #expect(review.agents.first?.agent == "claude")
        #expect(review.machines.first?.name == "Studio")
        #expect(review.models.first?.model == "claude-opus-4-6")
        #expect(review.projects.count == 2)
        #expect(review.projects[0].kind == .repo)
        #expect(review.projects[1].kind == .unknown)
    }

    @Test func decodesMinimalEmptyPayloadAndSeenWireTypes() throws {
        let minimal = """
        {
          "year": 2026,
          "zone": "UTC",
          "stored": false,
          "in_window": false,
          "window_year": 0,
          "window_start": "",
          "window_end": "",
          "seen": false,
          "seen_year": 0,
          "should_auto_show": false,
          "total": {},
          "total_tokens": 0,
          "active_days": 0,
          "longest_streak_days": 0,
          "months": [],
          "agents": [],
          "machines": [],
          "models": [],
          "projects": []
        }
        """
        let review = try JSONDecoder().decode(AnnualReview.self, from: Data(minimal.utf8))
        #expect(review.peakDay == nil)
        #expect(review.peakMonth == nil)
        #expect(!review.canShowBanner)
        #expect(review.calendarMonths.count == 12)

        let reqData = try JSONEncoder().encode(AnnualReviewSeenRequest(year: 2026))
        let reqObj = try JSONDecoder().decode([String: Int].self, from: reqData)
        #expect(reqObj == ["year": 2026])

        let reply = try JSONDecoder().decode(AnnualReviewSeenReply.self, from: Data(#"{"seen_year":2026}"#.utf8))
        #expect(reply.seenYear == 2026)
    }

    @Test func conservativeLocalWindowGateBoundaries() throws {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = TimeZone(secondsFromGMT: 0)!
        func makeDate(_ y: Int, _ m: Int, _ d: Int) throws -> Date {
            try #require(cal.date(from: DateComponents(year: y, month: m, day: d, hour: 12)))
        }

        #expect(!AnnualReviewWindow.mayBeInWindow(date: try makeDate(2026, 12, 18), calendar: cal))
        #expect(AnnualReviewWindow.mayBeInWindow(date: try makeDate(2026, 12, 19), calendar: cal))
        #expect(AnnualReviewWindow.mayBeInWindow(date: try makeDate(2026, 12, 20), calendar: cal))
        #expect(AnnualReviewWindow.mayBeInWindow(date: try makeDate(2026, 12, 31), calendar: cal))
        #expect(AnnualReviewWindow.mayBeInWindow(date: try makeDate(2027, 1, 1), calendar: cal))
        #expect(AnnualReviewWindow.mayBeInWindow(date: try makeDate(2027, 1, 10), calendar: cal))
        #expect(AnnualReviewWindow.mayBeInWindow(date: try makeDate(2027, 1, 11), calendar: cal))
        #expect(!AnnualReviewWindow.mayBeInWindow(date: try makeDate(2027, 1, 12), calendar: cal))
        #expect(!AnnualReviewWindow.mayBeInWindow(date: try makeDate(2026, 7, 15), calendar: cal))

        #expect(AnnualReviewWindow.candidateYear(date: try makeDate(2026, 12, 31), calendar: cal) == 2026)
        #expect(AnnualReviewWindow.candidateYear(date: try makeDate(2027, 1, 5), calendar: cal) == 2026)
    }
}
