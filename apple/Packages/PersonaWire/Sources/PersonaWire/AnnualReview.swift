import Foundation

// Annual review (Year in Review, #50668): GET /api/v1/usage/annual-review[?year=YYYY] and
// PUT /api/v1/usage/annual-review/seen. The server aggregates one calendar year of token usage in the user's
// configured time zone and tracks monotonic cross-device seen_year so every client auto-shows at most once per year
// during the Dec 20 – Jan 10 window.

/// Token totals for one annual review bucket (a day, month, agent, machine, model or project). Unlike `UsageTokens`
/// (`in` / `out` / `req`), the annual review breakdown buckets carry `total_tokens`, `input`, `output`, `cache_read`,
/// and `cache_write` with `total_tokens` precomputed by the server.
public nonisolated struct AnnualReviewTokens: Codable, Hashable, Sendable {
    public var totalTokens: Int64
    public var input: Int64
    public var output: Int64
    public var cacheRead: Int64
    public var cacheWrite: Int64

    public enum CodingKeys: String, CodingKey {
        case totalTokens = "total_tokens"
        case input
        case output
        case cacheRead = "cache_read"
        case cacheWrite = "cache_write"
    }

    public init(totalTokens: Int64? = nil, input: Int64 = 0, output: Int64 = 0, cacheRead: Int64 = 0, cacheWrite: Int64 = 0) {
        self.totalTokens = totalTokens ?? (input + output + cacheRead + cacheWrite)
        self.input = input
        self.output = output
        self.cacheRead = cacheRead
        self.cacheWrite = cacheWrite
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        input = try c.decodeIfPresent(Int64.self, forKey: .input) ?? 0
        output = try c.decodeIfPresent(Int64.self, forKey: .output) ?? 0
        cacheRead = try c.decodeIfPresent(Int64.self, forKey: .cacheRead) ?? 0
        cacheWrite = try c.decodeIfPresent(Int64.self, forKey: .cacheWrite) ?? 0
        totalTokens = try c.decodeIfPresent(Int64.self, forKey: .totalTokens) ?? (input + output + cacheRead + cacheWrite)
    }

    public func value(_ kind: UsageKind) -> Int64 {
        switch kind {
        case .input: input
        case .output: output
        case .cacheWrite: cacheWrite
        case .cacheRead: cacheRead
        }
    }
}

/// The single highest-token calendar day in the reviewed year.
public nonisolated struct AnnualReviewPeakDay: Decodable, Hashable, Sendable {
    /// YYYY-MM-DD in the user's configured time zone.
    public var date: String
    public var tokens: AnnualReviewTokens

    public enum CodingKeys: String, CodingKey { case date }

    public init(date: String, tokens: AnnualReviewTokens) {
        self.date = date
        self.tokens = tokens
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        date = try c.decode(String.self, forKey: .date)
        tokens = try AnnualReviewTokens(from: decoder)
    }
}

/// One calendar month (1–12) of the reviewed year.
public nonisolated struct AnnualReviewMonth: Decodable, Hashable, Sendable, Identifiable {
    public var month: Int
    public var tokens: AnnualReviewTokens

    public enum CodingKeys: String, CodingKey { case month }

    public init(month: Int, tokens: AnnualReviewTokens) {
        self.month = month
        self.tokens = tokens
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        month = try c.decode(Int.self, forKey: .month)
        tokens = try AnnualReviewTokens(from: decoder)
    }

    public var id: Int { month }
}

/// One agent / harness's share of the reviewed year, largest first.
public nonisolated struct AnnualReviewAgent: Decodable, Hashable, Sendable, Identifiable {
    public var agent: String
    public var tokens: AnnualReviewTokens

    public enum CodingKeys: String, CodingKey { case agent }

    public init(agent: String, tokens: AnnualReviewTokens) {
        self.agent = agent
        self.tokens = tokens
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        agent = try c.decodeIfPresent(String.self, forKey: .agent) ?? ""
        tokens = try AnnualReviewTokens(from: decoder)
    }

    public var id: String { agent }
}

/// One machine's share of the reviewed year, largest first.
public nonisolated struct AnnualReviewMachine: Decodable, Hashable, Sendable, Identifiable {
    public var id: String
    public var name: String
    public var tokens: AnnualReviewTokens

    public enum CodingKeys: String, CodingKey { case id, name }

    public init(id: String, name: String, tokens: AnnualReviewTokens) {
        self.id = id
        self.name = name
        self.tokens = tokens
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        tokens = try AnnualReviewTokens(from: decoder)
    }
}

/// One model's share of the reviewed year, largest first (capped to Top 8 by the server).
public nonisolated struct AnnualReviewModel: Decodable, Hashable, Sendable, Identifiable {
    public var model: String
    public var tokens: AnnualReviewTokens

    public enum CodingKeys: String, CodingKey { case model }

    public init(model: String, tokens: AnnualReviewTokens) {
        self.model = model
        self.tokens = tokens
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        model = try c.decodeIfPresent(String.self, forKey: .model) ?? ""
        tokens = try AnnualReviewTokens(from: decoder)
    }

    public var id: String { model }
}

/// One project's share of the reviewed year, largest first (capped to Top 8 by the server).
public nonisolated struct AnnualReviewProject: Decodable, Hashable, Sendable, Identifiable {
    public var key: String
    public var kind: UsageProjectKind
    public var name: String
    public var tokens: AnnualReviewTokens

    public enum CodingKeys: String, CodingKey { case key, kind, name }

    public init(key: String, kind: UsageProjectKind, name: String, tokens: AnnualReviewTokens) {
        self.key = key
        self.kind = kind
        self.name = name
        self.tokens = tokens
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        key = try c.decodeIfPresent(String.self, forKey: .key) ?? ""
        kind = try c.decodeIfPresent(UsageProjectKind.self, forKey: .kind) ?? .unknown
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        tokens = try AnnualReviewTokens(from: decoder)
    }

    public var id: String { key }
}

/// GET /api/v1/usage/annual-review response body.
public nonisolated struct AnnualReview: Decodable, Hashable, Sendable, Identifiable {
    public var year: Int
    public var zone: String
    public var stored: Bool
    public var inWindow: Bool
    public var windowYear: Int
    public var windowStart: String
    public var windowEnd: String
    public var seen: Bool
    public var seenYear: Int
    public var shouldAutoShow: Bool
    public var total: UsageTokens
    public var totalTokens: Int64
    public var activeDays: Int
    public var longestStreakDays: Int
    public var peakDay: AnnualReviewPeakDay?
    public var months: [AnnualReviewMonth]
    public var agents: [AnnualReviewAgent]
    public var machines: [AnnualReviewMachine]
    public var models: [AnnualReviewModel]
    public var projects: [AnnualReviewProject]

    public enum CodingKeys: String, CodingKey {
        case year, zone, stored
        case inWindow = "in_window"
        case windowYear = "window_year"
        case windowStart = "window_start"
        case windowEnd = "window_end"
        case seen
        case seenYear = "seen_year"
        case shouldAutoShow = "should_auto_show"
        case total
        case totalTokens = "total_tokens"
        case activeDays = "active_days"
        case longestStreakDays = "longest_streak_days"
        case peakDay = "peak_day"
        case months, agents, machines, models, projects
    }

    public init(
        year: Int,
        zone: String = "UTC",
        stored: Bool = true,
        inWindow: Bool = false,
        windowYear: Int = 0,
        windowStart: String = "",
        windowEnd: String = "",
        seen: Bool = false,
        seenYear: Int = 0,
        shouldAutoShow: Bool = false,
        total: UsageTokens = UsageTokens(),
        totalTokens: Int64 = 0,
        activeDays: Int = 0,
        longestStreakDays: Int = 0,
        peakDay: AnnualReviewPeakDay? = nil,
        months: [AnnualReviewMonth] = [],
        agents: [AnnualReviewAgent] = [],
        machines: [AnnualReviewMachine] = [],
        models: [AnnualReviewModel] = [],
        projects: [AnnualReviewProject] = []
    ) {
        self.year = year
        self.zone = zone
        self.stored = stored
        self.inWindow = inWindow
        self.windowYear = windowYear
        self.windowStart = windowStart
        self.windowEnd = windowEnd
        self.seen = seen
        self.seenYear = seenYear
        self.shouldAutoShow = shouldAutoShow
        self.total = total
        self.totalTokens = totalTokens
        self.activeDays = activeDays
        self.longestStreakDays = longestStreakDays
        self.peakDay = peakDay
        self.months = months
        self.agents = agents
        self.machines = machines
        self.models = models
        self.projects = projects
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        year = try c.decode(Int.self, forKey: .year)
        zone = try c.decodeIfPresent(String.self, forKey: .zone) ?? ""
        stored = try c.decodeIfPresent(Bool.self, forKey: .stored) ?? false
        inWindow = try c.decodeIfPresent(Bool.self, forKey: .inWindow) ?? false
        windowYear = try c.decodeIfPresent(Int.self, forKey: .windowYear) ?? 0
        windowStart = try c.decodeIfPresent(String.self, forKey: .windowStart) ?? ""
        windowEnd = try c.decodeIfPresent(String.self, forKey: .windowEnd) ?? ""
        seen = try c.decodeIfPresent(Bool.self, forKey: .seen) ?? false
        seenYear = try c.decodeIfPresent(Int.self, forKey: .seenYear) ?? 0
        shouldAutoShow = try c.decodeIfPresent(Bool.self, forKey: .shouldAutoShow) ?? false
        total = try c.decodeIfPresent(UsageTokens.self, forKey: .total) ?? UsageTokens()
        totalTokens = try c.decodeIfPresent(Int64.self, forKey: .totalTokens) ?? total.total
        activeDays = try c.decodeIfPresent(Int.self, forKey: .activeDays) ?? 0
        longestStreakDays = try c.decodeIfPresent(Int.self, forKey: .longestStreakDays) ?? 0
        peakDay = try c.decodeIfPresent(AnnualReviewPeakDay.self, forKey: .peakDay)
        months = try c.decodeIfPresent([AnnualReviewMonth].self, forKey: .months) ?? []
        agents = try c.decodeIfPresent([AnnualReviewAgent].self, forKey: .agents) ?? []
        machines = try c.decodeIfPresent([AnnualReviewMachine].self, forKey: .machines) ?? []
        models = try c.decodeIfPresent([AnnualReviewModel].self, forKey: .models) ?? []
        projects = try c.decodeIfPresent([AnnualReviewProject].self, forKey: .projects) ?? []
    }

    public var id: Int { year }

    /// Whether the re-entry banner on the Token Usage page should appear (inside the server window with real usage).
    public var canShowBanner: Bool { inWindow && totalTokens > 0 }

    /// All 12 calendar months in order (1–12), filling any missing slot with zero tokens.
    public var calendarMonths: [AnnualReviewMonth] {
        let byMonth = Dictionary(months.map { ($0.month, $0) }, uniquingKeysWith: { first, _ in first })
        return (1...12).map { m in byMonth[m] ?? AnnualReviewMonth(month: m, tokens: AnnualReviewTokens()) }
    }

    /// The single month with the highest total tokens (nil when every month is zero).
    public var peakMonth: AnnualReviewMonth? {
        calendarMonths.filter { $0.tokens.totalTokens > 0 }.max { lhs, rhs in
            if lhs.tokens.totalTokens != rhs.tokens.totalTokens {
                return lhs.tokens.totalTokens < rhs.tokens.totalTokens
            }
            return lhs.month > rhs.month
        }
    }
}

/// PUT /api/v1/usage/annual-review/seen request body.
public nonisolated struct AnnualReviewSeenRequest: Encodable, Hashable, Sendable {
    public var year: Int

    public init(year: Int) {
        self.year = year
    }
}

/// PUT /api/v1/usage/annual-review/seen response body.
public nonisolated struct AnnualReviewSeenReply: Decodable, Hashable, Sendable {
    public var seenYear: Int

    public enum CodingKeys: String, CodingKey {
        case seenYear = "seen_year"
    }

    public init(seenYear: Int) {
        self.seenYear = seenYear
    }
}

/// Conservative client-side date gate for the Dec 20 – Jan 10 annual review window.
///
/// The server is authoritative for the exact window in the user's configured time zone (`in_window` / `should_auto_show`),
/// so the client pads the local calendar check by ±1 day (Dec 19 – Jan 11) to span every UTC offset while guaranteeing
/// zero network requests during the rest of the year.
public nonisolated enum AnnualReviewWindow {
    public static func mayBeInWindow(date: Date, calendar: Calendar = .autoupdatingCurrent) -> Bool {
        let components = calendar.dateComponents([.month, .day], from: date)
        guard let month = components.month, let day = components.day else { return false }
        return (month == 12 && day >= 19) || (month == 1 && day <= 11)
    }

    /// Local candidate review year for session deduplication keys while `mayBeInWindow` holds.
    public static func candidateYear(date: Date, calendar: Calendar = .autoupdatingCurrent) -> Int {
        let components = calendar.dateComponents([.year, .month], from: date)
        let year = components.year ?? 0
        if components.month == 1 { return year - 1 }
        return year
    }
}
