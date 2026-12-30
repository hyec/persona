import CoreGraphics
import Foundation
import PersonaKit
import PersonaModuleAPI
import PersonaWire

extension ChatLines {
    /// Claude Code writes a recap each time an idle session is looked at again: several in a row (nothing else
    /// between) are one line, like the background tasks' reports (2026-10-31: three While You Were Away lines stacked up).
    /// The line keeps the first recap's id, so it stays put as more arrive.
    static func foldRecaps(_ lines: [ChatLine]) -> [ChatLine] {
        var out: [ChatLine] = []
        out.reserveCapacity(lines.count)
        var run: [Item] = []
        func flush() {
            if run.count == 1 { out.append(.row(.recap(run[0]))) }
            if run.count > 1 { out.append(.recaps(id: "rc-" + run[0].id, items: run)) }
            run = []
        }
        for line in lines {
            if case .row(.recap(let i)) = line.content { run.append(i); continue }
            flush()
            out.append(line)
        }
        flush()
        return out
    }

    /// The newest recap shown open, in full, as the chat's last line (#1360): in the flow with the agent's words, so it
    /// scrolls with them and never covers them. Only while it is the last line and not closed (`pending`); the earlier
    /// recaps folded into the same line stay a one-line chip above it.
    struct OpenRecap: Equatable {
        /// The line drawn open (the folded line's id, or the single recap's).
        let line: String
        /// The recaps before it in the same line, oldest first; empty for a single recap.
        let earlier: [Item]
        let newest: Item
    }

    static func openRecap(_ lines: [ChatLine], pending: Item?) -> OpenRecap? {
        guard let pending, let last = lastOfChat(lines) else { return nil }
        switch last.content {
        case .row(.recap(let i)) where i.id == pending.id:
            return OpenRecap(line: last.id, earlier: [], newest: i)
        case .recaps(_, let items) where items.last?.id == pending.id:
            return OpenRecap(line: last.id, earlier: Array(items.dropLast()), newest: pending)
        default:
            return nil
        }
    }

    /// `APIErrorInfo.parse(text)`, asked only of a text that can be an API error (`mayBeAPIError`). The projection asks
    /// it of every reply in the chat each time the chat changes, and `parse` trims every text and lowercases each one
    /// that does not start with "API Error:" before it says no: a copy of every message, twice, on each page of older
    /// history in a long chat.
    nonisolated static func apiError(_ text: String?) -> APIErrorInfo? {
        guard let text, mayBeAPIError(text) else { return nil }
        return APIErrorInfo.parse(text)
    }

    /// False only for a text `APIErrorInfo.parse` turns down: every text it accepts starts, after white space, with
    /// "API Error:", the hub's Chinese form of it or, in any case, "This conversation was compacted natively by ".
    /// Only the first characters are read, never the whole text.
    nonisolated static func mayBeAPIError(_ text: String) -> Bool {
        let blank = CharacterSet.whitespacesAndNewlines
        var head = String.UnicodeScalarView()
        head.append(contentsOf: text.unicodeScalars.drop(while: { blank.contains($0) }).prefix(apiErrorHeadScalars))
        let start = String(head)
        return start.hasPrefix("API Error:") || start.hasPrefix("API 错误：") // i18n-ignore: the hub's notice, as `parse` matches it
            || start.lowercased().hasPrefix("this conversation was compacted natively by ")
    }

    /// Longer than the longest start `mayBeAPIError` looks for, so a prefix decides as the whole text would.
    nonisolated static let apiErrorHeadScalars = 64

    /// Claude Code's "API Error: …" answers and the hub's API error notices become error cards; the same error
    /// again right after, with nothing but a retry ("Continue") between, folds into the first with a count.
    static func foldAPIErrors(_ lines: [ChatLine]) -> [ChatLine] {
        var out: [ChatLine] = []
        out.reserveCapacity(lines.count)
        #if os(iOS)
        var receiptInput: Int?
        var clearedReceipts: Set<ChatQuestionReadTarget> = []
        #endif
        for original in lines {
            #if os(iOS)
            var line = original
            if let receipt = line.questionRead, clearedReceipts.contains(receipt) {
                line.questionRead = nil
                line.questionReadSpan = nil
            }
            #else
            let line = original
            #endif
            guard case .row(let r) = line.content, let item = r.errorCandidate, let info = ChatLines.apiError(item.text) else {
                #if os(iOS)
                if line.questionRead != nil, line.questionReadPart == nil { receiptInput = out.count }
                #endif
                out.append(line)
                continue
            }
            #if os(iOS)
            // A model error replaces the answer. Its input is no longer an eligible jump target.
            if let receipt = line.questionRead {
                clearedReceipts.insert(receipt)
                if let receiptInput, out.indices.contains(receiptInput), out[receiptInput].questionRead == receipt {
                    out[receiptInput].questionRead = nil
                }
            }
            #endif
            if let last = out.lastIndex(where: { if case .apiError = $0.content { true } else { false } }),
               case .apiError(let first, let prev, let n) = out[last].content, prev.signature == info.signature,
               out[(last + 1)...].allSatisfy(isRetry) {
                out.removeSubrange((last + 1)...)
                let opening = out[last].exchangeOpening
                out[last] = .apiError(item: first, info: info, count: n + 1)
                out[last].exchangeOpening = opening
                continue
            }
            var error = ChatLine.apiError(item: item, info: info, count: 1)
            error.exchangeOpening = line.exchangeOpening
            out.append(error)
        }
        return out
    }

    func inputActivity(_ row: ChatRow, live: Bool, replies: [ChatRow] = [], trailing: [ChatRow] = [],
                               following: ChatBlock? = nil) -> ChatLine {
        var line = ChatLine.row(row)
        guard collaborationRoles, case .user(let item) = row,
              let source = MessageSource.of(item), source.isCollaborationRole else { return line }
        let stopped = !live && (Self.interrupted(replies, trailing: trailing, following: following)
            || ChatLines.apiError(replies.last(where: { $0.errorCandidate != nil })?.errorCandidate?.text) != nil)
        let model = replies.reversed().lazy.flatMap(Self.transcriptItems).first { $0.model != nil }?.model
        line.supervisionActivity = SupervisionActivity(item: item, status: live ? .processing : stopped ? .stopped : .handled,
                                                       modelName: Fmt.model(model).map(replyModelName), sourceConversation: source.conversationID)
        return line
    }

    static func isRetry(_ line: ChatLine) -> Bool {
        guard case .row(.user(let i)) = line.content else { return false }
        let t = (i.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return ["继续", "重试", "再试一次", "continue", "retry", "go on", "続けて", "続行", "再試行", "もう一度"].contains(t) // i18n-ignore
    }

    /// Open work lines get their steps as lines of their own and a Collapse line after the last.
    func unfold(_ lines: [ChatLine], streaming: Bool = false, deferReports: Bool = false) -> [ChatLine] {
        var out: [ChatLine] = []
        out.reserveCapacity(lines.count)
        var index = lines.startIndex
        while index < lines.endIndex {
            let line = lines[index]
            index += 1
            if let processLayout, let exchange = line.processExchange {
                let start = index - 1
                while index < lines.endIndex, lines[index].processExchange == exchange { index += 1 }
                out += processRows(lines[start..<index], layout: processLayout, streaming: streaming)
                continue
            }
            if hidesThinkingRow(line) { continue }
            if deferReports {
                switch line.content {
                case .supervision, .backgroundFold:
                    out.append(line)
                    continue
                default: break
                }
            }
            if case .supervision(let id, let trace, _, let source) = line.content {
                out.append(line)
                if supervisionOpen(id) {
                    out += expandedRound(trace, source: source, activity: line.supervisionActivity, streaming: streaming)
                }
            } else if case .backgroundGroup(let id, let members, _, _) = line.content {
                out.append(line)
                if groupOpen(id, members: members) {
                    for member in members {
                        switch member {
                        case .round(let round):
                            if case .supervision(_, let trace, _, let source) = round.content {
                                out += expandedRound(trace, source: source, activity: round.supervisionActivity, streaming: streaming)
                            } else {
                                var child = round
                                child.inFoldedRound = true
                                out.append(child)
                            }
                        case .serverFold(let item):
                            out += backgroundFoldChildren(item, streaming: streaming)
                        case .feed(let item):
                            var child = ChatLine.feed(item)
                            child.inFoldedRound = true
                            out.append(child)
                        }
                    }
                }
            } else if case .backgroundFold(let item) = line.content {
                out.append(line)
                if supervisionOpen(line.id) {
                    out += backgroundFoldChildren(item, streaming: streaming)
                }
            } else {
                appendUnfolded(line, to: &out)
            }
        }
        return out
    }

    /// A page of background history bypasses `lines`, so reapply its prompt boundary before showing details.
    private func reportDetail(_ line: ChatLine) -> ChatLine {
        guard phoneProcess, case .row(.user(let item)) = line.content else { return line }
        var detail = Self.hidingPrompt(line)
        if MessageSource.of(item)?.kind == "scheduled_task" { detail.hidesPrompt = true }
        if detail.hidesPrompt { detail.compactSourceLabel = nil }
        return detail
    }

    /// Expands one quiet or background round's trace when its header is open; a supervision round shows its raw input,
    /// a background round its source block (`hidesPrompt`).
    func expandedRound(_ trace: [ChatLine], source: MessageSource?, activity: SupervisionActivity?,
                               streaming: Bool) -> [ChatLine] {
        let raw = trace.compactMap { child -> ChatLine? in
            if let input = activity, child.id == input.item.id { return nil }
            let detail = reportDetail(child)
            if source == nil, !(phoneProcess && detail.hidesPrompt), case .row(.user(let item)) = detail.content {
                return .supervisionInput(item)
            }
            return detail
        }
        return unfold(raw, streaming: streaming).map { child in
            var child = child
            child.inFoldedRound = true
            return child
        }
    }

    /// Lazily loaded children of one server-side background fold: loading/error/load-more rows, or its expanded items
    /// rendered with existing chat rows (work lines stay collapsed by default, inner work folds expand in session memory).
    func backgroundFoldChildren(_ fold: Item, streaming: Bool) -> [ChatLine] {
        guard fold.fold?.isBackground == true else { return [] }
        switch backgroundFoldStates[fold.id] {
        case .some(.loaded(let loaded)):
            var children: [ChatLine] = []
            if !loaded.items.isEmpty {
                let blocks = ChatBlock.build(ChatStore.buildRows(loaded.items))
                var builder = self
                builder.foldSupervision = false
                builder.foldBackground = false
                builder.timelinePolicy = nil
                builder.timelineEntries = []
                builder.main = false
                builder.childPlaces = []
                builder.childSessions = [:]
                builder.historyComplete = true
                let flat = Self.foldRecaps(Self.foldAPIErrors(builder.flatLines(blocks, live: nil, streaming: false)))
                children += builder.unfold(flat, streaming: false).map { child in
                    var child = reportDetail(child)
                    child.inFoldedRound = true
                    child.backgroundFoldParentID = fold.id
                    return child
                }
            }
            if loaded.more, let next = loaded.nextFrom {
                var more = ChatLine.backgroundFoldStatus(id: fold.id + "-more", fold: fold, notice: .more(nextFrom: next))
                more.inFoldedRound = true
                more.backgroundFoldParentID = fold.id
                children.append(more)
            }
            return children
        case .some(.failed(let message)):
            var row = ChatLine.backgroundFoldStatus(id: fold.id + "-failed", fold: fold, notice: .failed(message))
            row.inFoldedRound = true
            row.backgroundFoldParentID = fold.id
            return [row]
        case .some(.loading), .none:
            var row = ChatLine.backgroundFoldStatus(id: fold.id + "-loading", fold: fold, notice: .loading)
            row.inFoldedRound = true
            row.backgroundFoldParentID = fold.id
            return [row]
        }
    }

    /// The one disclosure rule shared by member rendering, the group button, accessibility state and taps.
    static func disclosureOpen(_ id: String, open: Set<String>, openAll: Bool,
                               timelinePolicy: UIPlacementTimelinePolicy?, phoneProcess: Bool) -> Bool {
        open.contains(id) != disclosureDefaultOpen(openAll: openAll, timelinePolicy: timelinePolicy,
                                                    phoneProcess: phoneProcess)
    }

    static func disclosureDefaultOpen(openAll: Bool, timelinePolicy: UIPlacementTimelinePolicy?,
                                      phoneProcess: Bool) -> Bool {
        openAll || (!phoneProcess && timelinePolicy?.initialDisclosure == .expanded)
    }

    /// Every key that can anchor a group's disclosure. A fresh feed group is named after its first member, so a
    /// late same-day card joining at the head changes the header id; an already-open group stays open because the
    /// user's anchor on any member key still counts.
    static func groupDisclosureKeys(id: String, members: [BackgroundFoldMember]) -> Set<String> {
        var keys: Set<String> = [id]
        for member in members {
            switch member {
            case .round(let line): keys.insert(line.id)
            case .serverFold(let item): keys.insert(item.id)
            case .feed(let item): keys.insert("feed-group-" + item.id)
            }
        }
        return keys
    }

    static func groupDisclosureOpen(id: String, members: [BackgroundFoldMember], open: Set<String>, openAll: Bool,
                                    timelinePolicy: UIPlacementTimelinePolicy?, phoneProcess: Bool) -> Bool {
        let keys = groupDisclosureKeys(id: id, members: members)
        return keys.contains(where: open.contains)
            != disclosureDefaultOpen(openAll: openAll, timelinePolicy: timelinePolicy, phoneProcess: phoneProcess)
    }

    private func supervisionOpen(_ id: String) -> Bool {
        Self.disclosureOpen(id, open: openSupervision, openAll: openAllSupervision,
                            timelinePolicy: timelinePolicy, phoneProcess: phoneProcess)
    }

    private func groupOpen(_ id: String, members: [BackgroundFoldMember]) -> Bool {
        Self.groupDisclosureOpen(id: id, members: members, open: openSupervision, openAll: openAllSupervision,
                                 timelinePolicy: timelinePolicy, phoneProcess: phoneProcess)
    }

    /// A layout can choose where a movable record goes; it cannot grant permission to move it.
    /// Read only the current projection's evidence so an update of the same ID can clear a lock.
    static func movable(_ entry: TimelineEntryMeta) -> Bool {
        !entry.id.rawValue.isEmpty && entry.eligibility == .movable && entry.lockReason == nil
            && UIPlacementTimelinePolicy.isConfigurable(entry.classId)
    }

    /// Display locks can outlive the layout that requested them. Keep one sorted prefix maximum
    /// per locked span, not one value per sequence number. A round or server fold may straddle a lock.
    struct PhoneTranscriptLocks {
        private var spans: [(start: Int64, through: Int64)] = []

        init(_ entries: [TimelineEntryMeta], relaysOnly: Bool = false) {
            for entry in entries where entry.anchor.sourceKind == .transcript {
                let anchor = entry.anchor
                guard let start = anchor.seq ?? anchor.throughSeq else { continue }
                let end = anchor.throughSeq ?? start
                if !ChatLines.movable(entry) || anchor.seq == nil || start <= 0 || start > end
                    || (relaysOnly && entry.classId != .conversationRelay) {
                    spans.append((min(start, end), max(start, end)))
                }
            }
            spans.sort { $0.start < $1.start }
            for i in spans.indices.dropFirst() {
                spans[i].through = max(spans[i - 1].through, spans[i].through)
            }
        }

        func overlaps(_ items: [Item]) -> Bool {
            guard !spans.isEmpty, let first = items.first else { return false }
            var low = first.seq, high = first.seq
            for item in items {
                low = min(low, item.seq)
                high = max(high, item.seq, item.fold?.throughSeq ?? item.seq)
            }
            var left = 0, right = spans.count
            while left < right {
                let mid = (left + right) / 2
                if spans[mid].start <= Int64(high) { left = mid + 1 } else { right = mid }
            }
            return left > 0 && spans[left - 1].through >= Int64(low)
        }
    }

    /// Finds the authoritative transcript `TimelineEntryMeta` overlapping a candidate round's sequence span.
    static func matchingTimelineMeta(for evidence: [Item],
                                             in entries: [TimelineEntryMeta]) -> TimelineEntryMeta? {
        guard !entries.isEmpty, let minSeq = evidence.map(\.seq).min(),
              let maxSeq = evidence.map({ max($0.seq, $0.fold?.throughSeq ?? $0.seq) }).max() else { return nil }
        let low = Int64(minSeq)
        let high = Int64(maxSeq)
        // Prefer any locked_outside/protected/unknown record overlapping the span so fail-visible always wins.
        var matchedMovable: TimelineEntryMeta?
        for entry in entries where entry.anchor.sourceKind == .transcript {
            let start = entry.anchor.seq ?? entry.anchor.throughSeq
            let end = entry.anchor.throughSeq ?? entry.anchor.seq
            guard let start, let end, start <= high && end >= low else { continue }
            if entry.eligibility != .movable || entry.lockReason != nil
                || entry.classId == .protected || entry.classId == .unknownValue {
                return entry
            }
            if matchedMovable == nil { matchedMovable = entry }
        }
        return matchedMovable
    }

    /// Finds the authoritative feed `TimelineEntryMeta` matching `item.id`. Fails closed on locked/protected/unknown.
    private static func matchingFeedTimelineMeta(for item: FeedItem,
                                                 in entries: [TimelineEntryMeta]) -> TimelineEntryMeta? {
        guard !entries.isEmpty else { return nil }
        var matchedMovable: TimelineEntryMeta?
        for entry in entries where entry.anchor.sourceKind == .feed && entry.anchor.itemId?.rawValue == item.id {
            if entry.eligibility != .movable || entry.lockReason != nil
                || entry.classId == .protected || entry.classId == .unknownValue {
                return entry
            }
            if matchedMovable == nil { matchedMovable = entry }
        }
        return matchedMovable
    }

    /// Coalesces consecutive non-user background activity between real user exchanges (and at the end) into one compact
    /// summary row with total count and category breakdown. Server background folds always group; client background
    /// rounds and automated inbox/routed feed receipts group when default background folding is on. Expanded group
    /// children (`inFoldedRound`) are carried along untouched.
    static func groupBackgroundActivity(_ lines: [ChatLine], enabled: Bool, open: Set<String> = [],
                                        openAll: Bool = false,
                                        timelinePolicy: UIPlacementTimelinePolicy? = nil,
                                        timelineEntries: [TimelineEntryMeta] = [],
                                        feedEvidence: FeedEvidence? = nil,
                                        phoneProcess: Bool = false,
                                        expandMember: ((BackgroundFoldMember) -> [ChatLine])? = nil) -> [ChatLine] {
        func isOpen(_ id: String) -> Bool {
            Self.disclosureOpen(id, open: open, openAll: openAll,
                                timelinePolicy: timelinePolicy, phoneProcess: phoneProcess)
        }
        func isGroupOpen(_ id: String, members: [BackgroundFoldMember]) -> Bool {
            Self.groupDisclosureOpen(id: id, members: members, open: open, openAll: openAll,
                                     timelinePolicy: timelinePolicy, phoneProcess: phoneProcess)
        }
        func isAutomatedFeed(_ item: FeedItem) -> Bool {
            item.sentByPersona && !item.relayedAnswer
        }
        func feedCategory(_ item: FeedItem) -> BackgroundFoldCategory {
            if item.inboxForwardStatus != nil || (item.text ?? "").hasPrefix("Inbox auto-forward (") {
                return .autoForward
            }
            return item.kind == .routed ? .autoRouted : .notice
        }
        func lineTimelineClass(_ line: ChatLine) -> TimelineEntryClass? {
            switch line.content {
            case .supervision:
                return line.timelineClass ?? line.backgroundCategory?.timelineClass
            case .backgroundFold(let item):
                if let policy = timelinePolicy,
                   let meta = matchingTimelineMeta(for: [item], in: timelineEntries) {
                    return policy.assess(meta).classId
                }
                let categories = (item.fold?.categories ?? []).filter { $0.count > 0 }
                if categories.count == 1, let only = categories.first {
                    return BackgroundFoldCategory(kind: only.kind).timelineClass
                }
                return nil
            case .feed(let item):
                if let policy = timelinePolicy {
                    return matchingFeedTimelineMeta(for: item, in: timelineEntries)
                        .flatMap { policy.assess($0).classId }
                }
                return feedCategory(item).timelineClass
            case .backgroundGroup(_, let members, _, _):
                var shared: TimelineEntryClass?
                for member in members {
                    let memberClass: TimelineEntryClass?
                    switch member {
                    case .round(let r):
                        memberClass = r.timelineClass ?? r.backgroundCategory?.timelineClass
                    case .feed(let item):
                        if let policy = timelinePolicy {
                            memberClass = matchingFeedTimelineMeta(for: item, in: timelineEntries)
                                .flatMap { policy.assess($0).classId }
                        } else {
                            memberClass = feedCategory(item).timelineClass
                        }
                    case .serverFold(let item):
                        if let policy = timelinePolicy,
                           let meta = matchingTimelineMeta(for: [item], in: timelineEntries) {
                            memberClass = policy.assess(meta).classId
                        } else {
                            let categories = (item.fold?.categories ?? []).filter { $0.count > 0 }
                            memberClass = categories.count == 1
                                ? BackgroundFoldCategory(kind: categories[0].kind).timelineClass : nil
                        }
                    }
                    guard let memberClass else { return nil }
                    if let existing = shared {
                        if existing != memberClass { return nil }
                    } else {
                        shared = memberClass
                    }
                }
                return shared
            default:
                return nil
            }
        }
        // The timeline's evidence for dispatch cards, indexed once per pass rather than for each card.
        var builtEvidence: FeedEvidence??
        func dispatchEvidence() -> FeedEvidence? {
            if let feedEvidence { return feedEvidence }
            if let built = builtEvidence { return built }
            let evidence = timelineEntries.isEmpty ? nil : FeedEvidence(timelineEntries, enabled: true, pending: nil)
            builtEvidence = .some(evidence)
            return evidence
        }
        func isGroupable(_ line: ChatLine) -> Bool {
            guard !line.inFoldedRound else { return false }
            switch line.content {
            case .backgroundGroup: return true
            case .backgroundFold: return true
            case .supervision: return enabled && line.backgroundCategory != nil
            case .feed(let item):
                guard enabled else { return false }
                if isAutomatedFeed(item) {
                    if let feedEvidence { return feedEvidence.allows(item, policy: timelinePolicy) }
                    if let timelinePolicy {
                        guard let meta = matchingFeedTimelineMeta(for: item, in: timelineEntries),
                              case .inside = timelinePolicy.assess(meta) else { return false }
                        return true
                    }
                    return true
                }
                guard item.kind == .plan || item.kind == .task else { return false }
                guard let evidence = dispatchEvidence() else { return false }
                return evidence.certifiesSettledDispatch(item, policy: timelinePolicy)
                    && evidence.allows(item, policy: timelinePolicy)
            default: return false
            }
        }
        func canJoin(_ candidate: ChatLine, first: ChatLine?) -> Bool {
            guard let first else { return true }
            guard let grouping = timelinePolicy?.grouping else { return true }
            switch grouping {
            case .adjacent: return true
            case .sameClass:
                guard let a = lineTimelineClass(first), let b = lineTimelineClass(candidate) else { return false }
                return a == b
            case .single, .unknown: return false
            }
        }
        func memberKey(_ member: BackgroundFoldMember) -> String {
            switch member {
            case .round(let line): return "round:" + line.id
            case .serverFold(let item): return "fold:" + item.id
            case .feed(let item): return "feed:" + item.id
            }
        }
        func members(of lines: [ChatLine]) -> [BackgroundFoldMember] {
            var out: [BackgroundFoldMember] = []
            var seen: Set<String> = []
            func append(_ member: BackgroundFoldMember) {
                guard seen.insert(memberKey(member)).inserted else { return }
                out.append(member)
            }
            for line in lines {
                switch line.content {
                case .backgroundGroup(_, let existing, _, _):
                    // Merge the existing group's members, keeping feed entries already inside.
                    for member in existing { append(member) }
                case .supervision:
                    append(.round(line))
                case .backgroundFold(let item):
                    append(.serverFold(item))
                case .feed(let item):
                    append(.feed(item))
                default:
                    break
                }
            }
            return out
        }
        func isLive(_ member: BackgroundFoldMember) -> Bool {
            if case .round(let line) = member, case .supervision(_, _, let live, _) = line.content { return live }
            return false
        }
        func feedChild(_ item: FeedItem) -> ChatLine {
            var child = ChatLine.feed(item)
            child.inFoldedRound = true
            return child
        }
        // A group header and any expanded children following it are one unit. The unit's membership never depends
        // on whether it is open: opening only decides whether its children are drawn.
        func groupChildren(_ units: [(line: ChatLine, children: [ChatLine])], id: String,
                           members: [BackgroundFoldMember], open: Bool) -> [ChatLine] {
            guard open else { return [] }
            var rows: [ChatLine] = []
            var seen: Set<String> = []
            func append(_ child: ChatLine) {
                guard child.id != id, seen.insert(child.id).inserted else { return }
                rows.append(child)
            }
            if let expandMember {
                // Draw every child from the final merged group's open state, in member order, so a background
                // report that was collapsed before merging still shows its details beside the task cards.
                for member in members {
                    switch member {
                    case .round, .serverFold:
                        for child in expandMember(member) { append(child) }
                    case .feed(let item):
                        append(feedChild(item))
                    }
                }
                return rows
            }
            for unit in units {
                for child in unit.children { append(child) }
                switch unit.line.content {
                case .backgroundGroup(_, let existing, _, _):
                    let carried = Set(unit.children.map(\.id))
                    for member in existing {
                        if case .feed(let item) = member {
                            let child = feedChild(item)
                            if !carried.contains(child.id) { append(child) }
                        }
                    }
                case .feed(let item):
                    append(feedChild(item))
                default:
                    break
                }
            }
            return rows
        }
        var out: [ChatLine] = []
        // The ids of the lines already out, kept as they go out: a set of them all for each group grew with the square
        // of a long conversation's background rounds.
        var outIDs: Set<String> = []
        func emit(_ line: ChatLine) {
            out.append(line)
            outIDs.insert(line.id)
        }
        var index = 0
        while index < lines.count {
            let line = lines[index]
            guard isGroupable(line) else {
                emit(line)
                index += 1
                continue
            }
            var units: [(line: ChatLine, children: [ChatLine])] = []
            while index < lines.count, isGroupable(lines[index]),
                  canJoin(lines[index], first: units.first?.line) {
                let candidate = lines[index]
                index += 1
                var children: [ChatLine] = []
                while index < lines.count, lines[index].inFoldedRound {
                    children.append(lines[index])
                    index += 1
                }
                units.append((candidate, children))
            }
            let run = units.map(\.line)
            let only = run.count == 1 ? run[0] : nil
            if let only, case .feed(let item) = only.content, isAutomatedFeed(item) {
                // A lone automated feed receipt keeps its existing line.
                emit(only)
                continue
            }
            let merged = members(of: run)
            let resolvedLive = merged.contains(where: isLive)
            let summary = BackgroundFoldSummary.make(members: merged, live: resolvedLive)
            // Keep an existing group's id when a feed receipt beside it joins it, so the open state stays on the
            // same header on every render. The id must never equal any child row's id.
            var reserved: Set<String> = []
            for unit in units {
                for child in unit.children { reserved.insert(child.id) }
                if case .feed(let item) = unit.line.content { reserved.insert("feed-" + item.id) }
            }
            for member in merged {
                if case .feed(let item) = member { reserved.insert("feed-" + item.id) }
            }
            let existingIDs = run.compactMap { line -> String? in
                guard case .backgroundGroup(let id, _, _, _) = line.content else { return nil }
                return id
            }
            let baseID: String
            if let existing = existingIDs.first {
                baseID = existing
            } else if let first = merged.first {
                switch first {
                case .round(let member): baseID = member.id
                case .serverFold(let item): baseID = item.id
                case .feed(let item): baseID = "feed-group-" + item.id
                }
            } else {
                baseID = line.id
            }
            func isReserved(_ id: String) -> Bool { outIDs.contains(id) || reserved.contains(id) }
            let id: String
            if !isReserved(baseID) {
                id = baseID
            } else {
                var attempt = baseID + "-group"
                var suffix = 2
                while isReserved(attempt) {
                    attempt = baseID + "-group-\(suffix)"
                    suffix += 1
                }
                id = attempt
            }
            emit(.backgroundGroup(id: id, members: merged, live: resolvedLive, summary: summary))
            for child in groupChildren(units, id: id, members: merged, open: isGroupOpen(id, members: merged)) { emit(child) }
        }
        return out
    }

    func appendUnfolded(_ line: ChatLine, to out: inout [ChatLine]) {
        // A role-only exchange can still anchor a child session. If no child was placed, it has no work row.
        if collaborationRoles, case .work(_, let items, false, _, _) = line.content, items.isEmpty { return }
        out.append(line)
        if case .work(let id, let items, let live, _, _) = line.content, isOpen(id, live: live), !items.isEmpty {
            // The BeautifulUI style folds runs of tool calls into a line of chips; the others list every step.
            let plan = ChatPlan.card(in: items)
            let items = items.filter { !$0.isPlanResult }
            guard !items.isEmpty else { return }
            let stepsAt = out.count
            out += Self.gridAgents(chipRuns ? runLines(group: id, items: items, plan: plan)
                : items.enumerated().map { index, item in
                    .workStep(group: id, item: item, first: index == 0, plan: plan?.callID == item.id ? plan : nil)
                })
            if collaborationRoles {
                // A dispatch attempt stays with the execution trace, as a quiet role row the Web draws inside the fold.
                for index in stepsAt..<out.count {
                    guard case .workStep(_, .step(.call(let call)), _) = out[index].content,
                          let handle = CollaborationCall.handle(call) else { continue }
                    out[index].collaborationTrace = CollaborationCall(call, handle: handle)
                }
            }
            out.append(.workEnd(group: id, count: items.reduce(0) { n, item in
                if case .step(.folded(let f)) = item { n + (f.fold.map { $0.tools + $0.thoughts } ?? 1) } else { n + 1 }
            }, files: chipRuns ? Self.changedFiles(items) : [])) // the BeautifulUI style shows them
        }
    }

    /// Running and completed work lines both stay folded until the user opens them.
    func isOpen(_ work: String, live: Bool) -> Bool {
        openWork.contains(work) != openAll
    }

    /// An open work line's subagents launched one after another share one line, their cards in a grid under "Running
    /// 3 agents" (#5602, as the web); one alone stays a step of its own.
    static func gridAgents(_ steps: [ChatLine]) -> [ChatLine] {
        var out: [ChatLine] = []
        var run: [(group: String, call: ToolCall, first: Bool, line: ChatLine)] = []
        func flush() {
            if run.count > 1 {
                out.append(.agents(group: run[0].group, calls: run.map(\.call), first: run[0].first, alone: false))
            } else {
                out += run.map(\.line)
            }
            run = []
        }
        for line in steps {
            if case .workStep(let group, .step(.call(let c)), let first) = line.content, SubagentCard.isAgent(c) {
                run.append((group, c, first, line))
                continue
            }
            flush()
            out.append(line)
        }
        flush()
        return out
    }

    /// The files a work line's edits and writes changed, in the order first touched, with the lines added and removed
    /// (the counts its diffs show, `ToolDiffMemo`). Failed edits changed nothing and are left out.
    static func changedFiles(_ items: [WorkItem]) -> [ChangedFile] {
        var out: [ChangedFile] = []
        for item in items {
            guard case .step(.call(let c)) = item, !c.isError,
                  ["Edit", "MultiEdit", "Write", "NotebookEdit"].contains(ToolPresentation.baseName(c.name)),
                  let path = c.input["file_path"]?.string ?? c.input["notebook_path"]?.string, !path.isEmpty else { continue }
            let d = ToolRunSummary.diff(c)
            if let n = out.firstIndex(where: { $0.path == path }) {
                out[n].adds += d.adds
                out[n].dels += d.dels
            } else {
                out.append(ChangedFile(path: path, adds: d.adds, dels: d.dels))
            }
        }
        return out
    }

    /// An open work line's steps: two or more tool calls in a row fold into one line of chips (`ToolRunRow`); opened,
    /// their rows follow it, one lazy line per call as before. Thoughts, notices and words stay lines of their own, and
    /// so does a call that went to the background: its row says how the task went (Background · Done).
    func runLines(group: String, items: [WorkItem], plan: ChatPlan?) -> [ChatLine] {
        var out: [ChatLine] = []
        for piece in runs(items, planCallID: plan?.callID) {
            switch piece {
            case .item(let n):
                let item = items[n]
                out.append(.workStep(group: group, item: item, first: n == 0, plan: plan?.callID == item.id ? plan : nil))
            case .run(let calls, let start, let key):
                guard calls.count > 1 else {
                    out.append(.workStep(group: group, item: .step(.call(calls[0])), first: start == 0))
                    continue
                }
                let id = group + "/run-" + key
                let open = isRunOpen(id)
                out.append(.toolRun(id: id, calls: calls, open: open, first: start == 0))
                if open { out += calls.map { .workStep(group: group, item: .step(.call($0)), first: false) } }
            }
        }
        return out
    }

    /// A work line's steps cut into runs of calls that fold together and the steps between them.
    private enum RunPiece { case item(Int), run([ToolCall], start: Int, key: String) }

    /// Each run's key is its first call's id, except the first run of a stretch of calls, which takes the stretch's
    /// first call: a call that goes to the background leaves its run (its row says how the task went), and when it was
    /// the first one the run went on under a new id and an opened run closed (#5602). Now it keeps the id it had.
    private func runs(_ items: [WorkItem], planCallID: String?) -> [RunPiece] {
        var out: [RunPiece] = []
        var run: [ToolCall] = []
        var runStart = 0
        var stretch: String? // the first call of the calls in a row so far, until a run takes it
        var inStretch = false
        func flush() {
            guard let first = run.first else { return }
            if run.count > 1 {
                out.append(.run(run, start: runStart, key: stretch ?? first.id))
                stretch = nil
            } else {
                out.append(.run(run, start: runStart, key: first.id))
            }
            run = []
        }
        for (n, item) in items.enumerated() where !item.isPlanResult {
            guard case .step(.call(let c)) = item else {
                flush()
                stretch = nil
                inStretch = false
                out.append(.item(n))
                continue
            }
            if !inStretch { stretch = c.id }
            inStretch = true
            // Keep subagent cards and tappable plan rows out of grouped tool runs.
            if foldsIntoRun(c), !SubagentCard.isAgent(c), c.id != planCallID,
               !(collaborationRoles && CollaborationCall.handle(c) != nil),
               ToolPresentation.baseName(c.name) != "TodoWrite" {
                if run.isEmpty { runStart = n }
                run.append(c)
                continue
            }
            flush()
            out.append(.item(n))
        }
        flush()
        return out
    }

    func isRunOpen(_ id: String) -> Bool { openRuns.contains(id) != openAllRuns }

    /// The run line (`runLines`) a call is folded into, if it is.
    func runID(holding call: String, group: String, items: [WorkItem]) -> String? {
        for case .run(let calls, _, let key) in runs(items, planCallID: ChatPlan.card(in: items)?.callID) where calls.count > 1 && calls.contains(where: { $0.id == call }) {
            return group + "/run-" + key
        }
        return nil
    }

    static func viewed(_ id: String, _ work: [WorkItem]) -> [ChatLine] {
        let images = ViewedImages.of(work)
        return images.isEmpty ? [] : [.viewed(id: id, images: images)]
    }

    static func toolViews(_ id: String, _ work: [WorkItem]) -> [ChatLine] {
        let views = ToolViews.of(work)
        return views.isEmpty ? [] : [.toolViews(id: id, views: views)]
    }

    static func photos(_ rows: [ChatRow]) -> [Item] {
        rows.compactMap { r -> Item? in
            if case .image(let i) = r, i.role == "user", i.toolUseID == nil, i.image != nil { return i }
            return nil
        }
    }

    /// A compaction (`Item.compact`), as a work line holds it.
    static func isCompaction(_ w: WorkItem) -> Bool {
        if case .step(.thought(let i)) = w, i.compact != nil { return true }
        return false
    }

    func isWorkAfterNarration(_ row: ChatRow) -> Bool {
        switch row {
        case .tools(let steps):
            return steps.contains { step in
                if case .planResult = step { return false }
                guard collaborationRoles, case .call(let call) = step else { return true }
                return CollaborationCall.handle(call) == nil
            }
        case .thinking(let item): return VisibleText.any(item.text)
        case .notice(let item): return item.compact == nil && !SubagentDelivery.isWake(row) && !Self.isEnglishInterrupt(row)
        default: return false
        }
    }

    /// Preserve one work disclosure per exchange and the order of the role rows around its first ordinary step.
    func activityLines(_ items: [WorkItem]) -> (work: [WorkItem], collaboration: [ChatLine], workOffset: Int?) {
        guard collaborationRoles else { return (items, [], nil) }
        var work: [WorkItem] = []
        var collaboration: [ChatLine] = []
        var workOffset: Int?
        for item in items {
            // Only a successful spawn stands for its launched child. Plans, Agent starts and failed spawns stay in the
            // work summary, where the expanded trace draws them as quiet role rows (the Web's `isStandaloneCollaboration`).
            if case .step(.call(let call)) = item, CollaborationCall.isStandalone(call),
               let handle = CollaborationCall.handle(call) {
                collaboration.append(.collaboration(call, handle: handle))
            } else {
                if workOffset == nil { workOffset = collaboration.count }
                work.append(item)
            }
        }
        return (work, collaboration, workOffset)
    }

    /// ChatStore leaves the hub's localized English interruption in the exchange's ordered rows; the CJK notices
    /// arrive as trailing rows. Both forms are the transcript's interrupt notice (`isTurnInterrupt`).
    private static func isEnglishInterrupt(_ row: ChatRow) -> Bool {
        if case .notice(let item) = row { return item.modelRefusal == nil && isTurnInterrupt(item) }
        return false
    }

    static func interrupted(_ rows: [ChatRow], trailing: [ChatRow], following: ChatBlock?) -> Bool {
        let notice = trailing.last { row in
            if case .notice(let item) = row { return item.modelRefusal == nil && isTurnInterrupt(item) }
            return false
        }
        let stop = [notice, rows.last(where: isEnglishInterrupt)].compactMap { row -> Int? in
            if case .notice(let item)? = row { return item.seq }
            return nil
        }.max()
        guard let stop else { return false }
        let nextRow: ChatRow?
        switch following {
        case .row(let row): nextRow = row
        case .turn(let turn): nextRow = turn.ordered.first ?? turn.trailing.first
        case nil: nextRow = nil
        }
        let nextSequence = nextRow.flatMap { transcriptItems($0).first?.seq }
        func followsStop(_ item: Item) -> Bool { item.seq >= stop }
        func resultFollowsStop(_ item: Item) -> Bool {
            // A result can be attached to this call even when it arrived in a later exchange.
            followsStop(item) && (nextSequence.map { item.seq < $0 } ?? true)
        }
        return !rows.contains { row in
            guard case .tools(let steps) = row else {
                return !isEnglishInterrupt(row) && transcriptItems(row).contains(where: followsStop)
            }
            return steps.contains { step in
                switch step {
                case .call(let call):
                    return followsStop(call.use) || call.result.map(resultFollowsStop) == true
                        || call.results.contains(where: resultFollowsStop)
                case .thought(let item), .folded(let item), .planResult(let item): return followsStop(item)
                }
            }
        }
    }

    /// What a work line folds from these rows: tools, thoughts, notices and the agent's words.
    static func workItems(_ rows: [ChatRow]) -> [WorkItem] {
        var items: [WorkItem] = []
        for r in rows {
            switch r {
            case .thinking(let i):
                if VisibleText.any(i.text) { items.append(.step(.thought(i))) }
            case .tools(let steps): items += steps.map { .step($0) }
            case .notice(let i):
                if !SubagentDelivery.isWake(r) { items.append(.step(.thought(i))) }
            case .assistant(let i): items.append(.text(i))
            default: break
            }
        }
        return items
    }

    /// A turn cut at each message: (message, what came after it until the next one).
    static func segments(_ ordered: [ChatRow]) -> [(user: ChatRow?, rows: [ChatRow])] {
        var out: [(user: ChatRow?, rows: [ChatRow])] = []
        var user: ChatRow?
        var rows: [ChatRow] = []
        var started = false
        for r in ordered {
            if case .user = r {
                if started { out.append((user, rows)) }
                user = r
                rows = []
            } else {
                rows.append(r)
            }
            started = true
        }
        if started { out.append((user, rows)) }
        return out
    }
}

/// A file a work line changed: its path and the lines added and removed.
nonisolated struct ChangedFile: Hashable, Sendable {
    var path: String
    var adds: Int
    var dels: Int
}
