import CoreGraphics
import Foundation
import PersonaKit
import PersonaModuleAPI
import PersonaWire

/// The chat as a flat list of lines (`ChatLine`), from the store's blocks: every message of a turn opens its own
/// exchange — the message, one work line for what the agent did after it, the agent's last words. Open work lines get
/// their steps as lines. A plain function of the blocks and what is open, so `ChatView` memoizes it by
/// `ChatStore.version` (`ChatScratch.LinesKey`) and `ChatLinesTests` checks it without a view.
struct ChatLines {
    enum Placeholder: Equatable { case loading, empty, historyNotFound, none }

    /// Feed cards and messages still arriving are content too, even before transcript history has loaded.
    static func placeholder(lines: [ChatLine], hasTranscript: Bool, hasPending: Bool,
                            hasLiveText: Bool, loadedOnce: Bool, historyNotFound: Bool = false) -> Placeholder {
        guard lines.isEmpty, !hasTranscript, !hasPending, !hasLiveText else { return .none }
        if historyNotFound { return .historyNotFound } // replaces the blank area with a hint and Retry (#28506)
        return loadedOnce ? .empty : .loading
    }

    /// Group only adjacent provenance rows after feed/date insertion. A reply, work line, genuine user input or
    /// date separator starts a new run even when the next relay has the same title.
    static func sourceRuns(_ lines: [ChatLine], compactBackgroundSources: Bool = false) -> [ChatLine] {
        var previous: String?
        return lines.map { original in
            var line = original
            let source: MessageSource?
            if case .row(.user(let item)) = line.content {
                source = MessageSource.of(item)
                if compactBackgroundSources, !line.inFoldedRound { line.compactSourceLabel = source?.compactLabel(item) }
            } else { source = nil }
            line.showsSource = source == nil || source?.identity != previous
            previous = source?.identity
            return line
        }
    }

    /// The lines without the raw closeout of the last reply (#3612): the card in the chat's
    /// header says it, so the reply does not say it again as text. Exactly that block goes (`Closeout.strip`), from
    /// the last exchange's last words only; a reply that was nothing but the block is not drawn at all. An earlier
    /// turn's block stays as it was written: the card is about the turn that just ended.
    /// What `hidingCloseout` adds to the id of the reply it draws without its block.
    static let closeoutShownSuffix = "#closeout-shown"

    static func hidingCloseout(_ lines: [ChatLine]) -> [ChatLine] {
        for index in lines.indices.reversed() {
            switch lines[index].content {
            case .row(.assistant(let item)):
                guard let text = item.text else { return lines }
                let stripped = Closeout.strip(text, complete: item.fullSize == nil)
                guard stripped != text else { return lines }
                var out = lines
                if stripped.isEmpty, item.fullSize == nil {
                    let removed = out.remove(at: index)
                    for i in out.indices where out[i].pageOwnerID == item.id {
                        out[i].pageOwnerID = nil
                    }
                    #if os(iOS)
                    if let receipt = removed.questionRead {
                        let remaining = out.indices.filter { out[$0].questionRead == receipt && out[$0].questionReadPart != nil }
                        if remaining.isEmpty {
                            for i in out.indices where out[i].questionRead == receipt {
                                out[i].questionRead = nil
                                out[i].questionReadSpan = nil
                            }
                        } else {
                            let span: ChatQuestionReadSpan? = remaining.count > 1
                                ? ChatQuestionReadSpan(firstID: out[remaining[0]].id, lastID: out[remaining[remaining.count - 1]].id)
                                : nil
                            for i in remaining { out[i].questionReadSpan = span }
                        }
                    }
                    #endif
                } else {
                    var shown = item
                    shown.text = stripped
                    // Its own id for what is worked out from the words: a message's Markdown is kept by its id
                    // (`RowMemo`, filled off the main thread as items arrive), which may already hold the reply with
                    // its block, and that was drawn in place of these words. The line keeps the reply's id, so the
                    // list keeps its place when the card comes or goes.
                    shown.id = item.id + Self.closeoutShownSuffix
                    var line = ChatLine.replacing(lines[index], with: .assistant(shown))
                    line.showsSource = lines[index].showsSource
                    out[index] = line
                }
                return out
            case .row(.user), .supervisionInput:
                return lines // a message after the last reply: that exchange has no closing words yet
            default:
                continue
            }
        }
        return lines
    }

    /// Work lines the user opened; `openAll` flips them all (DEBUG `-openAllWork`).
    var openWork: Set<String>
    var openAll = false
    /// Runs of tool calls the user opened; `openAllRuns` flips them all (DEBUG `-showRunsOpen`).
    var openRuns: Set<String> = []
    var openAllRuns = false
    /// Display-only: Original keeps every transcript record; decoding never mutates the store.
    var botmuxMode: BotmuxDisplayMode = .original
    var botmuxSession = false
    /// BeautifulUI folds two or more tool calls in a row into a line of chips.
    var chipRuns = false
    /// Whether a call can join a run: a call that went to the background stays on its own line.
    var foldsIntoRun: (ToolCall) -> Bool = { _ in true }
    var collaborationRoles = false

    /// Folded children placed into the exchanges that were going on when they started. Empty for every other chat.
    var childPlaces: [ChildSessions.Place] = []
    var childSessions: [SessionKey: Session] = [:]
    /// History has been read back to the start, so a child that started earlier can sit in the first exchange.
    var historyComplete = false
    /// Emit a compact Changed Files card after the final answer of each completed Agent exchange (#12016).
    /// Always false for Assistant conversations and subagent views.
    var includeTurnChanges = false
    /// Session working directory used to normalize relative edit paths and relativize displayed file paths.
    var turnChangesCwd: String? = nil
    var processLayout: MessageProcessLayout?

    /// The two read-only views of the main conversation. A completed silent round is removed before `unfold`, so an
    /// open work/supervision flag cannot put its tool rows back into the default timeline.
    enum Presentation {
        case timeline, backgroundActivity
    }

    /// A feed card written during one silent round. `end` is the next real input (exclusive), or nil while no later
    /// real input is loaded; the half-open interval keeps a card at the next input in that next exchange.
    struct ActivityInterval: Equatable {
        var start: Date
        /// Nil while no later real input is loaded: the interval remains open on the right.
        var end: Date?
        func contains(_ at: Date) -> Bool { start <= at && (end.map { at < $0 } ?? true) }
    }

    struct Projection {
        var timeline: [ChatLine]
        var activity: [ChatLine]
        var intervals: [ActivityInterval]

        /// Both pages must apply the same protection before splitting on time. A layout's choice
        /// of group is a later decision; a movable silent receipt still goes with its own round.
        func feed(_ cards: [FeedItem], for presentation: Presentation, evidence: FeedEvidence) -> [FeedItem] {
            guard !intervals.isEmpty else { return feed(cards, for: presentation) }
            let eligible = cards.filter { item in
                guard Self.movesToActivity(item), evidence.allows(item) else { return false }
                if item.kind == .plan || item.kind == .task {
                    return evidence.certifiesSettledDispatch(item)
                }
                return true
            }
            let activity = feed(eligible, for: .backgroundActivity)
            guard presentation == .timeline else { return activity }
            guard !activity.isEmpty else { return cards }
            let moved = Set(activity.map(\.id))
            return cards.filter { !moved.contains($0.id) }
        }

        /// Task hand-offs, routed messages and answered cards produced by a silent round move with it. Plans,
        /// messages, notices and briefs remain ordinary user-facing content and never leave the default timeline.
        func feed(_ feed: [FeedItem], for presentation: Presentation) -> [FeedItem] {
            feed.filter { item in
                let hidden = Self.movesToActivity(item) && intervals.contains { $0.contains(item.at) }
                switch presentation {
                case .timeline: return !hidden
                case .backgroundActivity: return hidden
                }
            }
        }

        private static func movesToActivity(_ item: FeedItem) -> Bool {
            switch item.kind {
            case .task, .routed, .answered: true
            default: false
            }
        }
    }

    /// The lines of these blocks with the open work lines unfolded.
    func build(_ blocks: [ChatBlock], live: String?, streaming: Bool = false,
               presentation: Presentation = .timeline) -> [ChatLine] {
        let split = projection(blocks, live: live, streaming: streaming, presentation: presentation)
        switch presentation {
        case .timeline: return split.timeline
        case .backgroundActivity: return split.activity
        }
    }

    /// Split only after folded children have been inserted into their rounds, and before either side is unfolded.
    func projection(_ blocks: [ChatBlock], live: String?, streaming: Bool = false,
                    presentation: Presentation? = nil, activityPolicy: UIPlacementTimelinePolicy? = nil) -> Projection {
        var classifier = self
        if phoneActivity, presentation == .backgroundActivity { classifier.timelinePolicy = activityPolicy }
        let built = classifier.lines(blocks, live: live, streaming: streaming)
        let placed = childPlaces.isEmpty ? built : ChildSessionLines.insert(built, places: childPlaces, sessions: childSessions, complete: historyComplete)
        let showTimeline = presentation != .backgroundActivity
        let showActivity = presentation != .timeline
        func timelineRows(_ rows: [ChatLine]) -> [ChatLine] {
            guard showTimeline else { return [] }
            // Keep each report at its own time until the phone has interleaved the feed. Opening a report
            // must not turn its children into new inputs or move a receipt across the next exchange.
            if phoneProcess { return unfold(rows, streaming: streaming, deferReports: true) }
            let grouped = Self.groupBackgroundActivity(rows, enabled: foldBackground || timelinePolicy != nil,
                                                       open: openSupervision, openAll: openAllSupervision,
                                                       timelinePolicy: timelinePolicy, timelineEntries: timelineEntries,
                                                       phoneProcess: phoneProcess)
            return unfold(grouped, streaming: streaming)
        }
        // Only Main needs a second projection and the receipt index used to find it.
        guard main else {
            return Projection(timeline: timelineRows(placed), activity: [], intervals: [])
        }
        let all = blocks.flatMap(Self.transcriptItems)
        let results = all.reduce(into: [String: Item]()) { out, item in
            if item.kind == .toolResult, let id = item.toolUseID { out[id] = item }
        }
        let attentionReply = latestReplyNeedsAttention && foldRoutineRelayReplies ? all.last(where: Supervision.isAnswerText)?.id : nil
        let nextInputs = NextInputIndex(all)
        var timeline: [ChatLine] = []
        var activity: [ChatLine] = []
        var intervals: [ActivityInterval] = []
        for line in placed {
            guard main, case .supervision(_, let trace, let running, let source) = line.content else {
                timeline.append(line)
                continue
            }
            let quietRelay = foldRoutineRelayReplies && source?.kind == "conversation"
            // Reaction lines were admitted only after validating the complete raw round below.
            guard source?.kind == "reaction" || Supervision.completedSilent(trace.flatMap(Self.lineItems), results: results, live: running, showReply: { item in
                !quietRelay || item.id == attentionReply || ChatLines.apiError(item.text) != nil
            }, needsAttention: { item in
                item.id == attentionReply || ChatLines.apiError(item.text) != nil
            }, keepsFormalReply: !detachBackground) else {
                timeline.append(line)
                continue
            }
            activity.append(line)
            if let interval = Self.activityInterval(trace: trace, nextInputs: nextInputs) { intervals.append(interval) }
        }
        let activityGrouped = Self.groupBackgroundActivity(activity, enabled: foldBackground, open: openSupervision,
                                                           openAll: openAllSupervision, phoneProcess: phoneProcess)
        return Projection(timeline: timelineRows(timeline), activity: showActivity ? unfold(activityGrouped) : [], intervals: intervals)
    }

    /// The half-open timestamp span of one silent round in the loaded transcript.
    static func activityInterval(trace: [ChatLine], nextInputs: NextInputIndex) -> ActivityInterval? {
        let evidence = trace.flatMap(Self.lineItems)
        guard let start = evidence.first(where: { $0.ts != nil })?.ts else { return nil }
        var end: Date?
        if let last = evidence.max(by: { ($0.seq, $0.part) < ($1.seq, $1.part) }),
           let next = nextInputs.first(after: (last.seq, last.part)) {
            end = next.ts
        }
        return ActivityInterval(start: start, end: end)
    }

    /// The transcript's real inputs in order, each with the largest position (seq, part) up to it, so that the first
    /// input after a position is a binary search. Each quiet round of Persona's conversation looks for the input after
    /// it; a scan of the whole transcript for each (`Item.part` parsing every id on the way) grew with the square of a
    /// long conversation, on every page of older history.
    nonisolated struct NextInputIndex {
        private var inputs: [Item] = []
        private var reached: [(seq: Int, part: Int)] = []

        init(_ all: [Item]) {
            for item in all where item.isUserInput {
                let position = (seq: item.seq, part: item.part)
                let before = reached.last ?? position
                inputs.append(item)
                reached.append(before > position ? before : position)
            }
        }

        /// `all.first { ($0.seq, $0.part) > position && $0.isUserInput }`: the largest position up to an input grows,
        /// and it first passes `position` exactly at the first input that does.
        func first(after position: (seq: Int, part: Int)) -> Item? {
            var low = 0, high = reached.count
            while low < high {
                let middle = (low + high) / 2
                if reached[middle] > position { high = middle } else { low = middle + 1 }
            }
            return low < inputs.count ? inputs[low] : nil
        }
    }

    /// The lines of these blocks, before open work lines are unfolded. `streaming`: the running turn's next words are
    /// streaming in (drawn after the lines): the words before them are in its work line already, where they go once
    /// those are written. Out of it until then, they stayed under the new words as these streamed in, and then folded
    /// away: every sentence of a running turn moved the chat up two lines and down three (2026-11-04).
    /// Supervision folding is independent of the optional conversation layout, and only enabled for Persona chats.
    var foldSupervision = false
    /// Background rounds fold too (docs/apple/ios.md "Background rounds"): the main conversation and the leader
    /// conversations (`AssistantInfo.leaders`, #6595), with the hub's `main_background_folded` on. Needs `foldSupervision`.
    var foldBackground = false
    /// The main Assistant conversation: completed silent rounds have a separate Background activity projection.
    var main = false
    /// The main conversation explicitly opted into folding routine relay replies.
    var foldRoutineRelayReplies = false
    /// Main chat with background activity moved to Notifications (`main_background_to_notifications`): the hub keeps
    /// its own fold rule there, so formal replies of background rounds stay folded.
    var detachBackground = false
    var latestReplyNeedsAttention = false
    var openSupervision: Set<String> = []
    var openAllSupervision = false
    var active = false
    /// Compact iPhone Assistant chats hold back narration until the exchange settles.
    var minimalReplies = false
    /// Live pending approval/decision/plan ids: active cards stay expanded while settled approvals collapse.
    var activePending: BackgroundFoldPending? = nil
    /// Session-memory expansion state of server background folds, keyed by `fold.id`.
    var backgroundFoldStates: [String: BackgroundFoldLoadState] = [:]
    /// Active read-only timeline fold policy when contract §2.3 gates pass; nil preserves legacy background folding.
    var timelinePolicy: UIPlacementTimelinePolicy? = nil
    /// Authoritative server `timeline_entries` display metadata for the loaded conversation window.
    var timelineEntries: [TimelineEntryMeta] = []
    var phoneProcess = false
    /// The opt-in Main Chat and its read-only activity sheet share the split, not the reading layout.
    var phoneActivity = false

    /// The reading layout is installed only by the phone trial. An Assistant session visited in Agents is not that page.
    static func usesPhoneProcess(style: ChatStyle, reading: Bool, shellChat: Bool, backgroundActivity: Bool,
                                 viewingChild: Bool, inSpace: Bool, history: Bool) -> Bool {
        style == .assistant && reading && shellChat && !backgroundActivity && !viewingChild && !inSpace && !history
    }

    /// Whether a chat folds background rounds: an assistant chat that is the main conversation or one of the hub's
    /// leader conversations, with the switch on.
    static func foldsBackground(assistant: Bool, conversation: String, main: String?, on: Bool,
                                leaders: Set<String> = []) -> Bool {
        guard assistant, on, !conversation.isEmpty else { return false }
        if let main, !main.isEmpty, conversation == main { return true }
        return leaders.contains(conversation)
    }

    /// A question or a turn that stopped abnormally still needs the owner's attention with quiet relays on.
    static func needsReplyAttention(_ session: Session?) -> Bool {
        guard let session else { return false }
        return session.awaitsReply || session.turnError?.isEmpty == false || session.turnErrorKind?.isEmpty == false ||
            session.failureReason?.isEmpty == false || session.status == .blocked || session.wasInterrupted ||
            session.work?.phase == "blocked"
    }

    /// The input's source when it starts a background round. A `followup` is one only as a scheduled follow-up (the hub
    /// titles those): Persona continuing the user's own work after a usage limit reset (`limit_continue`) or waking the
    /// chat for what it waits on (`wake`) carries the same source, and folding it would hide the answer to the user.
    static func backgroundSource(_ item: Item) -> MessageSource? {
        if let text = item.text, MessageSource.hasOwnerRequestContext(text) { return nil }
        let injected = Injected.of(item)
        if injected?.kind == "task_notice", injected?.state != "done" { return nil }
        if let source = MessageSource.of(item) {
            guard !source.ownerVisible, MessageSource.automatedKinds.contains(source.kind) else { return nil }
            if source.kind == "followup" {
                let state = injected?.state
                if state == "limit_continue" || state == "limit_fallback" || state == "wake" { return nil }
                // An untitled, unmarked follow-up may be the owner's own reminder: fail closed.
                if (source.title ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty, injected == nil { return nil }
            }
            return source
        }
        // Injected extension info events and done task notices have no structured source: fold them under neutral labels.
        guard let injected, !injected.isSupervision else { return nil }
        switch injected.kind {
        case "extension_event" where injected.state == "info":
            return MessageSource(kind: "extension", title: injected.title)
        case "task_notice" where injected.state == "done":
            return MessageSource(kind: "notice", title: nil)
        default:
            return nil
        }
    }

    /// A scheduled task's or a follow-up's input: its prompt is never shown while background rounds fold, only its line.
    static func hidesPrompt(_ item: Item) -> Bool {
        if MessageSource.of(item)?.kind == "reaction" { return true }
        guard let kind = backgroundSource(item)?.kind else { return false }
        return kind == "followup" || kind == "patrol"
    }

    static func hidesLiveSupervision(_ lines: [ChatLine], open: Set<String>, openAll: Bool = false) -> Bool {
        // A cleared stream can remain pending until its transcript item arrives, even after the turn stops.
        // Only the newest transcript owner matters; task/feed/day decorations do not begin another round.
        for line in lines.reversed() {
            if line.processParentID != nil { continue }
            switch line.content {
            case .feed, .quick, .day: continue
            case .work(_, let items, false, _, _) where items.isEmpty && !line.processRecords.isEmpty: continue
            case .supervision(let id, _, _, _): return open.contains(id) == openAll
            default: return false
            }
        }
        return false
    }

    /// A round can cross recaps and compactions. Only the next actual input ends it.
    func lines(_ blocks: [ChatBlock], live liveID: String?, streaming: Bool = false) -> [ChatLine] {
        guard foldSupervision else { return flatLines(blocks, live: liveID, streaming: streaming) }
        // Ordinary chats have no background-fold setting. The phone trial admits only conversation
        // relays on this path; they still need the same completed-round evidence as a leader's relay.
        let phoneRelays = phoneProcess && !main && !foldBackground && timelinePolicy == nil
        let protect = phoneProcess || phoneActivity
        let locks = protect ? PhoneTranscriptLocks(timelineEntries, relaysOnly: phoneRelays) : nil
        let all = blocks.flatMap(Self.transcriptItems)
        let lastAnswerID = latestReplyNeedsAttention ? all.last(where: Supervision.isAnswerText)?.id : nil
        let attentionReply = latestReplyNeedsAttention && foldRoutineRelayReplies ? lastAnswerID : nil
        let results = all.reduce(into: [String: Item]()) { out, item in
            if item.kind == .toolResult, let id = item.toolUseID { out[id] = item }
        }
        var out: [ChatLine] = []
        var round: [ChatLine]? = nil
        var evidence: [Item] = []
        var running = false
        // A background round's source and its input's transcript entry; nil for a supervision round.
        var source: MessageSource? = nil
        var entry: String? = nil
        func flush() {
            defer {
                round = nil
                evidence = []
                running = false
                source = nil
                entry = nil
            }
            guard let trace = round, let first = trace.first else { return }
            let quietRelay = foldRoutineRelayReplies && source?.kind == "conversation"
            let showsReply: (Item) -> Bool = { item in
                !quietRelay || item.id == attentionReply || ChatLines.apiError(item.text) != nil
            }
            let needsAttention: (Item) -> Bool = { item in
                item.id == attentionReply || ChatLines.apiError(item.text) != nil
            }
            let keepsFormalReply = !(main && detachBackground)
            let supervisionVisible = Supervision.visible(evidence, results: results, live: running, showReply: showsReply,
                                                         needsAttention: needsAttention, replyFallback: !(main && source == nil),
                                                         keepsFormalReply: keepsFormalReply)
            let policy = (foldBackground || protect || timelinePolicy != nil)
                ? BackgroundFoldPolicy.evaluate(evidence, results: results, source: source, pending: activePending)
                : BackgroundFoldPolicy.Evaluation(failVisible: false, forceFold: false, category: nil)
            let attentionHere = lastAnswerID != nil && evidence.contains { $0.id == lastAnswerID }
            let visible: Bool
            var resolvedCategory: BackgroundFoldCategory? = source?.kind == "reaction" ? .notice : policy.category
            var resolvedTimelineClass: TimelineEntryClass?
            if locks?.overlaps(evidence) == true {
                // A previously loaded protection survives turning off layout overrides. Keep the
                // round on the timeline before Main can move a silent report to Background activity.
                visible = true
            } else if source?.kind == "reaction" {
                visible = running || attentionHere || !SilentReaction.completed(evidence, results: results, pending: activePending)
            } else if let timelinePolicy {
                if running || policy.failVisible || attentionHere
                    || (keepsFormalReply && Supervision.hasVisibleFormalReply(evidence, results: results)) {
                    // Running/incomplete turns, active pending cards, failures, owner content and formal replies
                    // always remain independently visible outside any background group.
                    visible = true
                } else if let meta = Self.matchingTimelineMeta(for: evidence, in: timelineEntries) {
                    switch timelinePolicy.assess(meta) {
                    case .inside(let classId):
                        visible = false
                        resolvedTimelineClass = classId
                        resolvedCategory = BackgroundFoldCategory(timelineClass: classId) ?? policy.category ?? .supervision
                    case .outside:
                        visible = true
                    }
                } else {
                    // Fail closed when no authoritative timeline_entries metadata certifies this round (e.g., partial
                    // fragments or disk-cached pages without metadata): keep the round independently visible.
                    visible = true
                }
            } else if foldBackground || (phoneRelays && source?.kind == "conversation") {
                if running || policy.failVisible || attentionHere {
                    // Running live tail, active cards, owner signals and terminal errors stay expanded (fail-visible).
                    visible = true
                } else {
                    // A formal reply is for the owner whoever started the round, so its end never takes it away
                    // (#38608). Rounds without one fold (#36137); unknown provenance (nil) stays visible.
                    visible = policy.category == nil
                        || keepsFormalReply && Supervision.hasVisibleFormalReply(evidence, results: results)
                }
            } else {
                visible = supervisionVisible || (protect && !running && (policy.failVisible || attentionHere))
            }
            if visible {
                out += trace
            } else {
                let foldedTrace = timelinePolicy != nil ? trace.map(Self.hidingPrompt) : trace
                var line = ChatLine.supervision(id: "sv-" + first.id, lines: foldedTrace, live: running, source: source)
                line.backgroundCategory = resolvedCategory ?? .supervision
                line.timelineClass = resolvedTimelineClass
                if !running { line.backgroundSummary = Self.backgroundSummary(evidence, results: results, source: source) }
                if collaborationRoles, source == nil, let input = trace.lazy.compactMap(\.supervisionActivity).first {
                    let stopped = evidence.last(where: { $0.role == "assistant" || isTurnInterrupt($0) }).map {
                        isTurnInterrupt($0) || ChatLines.apiError($0.text) != nil
                    } ?? false
                    line.supervisionActivity = SupervisionActivity(
                        round: input, status: running ? .processing : stopped ? .stopped : .handled,
                        modelName: Fmt.model(evidence.last(where: { $0.model != nil })?.model).map(replyModelName),
                        summary: line.backgroundSummary
                    )
                }
                out.append(line)
            }
        }
        for (index, block) in blocks.enumerated() {
            let items = Self.transcriptItems(block)
            var lines = flatLines([block], live: liveID, streaming: streaming, following: blocks.dropFirst(index + 1).first)
            if foldBackground && timelinePolicy == nil { lines = lines.map(Self.hidingPrompt) }
            if case .row(let row) = block, case .backgroundFold = row {
                flush()
                out += lines
                continue
            }
            var isLive = false
            if case .turn(let turn) = block { isLive = turn.id == liveID }
            if case .turn(let turn) = block, turn.ordered.contains(where: \.isUserInput) {
                flush()
                if let wake = items.first(where: { MessageSource.of($0)?.kind == "reaction" }) {
                    // Inputs absorbed by the owner's unanswered turn stay in that turn, including its final reply.
                    if items.first?.id != wake.id || turn.continued.contains(wake.id) || wake.queued == true {
                        out += lines
                        continue
                    }
                    source = MessageSource.of(wake)
                    round = []
                    lines = lines.map(Self.hidingPrompt)
                } else if items.contains(where: {
                    !turn.continued.contains($0.id) &&
                        (Injected.of($0)?.isSupervision == true || (collaborationRoles && MessageSource.of($0)?.isCollaborationRole == true))
                }) {
                    round = []
                } else if foldBackground || timelinePolicy != nil || phoneRelays {
                    // A turn can hold several inputs (a message queued while it ran joins it): each input decides
                    // where its own lines go, so a queued message of the user's never joins a background round.
                    for line in lines {
                        if let input = Self.inputStart(line) {
                            if source != nil, input.entry != entry { flush() }
                            if round == nil, let item = input.item, !turn.continued.contains(item.id),
                               let s = Self.backgroundSource(item), !phoneRelays || s.kind == "conversation" {
                                round = []
                                source = s
                                entry = item.entry
                            }
                        }
                        if round != nil {
                            round!.append(line)
                            evidence += Self.lineItems(line)
                        } else {
                            out.append(line)
                        }
                    }
                    if round != nil, isLive { running = true }
                    continue
                }
            }
            if round != nil {
                round! += lines
                evidence += items
                if isLive { running = true }
            } else { out += lines }
        }
        // The run can resume after a recap before its first transcript item arrives.
        if round != nil, active { running = true }
        flush()
        return Self.foldRecaps(Self.foldAPIErrors(out))
    }

    /// A short outcome for a closed round, generated once with the projection instead of by the row view.
    static func backgroundSummary(_ items: [Item], results: [String: Item], source: MessageSource?) -> String? {
        func prose(_ raw: String?) -> String? {
            guard let raw, !raw.isEmpty else { return nil }
            let words = Fmt.plain(MarkdownTableText.plain(HubNaming.stripContextBlocks(raw, replacement: " ")))
                .split(whereSeparator: \.isWhitespace).joined(separator: " ")
            guard !words.isEmpty else { return nil }
            return words.count > 96 ? String(words.prefix(95)) + "…" : words
        }

        var review: String?
        for use in items.reversed() where use.kind == .toolUse {
            guard let call = Supervision.call(use.toolName, input: use.toolInput) else { continue }
            let result = use.toolUseID.flatMap { results[$0] }
            guard result?.isError != true else { continue }
            let receipt = Supervision.receipt(result)
            switch call.name {
            case "supervision_finish":
                if let summary = prose(receipt?["summary"]?.string) ?? prose(call.input?["summary"]?.string) {
                    return summary
                }
            case "task_review":
                if review == nil, result != nil, let verdict = call.input?["verdict"]?.string,
                   let title = prose(receipt?["task_title"]?.string ?? receipt?["title"]?.string ?? call.input?["task_title"]?.string) {
                    let round = receipt?["round"]?.int ?? call.input?["round"]?.int
                    let label = verdict == "rework" && (round ?? 0) < 1
                        ? String(localized: "Changes requested")
                        : ReviewText.verdict(verdict, round: round)
                    review = label + " · " + title
                }
            default: break
            }
        }
        if let review { return review }
        for item in items.reversed() {
            guard let injected = Injected.of(item), !injected.isSupervision else { continue }
            for candidate in [injected.line, injected.title] {
                if let summary = prose(candidate), summary != source?.name { return summary }
            }
        }
        let reply = Supervision.backgroundReply(items).map { $0.companionAnswerText(in: items) ?? $0 }
        return prose(reply?.answerSummaryText)
    }

    /// Where a line starts an input: its transcript entry, and the input itself when the line is its text. A message's
    /// photos come before its text; only the text tells a background input.
    static func inputStart(_ line: ChatLine) -> (entry: String?, item: Item?)? {
        switch line.content {
        case .row(.user(let item)): return (item.entry, item)
        case .userImages(_, let items): return (items.first?.entry, nil)
        default: return nil
        }
    }

    /// The transcript items a line was built from (what decides whether its round is shown).
    static func lineItems(_ line: ChatLine) -> [Item] {
        switch line.content {
        case .row(let row): return transcriptItems(row)
        case .userImages(_, let items), .recaps(_, let items): return items
        case .apiError(let item, _, _): return [item]
        case .collaboration(let activity): return transcriptItems(.tools([.call(activity.call)]))
        case .work(_, let items, _, _, _):
            return items.flatMap { work -> [Item] in
                switch work {
                case .step(let step): return transcriptItems(ChatRow.tools([step]))
                case .text(let item): return [item]
                }
            }
        case .backgroundGroup(_, let members, _, _):
            return members.flatMap { member -> [Item] in
                switch member {
                case .round(let line): return lineItems(line)
                case .serverFold(let item): return [item]
                case .feed: return []
                }
            }
        case .backgroundFold(let item): return [item]
        default: return []
        }
    }

    /// Existing child and call locators know how to search a supervision record. Give them the record even
    /// when its work header is closed, without inserting anything into the visible transcript.
    static func navigationLines(_ lines: [ChatLine]) -> [ChatLine] {
        guard lines.contains(where: { !$0.processRecords.isEmpty }) else { return lines }
        var targets: [ChatLine] = []
        for line in lines {
            targets.append(line)
            targets += line.processRecords
        }
        return targets
    }

    static func processOwner(of recordID: String, in lines: [ChatLine]) -> String? {
        lines.first { $0.processRecords.contains { $0.id == recordID } }?.id
    }

    /// A quote can name an answer inside a closed report, or the feed row itself.
    static func processRecord(holding message: String, in lines: [ChatLine]) -> ChatLine? {
        for line in lines {
            for record in line.processRecords {
                if record.id == message || record.holds(message) { return record }
                switch record.content {
                case .feed(let item) where item.id == message: return record
                case .supervision(_, let trace, _, _) where trace.contains(where: { child in
                    guard case .work(_, let items, _, _, _) = child.content else { return false }
                    return items.contains { if case .text(let text) = $0 { text.id == message } else { false } }
                }): return record
                default: break
                }
            }
        }
        return nil
    }

    /// A saved detail lands on its collapsed disclosure. A newly loaded page may have supplied an earlier
    /// receipt (or real work) and replaced a record-only header without losing its original first member.
    static func readingAnchor(_ saved: String, in lines: [ChatLine]) -> String? {
        if lines.contains(where: { $0.id == saved }) { return saved }
        let member = saved.hasPrefix("process-") ? String(saved.dropFirst("process-".count)) : saved
        return processOwner(of: member, in: lines)
    }

    /// Whether `id` (a tool_use_id) appears anywhere in `lines`, including inside folded work, supervision rounds
    /// and background groups.
    static func hasCallTarget(_ id: String, in lines: [ChatLine]) -> Bool {
        for line in lines {
            if !line.processRecords.isEmpty, hasCallTarget(id, in: line.processRecords) { return true }
            switch line.content {
            case .work(_, let items, _, _, _):
                for case .step(.call(let c)) in items where c.use.toolUseID == id { return true }
            case .row(.tools(let steps)):
                for case .call(let c) in steps where c.use.toolUseID == id { return true }
            case .agentOut(_, let c):
                if c.use.toolUseID == id { return true }
            case .collaboration(let activity):
                if activity.call.use.toolUseID == id { return true }
            case .agents(_, let calls, _, _):
                if calls.contains(where: { $0.use.toolUseID == id }) { return true }
            case .supervision(_, let inner, _, _):
                if hasCallTarget(id, in: inner) { return true }
            case .backgroundGroup(_, let members, _, _):
                for member in members {
                    if case .round(let round) = member, hasCallTarget(id, in: [round]) { return true }
                }
            default:
                break
            }
        }
        return false
    }

    /// The line with its scheduled prompt hidden (`hidesPrompt`).
    static func hidingPrompt(_ line: ChatLine) -> ChatLine {
        guard case .row(.user(let item)) = line.content, hidesPrompt(item) else { return line }
        var out = line
        out.hidesPrompt = true
        return out
    }

    static func transcriptItems(_ block: ChatBlock) -> [Item] {
        switch block {
        case .row(let row): return transcriptItems(row)
        case .turn(let turn): return (turn.ordered + turn.trailing).flatMap(transcriptItems)
        }
    }

    static func transcriptItems(_ row: ChatRow) -> [Item] { row.items }

    func flatLines(_ blocks: [ChatBlock], live liveID: String?, streaming: Bool = false,
                           following: ChatBlock? = nil) -> [ChatLine] {
        var out: [ChatLine] = []
        for (blockIndex, block) in blocks.enumerated() {
            switch block {
            case .row(let r):
                if case .backgroundFold(let item) = r {
                    out.append(.backgroundFold(item))
                    continue
                }
                if botmuxSession, botmuxMode == .decoded, case .assistant(let item) = r,
                   BotmuxDisplay.hidesSentinel(item.text, role: item.role, mode: botmuxMode) { continue }
                if !SubagentDelivery.isWake(r) { out.append(inputActivity(r, live: false)) }
            case .turn(var t):
                // Work a background task woke the agent for opens with that notice, where a message would be (a
                // subagent's report that woke it is drawn under its call, so that one opens with the work).
                var woke: Item?
                let blockStart = out.count
                if let first = t.ordered.first, case .notice(let n) = first, n.wake == true {
                    if !SubagentDelivery.isWake(first) { out.append(.row(first)) }
                    t.ordered.removeFirst()
                    woke = n
                }
                let wokeAt = woke?.ts
                var segments = Self.segments(t.ordered)
                // Woken and at work with nothing of it here yet: its work line.
                if segments.isEmpty, woke != nil, t.id == liveID { segments = [(nil, [])] }
                for (k, original) in segments.enumerated() {
                    var seg = original
                    let replies = botmuxMode == .decoded ? BotmuxPresentation.replies(seg.rows) : []
                    if botmuxMode == .decoded, botmuxSession || seg.user?.userInput?.botmux != nil || !replies.isEmpty {
                        seg.rows.removeAll { row in
                            guard case .assistant(let item) = row else { return false }
                            return BotmuxDisplay.hidesSentinel(item.text, role: item.role, mode: botmuxMode)
                        }
                    }
                    let firstLine = out.count
                    let live = t.id == liveID && k == segments.count - 1
                    // The work a wake opened is known by the wake: its line keeps its id from before its first step.
                    let opening = k == 0 && seg.user == nil ? woke?.id : nil
                    // Photos sent with the message (Claude inlines a pasted image path as an image block) sit above
                    // its text, as they did while it was being sent — not in the agent's work.
                    let photos = Self.photos(seg.rows)
                    #if os(iOS)
                    let inputLine = firstLine + (seg.user != nil && !photos.isEmpty ? 1 : 0)
                    #endif
                    if !photos.isEmpty {
                        var line = ChatLine.userImages(id: "img-" + photos[0].id, items: photos)
                        // A photo with no text is an input of its own; photos beside text stay before its divider.
                        line.startsExchange = seg.user == nil
                        out.append(line)
                    }
                    if let u = seg.user {
                        out.append(inputActivity(u, live: live, replies: seg.rows,
                                                 trailing: k == segments.count - 1 ? t.trailing : [],
                                                 following: blocks.dropFirst(blockIndex + 1).first ?? following))
                    }
                    let processStart = out.count
                    let anchor = seg.user?.id ?? opening ?? seg.rows.first?.id ?? t.id
                    let needsAttention = latestReplyNeedsAttention && k == segments.count - 1
                        && blockIndex == blocks.count - 1 && following == nil
                    let holdsNarration = minimalReplies && live && !needsAttention
                    let lastAnswer = live && (streaming || holdsNarration) ? nil : seg.rows.lastIndex(where: \.isAnswer)
                    // Prefer the text row immediately preceding any trailing pages as `last` (so words+page keeps words
                    // as `tail`, while a page-only answer leaves `last == nil` and uses `finalAnswerRows`, #41874).
                    let last: Int?
                    if let answerIndex = lastAnswer {
                        if case .assistant = seg.rows[answerIndex] {
                            last = answerIndex
                        } else {
                            var cursor = answerIndex
                            while cursor > 0, case .page = seg.rows[cursor - 1] { cursor -= 1 }
                            if cursor > 0, case .assistant = seg.rows[cursor - 1] {
                                last = cursor - 1
                            } else {
                                last = nil
                            }
                        }
                    } else {
                        last = nil
                    }
                    var tail = last
                    // An interrupted minimal reply keeps its narration in the trace too.
                    if let index = last, (minimalReplies && !needsAttention) || isOpen("w-" + anchor, live: live) {
                        let later = seg.rows.dropFirst(index + 1)
                        if later.contains(where: isWorkAfterNarration),
                           live || (k == segments.count - 1 && Self.interrupted(
                               seg.rows, trailing: t.trailing, following: blocks.dropFirst(blockIndex + 1).first ?? following)) {
                            tail = nil
                        }
                    }
                    // The contiguous answer rows at the end of the segment (final text + trailing pages, or trailing
                    // page-only answer). Earlier pages before tool work stay outside this range.
                    let finalAnswerRows: ClosedRange<Int>?
                    if let answerIndex = lastAnswer {
                        if let tail {
                            var start = tail
                            if case .assistant(let tailItem) = seg.rows[tail] {
                                while start > 0, case .page(let p) = seg.rows[start - 1],
                                      p.role == tailItem.role, p.seq == tailItem.seq {
                                    start -= 1
                                }
                            }
                            finalAnswerRows = start...answerIndex
                        } else if last == nil {
                            var start = answerIndex
                            while start > 0, case .page = seg.rows[start - 1] { start -= 1 }
                            finalAnswerRows = start...answerIndex
                        } else {
                            finalAnswerRows = nil
                        }
                    } else {
                        finalAnswerRows = nil
                    }
                    // Only an idle compaction with no later work belongs after the answer. A running turn's
                    // latest narration is not its final answer, and tools can follow it before compaction.
                    let idleCompaction = !live && lastAnswer.map { index in
                        seg.rows.dropFirst(index + 1).allSatisfy { row in
                            if case .notice(let item) = row { return item.compact != nil }
                            return false
                        }
                    } == true
                    let after = Set(seg.rows.indices.filter { n in
                        guard idleCompaction, let l = lastAnswer, n > l, case .notice(let i) = seg.rows[n] else { return false }
                        return i.compact != nil
                    })
                    let work = seg.rows.enumerated().filter { $0.offset != tail && !after.contains($0.offset) }.map(\.element)
                    // An HTML page a reply shows is part of the answer, never folded into the work (super rule 2): one shown
                    // on the way stands before the last words, one of the last words after them, as on Android.
                    let pages = seg.rows.indices.filter { if case .page = seg.rows[$0] { true } else { false } }
                    let words = last ?? seg.rows.endIndex
                    let allItems = Self.workItems(work)
                    let activity = activityLines(allItems)
                    let items = activity.work
                    let workIndex = out.count + (activity.workOffset ?? 0)
                    var workBelowReply: ChatLine?
                    out += activity.collaboration
                    if !live, !items.isEmpty, items.allSatisfy(Self.isCompaction) {
                        // Only compactions (/compact): dividers across the chat, no work line to open.
                        let dividers = work.filter { if case .notice(let i) = $0 { i.compact != nil } else { false } }.map { ChatLine.row($0) }
                        out.insert(contentsOf: dividers, at: workIndex)
                    } else if items.contains(where: { !$0.isPlanResult }) || live || (!activity.collaboration.isEmpty && !childPlaces.isEmpty) {
                        // The answer and an interrupt end the exchange too; an idle compaction after it does not.
                        let ending = seg.rows.indices.filter { !after.contains($0) }.map { seg.rows[$0] }
                            + (k == segments.count - 1 ? t.trailing : [])
                        let line = ChatLine.work(id: "w-" + anchor, items: items, live: live,
                                                 start: seg.user?.firstTS ?? (k == 0 ? wokeAt : nil) ?? seg.rows.first?.firstTS ?? t.startedAt,
                                                 end: Self.workEnd(ending) ?? seg.rows.last?.lastTS)
                        let hasFinalAnswer = tail != nil || (finalAnswerRows != nil && idleCompaction)
                        if minimalReplies, !live, !needsAttention, hasFinalAnswer,
                           ChatLines.apiError(tail.flatMap { seg.rows[$0].errorCandidate?.text }) == nil {
                            workBelowReply = line
                        } else {
                            out.insert(line, at: workIndex)
                        }
                    }
                    // Between the work and the answer: what the work looked at and out-of-band tool UI views. Its id
                    // stays as items arrive so the row updates in place while the turn runs.
                    out += Self.viewed("vi-" + anchor, allItems)
                    out += Self.toolViews("tv-" + anchor, allItems)
                    let tailItem = tail.flatMap { seg.rows[$0].answerItem }
                    #if os(iOS)
                    var answerLineIndices: [Int] = []
                    #endif
                    func appendPage(at rowIndex: Int) {
                        var line = ChatLine.row(seg.rows[rowIndex])
                        if let tailItem, case .page(let page) = seg.rows[rowIndex],
                           page.role == tailItem.role, page.seq == tailItem.seq {
                            line.pageOwnerID = tailItem.id
                        }
                        let outIndex = out.count
                        out.append(line)
                        #if os(iOS)
                        if let finalAnswerRows, finalAnswerRows.contains(rowIndex) {
                            answerLineIndices.append(outIndex)
                        }
                        #endif
                    }
                    for rowIndex in pages where rowIndex < words { appendPage(at: rowIndex) }
                    if let tail {
                        let outIndex = out.count
                        out.append(.row(seg.rows[tail]))
                        #if os(iOS)
                        if let finalAnswerRows, finalAnswerRows.contains(tail) {
                            answerLineIndices.append(outIndex)
                        }
                        #endif
                    }
                    for rowIndex in pages where rowIndex > words { appendPage(at: rowIndex) }
                    #if os(iOS)
                    if idleCompaction, let finalAnswerRows, !answerLineIndices.isEmpty,
                       let input = seg.user?.userInput ?? photos.first {
                        let answeredAt = seg.rows[finalAnswerRows].reversed().compactMap { $0.answerItem?.ts }.first
                        if let receipt = ChatQuestionReadTarget(inputID: input.id, answeredAt: answeredAt) {
                            out[inputLine].questionRead = receipt
                            let span: ChatQuestionReadSpan? = answerLineIndices.count > 1
                                ? ChatQuestionReadSpan(firstID: out[answerLineIndices[0]].id,
                                                       lastID: out[answerLineIndices[answerLineIndices.count - 1]].id)
                                : nil
                            for outIndex in answerLineIndices {
                                out[outIndex].questionRead = receipt
                                out[outIndex].questionReadSpan = span
                            }
                        }
                    }
                    #endif
                    if let finalAnswer = tail ?? (idleCompaction ? lastAnswer : nil),
                       includeTurnChanges, processLayout?.shows(.turnChanges) != false, !live, idleCompaction,
                       seg.user != nil || seg.rows.first?.userInput != nil,
                       !(k == segments.count - 1 && !t.trailing.isEmpty),
                       let answer = seg.rows[finalAnswer].answerItem,
                       ChatLines.apiError(tail.flatMap { seg.rows[$0].errorCandidate?.text }) == nil,
                       let changes = TurnChanges.of(items, cwd: turnChangesCwd) {
                        let id = "tc-" + (seg.user?.id ?? seg.rows.first?.userInput?.id ?? answer.id)
                        out.append(.turnChanges(id: id, changes: changes))
                    }
                    if let workBelowReply { out.append(workBelowReply) }
                    if processLayout != nil || (phoneProcess && workBelowReply != nil) {
                        for index in processStart..<out.count { out[index].processExchange = anchor }
                    }
                    // Match the web: the model's final words precede the messages actually sent to Lark.
                    out += replies.filter { !BotmuxDisplay.hidesSentinel($0.text, role: $0.role, mode: botmuxMode) }
                        .map { .row(.assistant($0)) }
                    out += after.sorted().map { .row(seg.rows[$0]) }
                    if opening != nil, out.count > firstLine {
                        // A wake opens where a message would be, whether its notice is drawn or only its work/reply is.
                        out[firstLine].startsExchange = true
                    }
                }
                out += t.trailing.map { .row($0) }
                Self.markExchanges(t, woke: woke, in: &out, from: blockStart)
            }
        }
        return Self.foldRecaps(Self.foldAPIErrors(out))
    }

    /// Where a finished work line's time stops (#5119): the latest thing its exchange recorded, the answer included,
    /// and parallel calls at whichever finished last (web `work-groups.ts` counts the same span). The running line
    /// counts to now, so ending at the last tool step took the wait for the answer off the time as the answer came in
    /// (8m 17s, then 8m 12s); Claude Code writes its own end of the turn within a fraction of a second of the answer.
    static func workEnd(_ rows: [ChatRow]) -> Date? {
        rows.compactMap { row in
            if case .tools(let steps) = row { return steps.compactMap(\.lastTS).max() }
            return row.lastTS
        }.max()
    }

    /// Whether `line` is a thinking row suppressed by the active `processLayout`.
    func hidesThinkingRow(_ line: ChatLine) -> Bool {
        if case .row(.thinking) = line.content, processLayout?.shows(.thinking) == false { return true }
        return false
    }
}
