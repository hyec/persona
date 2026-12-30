import CoreGraphics
import Foundation
import PersonaKit
import PersonaModuleAPI
import PersonaWire

extension ChatLines {
    // MARK: Flipped LazyVStack row assembly & visibility invariants

    /// Merges local failed `pending` and server failed `undelivered` messages sharing one anchor line into chronological
    /// order (oldest first). Equal timestamps order server `undelivered` before local `pending` (matching the bottom
    /// anchor convention where `kept` precedes `placed.rest` chronologically) while preserving each list's internal
    /// deterministic order.
    private static func mergedBeforeRows(
        pending: [PendingMessage],
        undelivered: [UndeliveredMessage]
    ) -> [ChatStackRow] {
        if undelivered.isEmpty { return pending.map(ChatStackRow.pending) }
        if pending.isEmpty { return undelivered.map(ChatStackRow.undelivered) }
        var out: [ChatStackRow] = []
        out.reserveCapacity(pending.count + undelivered.count)
        var pi = 0
        var ui = 0
        while pi < pending.count && ui < undelivered.count {
            let pAt = pending[pi].createdAt ?? .distantPast
            let uAt = undelivered[ui].at.isMeaningful ? undelivered[ui].at : .distantPast
            if uAt <= pAt {
                out.append(.undelivered(undelivered[ui]))
                ui += 1
            } else {
                out.append(.pending(pending[pi]))
                pi += 1
            }
        }
        while ui < undelivered.count {
            out.append(.undelivered(undelivered[ui]))
            ui += 1
        }
        while pi < pending.count {
            out.append(.pending(pending[pi]))
            pi += 1
        }
        return out
    }

    /// Flattens newest-first `placed.rest`, `undelivered.rest`, and `lines` (with any failed local pending and terminal
    /// undelivered messages placed visually above their anchor line in chronological order) into one direct row sequence
    /// for the flipped `LazyVStack`.
    static func stackRows(
        lines: [ChatLine],
        placed: (before: [String: [PendingMessage]], rest: [PendingMessage]),
        undelivered: (before: [String: [UndeliveredMessage]], rest: [UndeliveredMessage]),
        leading: [ChatStackRow] = [],
        liveBefore: String? = nil
    ) -> [ChatStackRow] {
        let inlineLive = liveBefore != nil && leading.first?.id == "live"
        var out = inlineLive ? Array(leading.dropFirst()) : leading
        let placedPendingCount = placed.before.values.reduce(0) { $0 + $1.count }
        let placedUndeliveredCount = undelivered.before.values.reduce(0) { $0 + $1.count }
        out.reserveCapacity(leading.count + placed.rest.count + undelivered.rest.count + lines.count + placedPendingCount + placedUndeliveredCount)
        let orphanPending: [PendingMessage]
        let orphanUndelivered: [UndeliveredMessage]
        if placedPendingCount > 0 || placedUndeliveredCount > 0 {
            let drawnIDs = Set(lines.map(\.id))
            orphanPending = placed.before.filter { !drawnIDs.contains($0.key) }.values.flatMap { $0 }
                .sorted { a, b in
                    let x = a.createdAt ?? .distantPast, y = b.createdAt ?? .distantPast
                    return x != y ? x < y : a.id.uuidString < b.id.uuidString
                }
            orphanUndelivered = undelivered.before.filter { !drawnIDs.contains($0.key) }.values.flatMap { $0 }
                .sorted { a, b in
                    let x = a.at.isMeaningful ? a.at : .distantPast, y = b.at.isMeaningful ? b.at : .distantPast
                    return x != y ? x < y : a.id < b.id
                }
        } else {
            orphanPending = []
            orphanUndelivered = []
        }
        for msg in (placed.rest + orphanPending).reversed() {
            out.append(.pending(msg))
        }
        for m in (undelivered.rest + orphanUndelivered).reversed() {
            out.append(.undelivered(m))
        }
        for line in lines.reversed() {
            out.append(.line(line))
            let failedPending = placed.before[line.id] ?? []
            let failedUndelivered = undelivered.before[line.id] ?? []
            if !failedPending.isEmpty || !failedUndelivered.isEmpty {
                for row in mergedBeforeRows(pending: failedPending, undelivered: failedUndelivered).reversed() {
                    out.append(row)
                }
            }
            if inlineLive, line.id == liveBefore { out.append(.live) }
        }
        return out
    }

    /// Flattens newest-first `placed.rest`, `kept` undelivered messages (placing terminal failures in the timeline),
    /// and `lines` into one direct row sequence for the flipped `LazyVStack`.
    static func stackRows(
        lines: [ChatLine],
        placed: (before: [String: [PendingMessage]], rest: [PendingMessage]),
        kept: [UndeliveredMessage],
        writtenAt: [String: Date] = [:],
        leading: [ChatStackRow] = [],
        liveBefore: String? = nil
    ) -> [ChatStackRow] {
        stackRows(
            lines: lines,
            placed: placed,
            undelivered: placeUndelivered(lines, kept, writtenAt: writtenAt),
            leading: leading,
            liveBefore: liveBefore
        )
    }

    /// Whether `newestLineID` sits directly after the end sentinel with nothing drawn before it in `rows` or ahead of
    /// `stackRows` (so `isStartMisplaced` still catches blank gaps below `newestLine` when historical failed pending or
    /// undelivered bubbles sit earlier in the timeline).
    static func isNewestAlone(
        in rows: [ChatStackRow],
        newestLineID: String?,
        nothingBeforeStackRows: Bool
    ) -> Bool {
        guard nothingBeforeStackRows, let newestLineID else { return false }
        return rows.first?.id == newestLineID
    }

    /// The ID of the pending or undelivered row that sits immediately before the newest transcript line in `rows`
    /// (newest-first order), or nil when no unsent row precedes the newest line.
    static func rowBeforeNewestID(in rows: [ChatStackRow], newestLineID: String?) -> String? {
        guard let newestLineID,
              let newestIndex = rows.firstIndex(where: { $0.id == newestLineID }),
              newestIndex > 0 else { return nil }
        let previous = rows[newestIndex - 1]
        switch previous {
        case .pending, .undelivered: return previous.id
        case .live, .retry, .sendFeedback, .startingTurn, .line: return nil
        }
    }

    /// Returns the first expected-visible row ID that sits strictly between two drawn rows in `rows`
    /// (newest-first stack order) yet is absent from `drawn`.
    ///
    /// In a vertical stack, the rows intersecting the viewport (`threshold: 0.01`) must form a contiguous
    /// span of visible rows. A missing interior row means `LazyVStack` skipped, evicted, or misplaced it out
    /// of the visible span while drawing rows on both sides of it.
    static func missingVisibleRowID(
        in rows: [ChatStackRow],
        drawn: Set<String>,
        assistantStyle: Bool
    ) -> String? {
        guard drawn.count >= 2 else { return nil }
        var firstDrawn: Int?
        var lastDrawn: Int?
        for (index, row) in rows.enumerated() where row.expectsVisibleBox(assistantStyle: assistantStyle) {
            if drawn.contains(row.id) {
                if firstDrawn == nil { firstDrawn = index }
                lastDrawn = index
            }
        }
        guard let first = firstDrawn, let last = lastDrawn, last > first + 1 else { return nil }
        for index in (first + 1)..<last {
            let row = rows[index]
            if row.expectsVisibleBox(assistantStyle: assistantStyle), !drawn.contains(row.id) {
                return row.id
            }
        }
        return nil
    }

    /// Returns the first expected-visible row ID immediately older than `anchorID` when `anchorID` is drawn
    /// and the visible viewport extends past `anchorMaxY + spacing + requiredPeek`, yet zero older visible rows
    /// are reported in `drawn`. `knownNextHeight` guards against `threshold: 0.01` not firing yet when only a
    /// tiny strip (< 1–2%) of a multi-screen reply peeks onto screen.
    static func blankRowAboveAnchorID(
        in rows: [ChatStackRow],
        drawn: Set<String>,
        anchorID: String,
        anchorMaxY: CGFloat,
        visibleMaxY: CGFloat,
        spacing: CGFloat,
        margin: CGFloat = 48,
        knownNextHeight: CGFloat? = nil,
        assistantStyle: Bool
    ) -> String? {
        let requiredPeek = max(margin, (knownNextHeight ?? 0) * 0.02 + 16)
        guard drawn.contains(anchorID), visibleMaxY > anchorMaxY + spacing + requiredPeek,
              let anchorIndex = rows.firstIndex(where: { $0.id == anchorID }),
              anchorIndex + 1 < rows.count else { return nil }
        var firstExpectedOlder: String?
        for row in rows[(anchorIndex + 1)...] where row.expectsVisibleBox(assistantStyle: assistantStyle) {
            if firstExpectedOlder == nil { firstExpectedOlder = row.id }
            if drawn.contains(row.id) { return nil }
        }
        return firstExpectedOlder
    }

    /// Whether the flipped lazy stack placed its newest end inconsistently (by estimate or eviction):
    /// - the end sentinel moved off the stack's top (`startY`),
    /// - `newestLine` overlaps the sentinel (or sits past it when nothing is drawn in between),
    /// - when a pending/undelivered row sits directly before `newestLine`, `newestLine` overlaps it, leaves a blank
    ///   gap past it, or that leading row itself sits off `startY + spacing` when nothing is above it, or
    /// - a drawn `newestLine` expected to have visible height collapsed to <= 1 pt.
    static func isStartMisplaced(
        startY: CGFloat,
        newestLine: ChatRowSpan?,
        newestLineID: String?,
        beforeNewest: ChatRowSpan?,
        beforeNewestID: String?,
        beforeNewestIsFirst: Bool,
        newestAlone: Bool,
        newestDrawn: Bool,
        newestExpectedVisible: Bool,
        spacing: CGFloat,
        slack: CGFloat
    ) -> Bool {
        if abs(startY) > slack { return true }
        if let beforeNewestID, let before = beforeNewest, before.id == beforeNewestID {
            if beforeNewestIsFirst {
                let leadAfter = before.minY - startY - spacing
                if abs(leadAfter) > slack { return true }
            }
            if let newestLineID, let newest = newestLine, newest.id == newestLineID {
                let gapAfterBefore = newest.minY - before.maxY - spacing
                if abs(gapAfterBefore) > slack { return true }
            }
        }
        guard let newestLineID, let newest = newestLine, newest.id == newestLineID else { return false }
        if newestDrawn, newestExpectedVisible, newest.height <= 1 { return true }
        let after = newest.minY - startY - spacing
        return after < -slack || (after > slack && newestAlone)
    }

    /// Minimum distance from the newest end above which `rebuildListPreservingPosition` restores by row anchor
    /// instead of direct pixel offset.
    nonisolated static let directOffsetRestoreFloor: CGFloat = ChatListRebuildRestore.directOffsetRestoreFloor

    /// Selects a visible non-newest row in the current viewport (falling back to drawn non-newest rows) to anchor
    /// position restoration if direct pixel restoration cannot reach `savedGap` on a freshly rebuilt list.
    nonisolated static func visibleReadingAnchorID(
        stackRowIDs: [String],
        visibleLines: [String],
        drawnLines: [String],
        newestID: String
    ) -> String? {
        func pick(from candidates: [String]) -> String? {
            let set = Set(candidates)
            guard !set.isEmpty else { return nil }
            let ordered = stackRowIDs.filter { set.contains($0) && $0 != newestID }
            if !ordered.isEmpty {
                return ordered[ordered.count / 2]
            }
            return candidates.first { $0 != newestID }
        }
        return pick(from: visibleLines) ?? pick(from: drawnLines)
    }

    /// Selects the row ID to re-anchor on if `rebuildListPreservingPosition` restores via `position.scrollTo(id:anchor:)`.
    /// When the user is already scrolled far away from the newest end, anchoring on `newestID` yanks the list back
    /// toward the newest row; prefer the middle row currently visible in the viewport (`visibleLines`), then
    /// `drawnLines` (ordered newest-first by `stackRowIDs`), falling back to `newestID` when near the newest end or
    /// when no other row is visible/drawn.
    nonisolated static func misplacedStartAnchorID(
        savedGap: CGFloat,
        viewportHeight: CGFloat,
        stackRowIDs: [String],
        visibleLines: [String],
        drawnLines: [String],
        newestID: String
    ) -> String {
        guard savedGap > max(viewportHeight, directOffsetRestoreFloor) else { return newestID }
        return visibleReadingAnchorID(
            stackRowIDs: stackRowIDs,
            visibleLines: visibleLines,
            drawnLines: drawnLines,
            newestID: newestID
        ) ?? newestID
    }
}

/// One direct row of the flipped chat `LazyVStack`, newest first (`ChatView.chatRows`).
/// Keeping pending, undelivered, and transcript rows in a single flat `ForEach` keyed by the same `String`
/// scroll-target IDs avoids sibling-`ForEach` index shifts, nested empty `ForEach` containers, and UUID-vs-String
/// identity mismatches under `.scrollTargetLayout()`.
enum ChatStackRow: Identifiable {
    case live
    case retry(String)
    case sendFeedback(ChatSendFeedback.Phase)
    case startingTurn
    case pending(PendingMessage)
    case undelivered(UndeliveredMessage)
    case line(ChatLine)

    /// A hidden or not-yet-loaded work row cannot carry the live retry.
    static func standaloneRetry(_ label: String, lines: [ChatLine]) -> Self? {
        for line in lines.reversed() {
            if case .work(_, _, true, _, _) = line.content { return nil }
        }
        return .retry(label)
    }

    var id: String {
        switch self {
        case .live: "live"
        case .retry: "live-retry"
        case .sendFeedback: "send-feedback"
        case .startingTurn: "starting-turn"
        case .pending(let msg): msg.id.uuidString
        case .undelivered(let m): "undelivered-" + m.id
        case .line(let line): line.id
        }
    }

    /// Whether this row is guaranteed to lay out a non-empty visible box in the transcript stack.
    /// Rows that can legitimately resolve to `EmptyView` return `false` so missing-row detection never
    /// false-positives.
    func expectsVisibleBox(assistantStyle: Bool) -> Bool {
        switch self {
        case .live, .retry, .sendFeedback, .startingTurn:
            return false
        case .pending, .undelivered:
            return true
        case .line(let line):
            switch line.content {
            case .row(.assistant(let item)):
                return assistantStyle || VisibleText.any(item.text) // every row, on each visibility change: no copy of its text
            case .answerPart:
                return true
            case .row(.user(let item)):
                return !line.hidesPrompt && VisibleText.any(item.text)
            case .row(.recap), .row(.page):
                return true
            case .row(.image(let item)):
                return item.image != nil
            case .work, .workStep, .workEnd, .agentOut, .agents, .toolRun, .collaboration,
                 .day, .modeChange, .apiError, .recaps, .quick, .placeMap,
                 .supervision, .backgroundGroup, .backgroundFold, .backgroundFoldStatus,
                 .supervisionInput, .viewed, .turnChanges:
                return true
            case .toolViews(_, let views):
                return views.contains(where: ToolViews.hasDrawableContent)
            case .modelChange:
                return line.modelNames != nil
            #if canImport(PersonaAgentSwitch)
            case .engineSwitch, .engineHistoryNotice:
                return true
            #endif
            case .userImages(_, let items):
                return items.contains { $0.image != nil }
            case .row(.thinking), .row(.tools), .row(.notice), .row(.backgroundFold), .feed:
                return false
            }
        }
    }
}

/// How often the flipped stack was built again for each state of the list (#38608). Rows whose measured height keeps
/// changing (tables, answer parts) can stay misplaced however often they are built, which rebuilt the whole list every
/// second without end: after `limit` builds of one state it is left alone until the rows or the width change.
nonisolated struct ListMendBudget {
    nonisolated struct State: Equatable {
        var conversation: SessionKey
        var width: Int
        var rows: [String]
    }

    static let limit = 2
    /// States kept, the latest used last: a list flipping between a few states still runs out.
    static let remembered = 8
    private var spent: [(state: State, count: Int)] = []

    /// Takes one build for `state`; false when it has none left.
    mutating func spend(_ state: State) -> Bool {
        var entry = spent.firstIndex { $0.state == state }.map { spent.remove(at: $0) } ?? (state: state, count: 0)
        let allowed = entry.count < Self.limit
        if allowed { entry.count += 1 }
        spent.append(entry)
        if spent.count > Self.remembered { spent.removeFirst() }
        return allowed
    }
}

/// Content-space vertical span (`ChatPin.space`) reported by a single chat row.
nonisolated struct ChatRowSpan: Equatable, Sendable {
    var id: String
    var minY: CGFloat
    var maxY: CGFloat
    var height: CGFloat { maxY - minY }
}
