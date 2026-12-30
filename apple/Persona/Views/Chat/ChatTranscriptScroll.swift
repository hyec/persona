import BeautifulUI
import OSLog
import PersonaKit
import PersonaWire
import SwiftUI
#if DEBUG
import notify
#endif
#if os(iOS)
import UIKit
#endif

/// Transcript scrolling, anchor landing/mending, row rendering, work-folding, debug scroll probes,
/// and `ChatSkeleton` extracted from `ChatView.swift`.
extension ChatView {
    #if DEBUG
    /// Opens and folds a work line from its header, then from Collapse under its steps, logging how far the header and the
    /// reply under the steps moved on screen (both should be 0).
    func foldProbe() async {
        func pause() async { try? await Task.sleep(for: .seconds(1.5)) }
        // Puts a line's top at a fraction of the list on screen: jump near, then correct by what is measured.
        func bring(_ id: String, to f: CGFloat) async {
            position.scrollTo(id: id, anchor: UnitPoint(x: 0.5, y: 1 - f))
            for _ in 0..<6 {
                try? await Task.sleep(for: .milliseconds(250))
                guard let now = scratch.lineY[id], Set(scratch.visibleLines).contains(id) else { continue }
                let target = scratch.listFrame.minY + scratch.listFrame.height * f
                if abs(target - now) < 1 { break }
                scrollList(to: chrome.offset + (target - now))
            }
            await pause()
        }
        try? await Task.sleep(for: .seconds(6))
        var log: [String] = []
        for kind in ["w-"] {
            // The newest work line of this kind with steps, brought into view.
            let newest = currentLines().last { if case .work(let id, let items, _, _, _) = $0.content { id.hasPrefix(kind) && !items.isEmpty } else { false } }
            guard let w = newest?.id else { log.append("no \(kind) work line"); continue }
            await bring(w, to: 0.3)
            guard let y0 = scratch.workHeadY[w], Set(scratch.visibleLines).contains(w) else { log.append("\(w) not on screen"); continue }
            toggleWork(w, fromHeader: true); await pause()
            let y1 = scratch.workHeadY[w] ?? .nan
            toggleWork(w, fromHeader: true); await pause()
            let y2 = scratch.workHeadY[w] ?? .nan
            log.append("header \(w) at \(Int(y0)): opening moved it \(Int(y1 - y0)), folding \(Int(y2 - y0))")
            toggleWork(w, fromHeader: true); await pause()
            let lines = currentLines()
            guard let e = lines.firstIndex(where: { $0.id == w + "-end" }), e + 1 < lines.count else { log.append("no line after the steps"); continue }
            let reply = lines[e + 1].id
            await bring(w + "-end", to: 0.4)
            let r0 = scratch.lineY[reply] ?? .nan, end0 = scratch.lineY[w + "-end"] ?? .nan
            toggleWork(w, fromHeader: false); await pause()
            let r1 = scratch.lineY[reply] ?? .nan
            log.append("收起 at \(Int(end0)), reply at \(Int(r0)): folding moved the reply \(Int(r1 - r0)); header now \(Int(scratch.workHeadY[w] ?? .nan))") // i18n-ignore
        }
        if let dir = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first {
            try? log.joined(separator: "\n").write(to: dir.appending(path: "fold.txt"), atomically: true, encoding: .utf8)
        }
        // Left open with Collapse in the middle of the screen, for screenshots.
        if let w = currentLines().last(where: { if case .work(let id, let items, _, _, _) = $0.content { id.hasPrefix("w-") && !items.isEmpty } else { false } })?.id {
            toggleWork(w, fromHeader: false); await pause()
            await bring(w + "-end", to: 0.5)
        }
    }
    #endif

    #if DEBUG
    /// `-showUnfoldLab YES` with `-unfoldTrace YES`: the newest work line opened and folded from its header twice at the
    /// newest end, then twice with the list 40 pt into the history (reading), 2.5 s apart, each measured by
    /// `UnfoldTrace`: what `UnfoldTests` taps on iOS, for the Mac, which has no UI tests.
    func unfoldLab() async {
        func pause() async { try? await Task.sleep(for: .seconds(2.5)) }
        try? await Task.sleep(for: .seconds(8))
        let newest = currentLines().last { if case .work(let id, let items, _, _, _) = $0.content { id.hasPrefix("w-") && !items.isEmpty } else { false } }
        guard let w = newest?.id else { return print("UNFOLD lab: no work line") }
        for _ in 0..<4 { toggleWork(w, fromHeader: true); await pause() }
        userScrolled = true
        setFollow { $0.read() }
        // 40 pt into the history: reading, its header still on a Mac window's screen.
        scrollList(to: chrome.offset + 40)
        await pause()
        print("UNFOLD lab reading: header at \(Int(scratch.workHeadY[w] ?? -1)), newest end \(scratch.atNewest ? "here" : "away")")
        for _ in 0..<4 { toggleWork(w, fromHeader: true); await pause() }
        print("UNFOLD lab done")
    }

    /// Scrolls into the history while the agent keeps working (`MOCK_STREAM=1`), then logs, every 2 s, where a line on
    /// screen is and how many items have arrived (the line must not move); back at the newest, the new lines show.
    func freezeProbe() async {
        try? await Task.sleep(for: .seconds(8)) // a big chat takes a moment to load and lay out
        userScrolled = true
        setFollow { $0.read() }
        scrollList(to: chrome.offset + 260)
        try? await Task.sleep(for: .seconds(1.5))
        var log: [String] = []
        defer {
            if let dir = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first {
                try? log.joined(separator: "\n").write(to: dir.appending(path: "freeze.txt"), atomically: true, encoding: .utf8)
            }
        }
        let mid = scratch.listFrame.midY
        // The measured line nearest the middle of the list (rows report their position while on screen).
        let onScreen = scratch.lineY.filter { scratch.listFrame.minY < $0.value && $0.value < scratch.listFrame.maxY }.map(\.key)
        guard let id = onScreen.min(by: { abs((scratch.lineY[$0] ?? .infinity) - mid) < abs((scratch.lineY[$1] ?? .infinity) - mid) }),
              let y0 = scratch.lineY[id] else {
            log.append("no line on screen (visible \(scratch.visibleLines.count), measured \(scratch.lineY.count), list \(scratch.listFrame), lines \(currentLines().count))")
            return
        }
        let n0 = store.items.count
        log.append("watching \(id) at \(Int(y0)) with \(n0) items")
        var moved = 0
        for _ in 0..<8 {
            try? await Task.sleep(for: .seconds(2))
            let y = scratch.lineY[id] ?? .nan
            moved = max(moved, Int(abs(y - y0)))
            log.append("items \(store.items.count), line at \(Int(y)) (moved \(Int(y - y0)))")
        }
        setFollow { $0.follow() }
        scrollToEnd()
        try? await Task.sleep(for: .seconds(2))
        let newest = currentLines().last?.id ?? ""
        let newestY = scratch.lineY[newest] ?? .nan
        log.append("RESULT: \(store.items.count - n0) items arrived while reading, line moved at most \(moved)pt; back at the newest: last line \(newest) on screen \(scratch.listFrame.minY < newestY && newestY < scratch.listFrame.maxY)")
    }
    #endif

    /// Folds or opens a work line without moving what you were reading. In the upside-down list the newest end holds
    /// still on its own: folding from Collapse under the last step leaves the reply below it where it was. From the header,
    /// the header stays under the finger instead (what is above it holds still; the reply comes up to meet it).
    /// Scrolls to a vertical offset, keeping the horizontal one (see `ChatScratch.offsetX`).
    func scrollList(to y: CGFloat) {
        position.scrollTo(point: CGPoint(x: scratch.offsetX, y: y))
    }

    #if DEBUG
    /// `-showAutoScroll`'s jumps to `y` pt from the newest end: on the list as the chat jumps (`ChatJumpRun`), or with
    /// `-showSwiftUIJumps YES` as SwiftUI's animated scroll (eased over `seconds`, else the chat's standard motion).
    func debugJump(to y: CGFloat, seconds: Double?) {
        if !Self.swiftUIJumps, let list = pin.list {
            position = ScrollPosition(idType: String.self)
            jumpRun.start(list, to: .offset(ChatJumpRun.newest(list) + y)) {}
            return
        }
        withAnimation(seconds.map { Theme.Motion.reveal.speed(Theme.Motion.revealTime / $0) } ?? Theme.Motion.standard) { scrollList(to: y) }
    }
    #endif

    /// Folds or opens a work line. From its header, the header stays under the finger (`ChatPin`), through the steps
    /// arriving from the hub after the tap; from Collapse under the last step, the flipped list keeps the reply below where
    /// it was on its own. No animation: hundreds of rows animating out left blank frames behind. Folding is at once too:
    /// the steps used to fade away first, their space held, and for a fifth of a second the screen showed a fading copy
    /// of them over a blank (#3005).
    func toggleWork(_ id: String, fromHeader: Bool, run: Bool = false) {
        Haptics.tap()
        let wasOpen = run ? isRunOpen(id) : isOpen(id)
        #if DEBUG
        UnfoldTrace.shared.begin("\(run ? "run" : "work") \(wasOpen ? "fold" : "open")", height: { [weak pin] in pin?.contentHeight },
                                 drawn: { Self.drawnTop(id) }) { [weak pin] in
            pin?.screenY(id)
        }
        #endif
        // Its steps fade in as they appear, unless the list is at its newest end: the steps come in there first and the
        // pin brings the header back a frame later, and for that frame the screen held nothing but steps still fading in:
        // blank (#754). They show at once instead.
        if !run { revealUntil[id] = wasOpen || scratch.atNewest ? nil : .now.addingTimeInterval(Self.stepsArrive) }
        changeWork(id, fromHeader: fromHeader, run: run, wasOpen: wasOpen)
    }

    /// How long after opening a work line its steps may still arrive (and reveal themselves): the pin's hold.
    static let stepsArrive: TimeInterval = 1.5

    /// Opens or closes a run of chips like a work line: its calls fade in under it, or go at once. They are already
    /// loaded, so only the ones appearing in this pass fade in (`revealUntil` of the work line, briefly).
    func toggleRun(_ id: String) {
        let line = id.components(separatedBy: "/run-")[0] // a run's id is "<work line>/run-<first call>"
        let wasOpen = isRunOpen(id)
        #if DEBUG
        UnfoldTrace.shared.begin("run \(wasOpen ? "fold" : "open")", height: { [weak pin] in pin?.contentHeight },
                                 drawn: { Self.drawnTop(id) }) { [weak pin] in pin?.screenY(id) }
        #endif
        Haptics.tap()
        if !wasOpen { revealUntil[line] = max(revealUntil[line] ?? .distantPast, .now.addingTimeInterval(Theme.Motion.revealTime)) }
        changeWork(id, fromHeader: true, run: true, wasOpen: wasOpen)
    }

    func changeWork(_ id: String, fromHeader: Bool, run: Bool, wasOpen: Bool) {
        invalidateScrollWork()
        // A work line or a run of chips is a row like any other (`ChatFollow.toggledRow`, #3757). In the middle it stays
        // where it is, folded too, until the user takes the list, taps ↓ or sends: handed to the usual hold, following
        // came back 1.5 s later and took the list to the newest end (the tapped chips up by what opened under them,
        // BeautifulUI, 119–381 pt, #1123; a work line folded 61 pt short of it, #3005). Opened at the newest end it rises
        // to the top bar with what opens and what comes in after (#1173), the newest end on screen, and stays there while
        // a running turn's steps keep coming in under it (following on would scroll it away, holding back would freeze
        // the turn, #1046). Closed there while following, the list follows on. A fold the list could not keep the header
        // for glides to the newest end and follows from there (`ChatPin.landed`).
        let following = follow.followsNext
        let atNewest = ChatWorkHeaderRecovery.isAtNewest(
            reportedAtNewest: scratch.atNewest,
            measuredNewestGap: pin.measuredNewestGap
        )
        var anchored = false, rise: CGFloat = 0
        if fromHeader {
            var next = follow
            let how = next.toggledRow(closing: wasOpen, atNewest: atNewest)
            anchored = how != .moment
            rise = how == .rising ? workRise(id, atNewest: atNewest) : 0
            pin.hold(id, from: id, slow: true, rise: rise, keep: anchored)
        }
        if wasOpen { scratch.foldedAt = .now; scratch.foldedAnchored = anchored }
        // Not taking the list: while the header settles nothing pulls it away (the pin has it) and nothing is held
        // back (the running turn opened at the newest keeps growing: it froze, #1046); then the chat goes on as before.
        holdFollow(anchored: anchored)
        if anchored, rise > 0, following, !run, !wasOpen { keepHeader(id, rise: rise) }
        var t = Transaction()
        t.disablesAnimations = true
        withTransaction(t) {
            if run {
                if openRuns.contains(id) { openRuns.remove(id) } else { openRuns.insert(id) }
            } else if openWork.contains(id) { openWork.remove(id) } else { openWork.insert(id) }
        }
        #if PERF_SIGNPOST
        PerfTrace.event("Work toggle", "open=\(!wasOpen) held=\(fromHeader)")
        #endif
    }

    /// How far up a work line opened at the newest end may go (`ChatPin.hold`'s `rise`): to the top of the list, under
    /// the header. Held where it was, its steps came in under the composer, out of sight: the first tap seemed to do
    /// nothing, and what arrived meanwhile was held back until the next tap folded it, when it all came in at once.
    /// Elsewhere it stays where it was tapped.
    func workRise(_ id: String, atNewest: Bool? = nil) -> CGFloat {
        let nearBottom = atNewest ?? scratch.atNewest
        guard nearBottom, let y = scratch.workHeadY[id], scratch.listFrame.height > 0 else { return 0 }
        return max(0, y - riseTop)
    }

    /// How high on screen a row opened at the newest end goes (window y): just under the top bar (#1173, #3757).
    var riseTop: CGFloat { scratch.listFrame.minY + headerRoom + Theme.Space.l }

    #if DEBUG
    /// Where the work line header `id` is drawn (`DrawnProbe`); the Mac has no probe.
    static func drawnTop(_ id: String) -> CGFloat? {
        #if os(iOS)
        return DrawnProbe.top(id)
        #else
        return nil
        #endif
    }
    #endif

    /// A step of the work line `group` as it opens: steps appearing just after it opened fade in.
    func stepUnfolding(_ group: String) -> Unfolding {
        Unfolding(revealing: (revealUntil[group] ?? .distantPast) > .now)
    }

    /// A work line's header moved (its top on screen): kept for the fold probe, and told to the pin. The wake
    /// drawer draws its own lines ("dw-…") with this too; the chat's list has none of those, so the pin never moves it.
    func workHeadMoved(_ id: String, _ spot: ChatPin.Spot) {
        scratch.workHeadY[id] = spot.y
        pin.moved(id, to: spot)
    }

    /// Where a work line's header is, by its top: the open header is taller than the folded one, and held by its
    /// middle it pushed what is above it 10 pt up. The content is upside down: the top on screen is its far edge there.
    nonisolated static func headSpot(_ g: GeometryProxy) -> ChatPin.Spot {
        ChatPin.Spot(y: g.frame(in: .named(MessageMenu.area)).minY.rounded(), content: g.frame(in: .named(ChatPin.space)).maxY)
    }

    static let bottomID = "chat-bottom"

    /// Scrolls to the sentinel after the last row by id: SwiftUI lays that row out and positions around it, unlike
    /// `scrollTo(edge: .bottom)`, which trusts the lazy stack's estimated height and can land in unrendered space.
    /// Lands on the entry target once its line exists (the cache or the first page may not hold it yet).
    func landEntry(_ lines: [ChatLine]) {
        guard scratch.presentationActive, let target = entry, !lines.isEmpty || (store.clearFloorSeq != nil && store.backlogBuilt) else { return }
        var id: String?
        switch target {
        case .latestAnswer:
            // The line right after the last input: the start of what the agent did and said for it.
            if let i = lines.lastIndex(where: \.isInput), i + 1 < lines.count { id = lines[i + 1].id }
        case .message(let item):
            // A hub link's or a search result's message (#6284): brought to the middle and lit up as a quote's is, a
            // little longer, as the chat has just opened (`landingHold`); further up than what is loaded, older pages
            // the same way as for a saved place; not found, the chat stays at the newest.
            if jumpToMessage(item, hold: Theme.Quote.landingHold, opening: questionReadOpening) {
                entry = nil
            } else if store.backlogBuilt {
                #if os(iOS)
                if store.clearFloorSeq != nil {
                    directionLinkRequest = item
                    return
                }
                #endif
                if store.hasMore, scratch.entryPages < Self.entryPageLimit {
                    searchOlderForEntry()
                } else {
                    _ = jumpToQuoted(ContextRef(kind: "quote", title: "", url: "", text: "", msg: item), hold: Theme.Quote.landingHold)
                    entry = nil
                }
            }
            return
        case .card(let card):
            // A task's card opened from the assistant's pager (#12625): the message it is about, then as a link's message.
            // Not in what is loaded: older pages as for a link; none at all, the chat stays at its newest.
            guard store.backlogBuilt else { return }
            if let item = CardSource.source(for: card, in: store.items) {
                entry = .message(item)
                landEntry(lines)
            } else if !(card.toolUseID ?? "").isEmpty, store.hasMore, scratch.entryPages < Self.entryPageLimit {
                searchOlderForEntry() // a card without an id takes the newest question loaded, never an older page's
            } else {
                entry = nil
            }
            return
        #if os(iOS)
        case .starred(let jump):
            guard checkedStar == jump.id, shownKey == jump.key, let source = jump.starred else { return }
            if let item = store.items.first(where: { $0.id == source.item }) {
                guard source.matches(item) else {
                    entry = nil
                    model.toast = Toast(String(localized: "The original message is unavailable."))
                    return
                }
                if jumpToMessage(source.item, hold: Theme.Quote.landingHold, opening: questionReadOpening, stillMatches: {
                    shownKey == jump.key && store.items.contains(where: source.matches)
                }) { entry = nil; return }
            }
            if store.backlogBuilt {
                if store.clearFloorSeq != nil {
                    directionLinkRequest = source.item
                    return
                }
                if store.hasMore, scratch.entryPages < Self.entryPageLimit {
                    searchOlderForEntry()
                } else {
                    entry = nil
                    model.toast = Toast(String(localized: "Couldn't find the original message in the loaded chat."))
                }
            }
            return
        #endif
        case .line(let saved):
            if let anchor = ChatLines.readingAnchor(saved, in: lines) {
                id = anchor
            } else if store.backlogBuilt {
                // Further up than what is loaded: a cold start has the last two turns (the cache, the hub's first
                // page). Older pages until it shows, a few at most (#597); judged only on built lines, the page merges
                // before they are. Not found: stay at the newest. Left waiting, it used to yank the list there (and
                // stop following) whenever paging up later happened to load that line.
                if store.hasMore, scratch.entryPages < Self.entryPageLimit {
                    searchOlderForEntry()
                } else {
                    entry = nil
                }
                return
            }
        }
        guard let id else { return }
        entry = nil
        setFollow { $0.land() }
        if target == .latestAnswer, let i = lines.lastIndex(where: \.isInput) {
            landUnderInput(lines[i].id)
            return
        }
        scratch.landingSpan = nil
        pin.touched = false
        land(on: id) {
            // Flipped: anchoring at the scroll view's bottom is the top of the screen — the line starts the page.
            #if DEBUG || PERF_SIGNPOST
            ChatBaseline.count("entryWrite")
            #endif
            position.scrollTo(id: id, anchor: .bottomLeading)
            try await Task.sleep(for: .milliseconds(300))
            #if DEBUG || PERF_SIGNPOST
            ChatBaseline.count("entryWrite")
            #endif
            position.scrollTo(id: id, anchor: .bottomLeading)
            try await Task.sleep(for: .milliseconds(100))
            landed()
            try await keepLandingForFiles(\.lowerBound)
            try await mendBlankLanding(on: id)
        }
    }

    /// The saved place's search (`landEntry`): turns per older page, and pages at most.
    static let entryPageTurns = 10
    static let entryPageLimit = 10

    /// One older page for the saved place, then the look again once its lines are built. A page that fails or brings
    /// nothing ends the search (stay at the newest), as does leaving for another chat; each wait gives up after 10 s.
    func searchOlderForEntry() {
        guard !scratch.entrySearching else { return }
        scratch.entrySearching = true
        scratch.entryPages += 1
        let store = store, key = shownKey, generation = jumpRun.generation
        Task { @MainActor in
            defer { scratch.entrySearching = false }
            let deadline = ContinuousClock.now + .seconds(10)
            while store.isLoadingOlder, ContinuousClock.now < deadline { try? await Task.sleep(for: .milliseconds(50)) }
            let before = store.items.count
            let loaded = await model.loadOlder(key, turns: Self.entryPageTurns)
            guard generation == jumpRun.generation, shownKey == key, entry != nil else { return } // another chat, or the user took the list
            guard loaded, store.items.count > before else { entry = nil; return }
            while store.isRebuilding, ContinuousClock.now < deadline + .seconds(10) { try? await Task.sleep(for: .milliseconds(20)) }
            guard generation == jumpRun.generation else { return }
            scratch.entrySearching = false
            landEntry(currentLines())
        }
    }

    func land(on measuredLine: String? = nil, _ action: @escaping @MainActor () async throws -> Void) {
        guard scratch.presentationActive else { return }
        if landing != measuredLine { landing = measuredLine }
        jumpRun.land(action)
    }

    func invalidateScrollWork() {
        jumpRun.cancel()
        if landing != nil { landing = nil }
        if follow.mode == .landing { setFollow { $0.landed() } }
    }

    /// A landing is over: near the newest end it follows (a line in the last screenful lands there: what arrived after
    /// it was held back with no ↓, TestFlight 50/51), further up it reads (#597), by the geometry.
    func landed() {
        setFollow { $0.landed() }
        mendMisplacedStartSoon()
        mendMissingRowSoon()
    }

    /// The end sentinel (`bottomID`), the lazy stack's first row, was laid out `y` from the stack's top: 0 when the stack
    /// placed its rows from its start.
    func startPlaced(at y: CGFloat) {
        guard abs(scratch.startY - y) > 0.5 else { return }
        scratch.startY = y
        mendMisplacedStartSoon()
    }

    /// The newest line was laid out with vertical span `span` in `ChatPin.space`.
    func newestPlaced(_ span: ChatRowSpan) {
        if let last = scratch.newestLineSpan, last.id == span.id,
           abs(last.minY - span.minY) <= 0.5, abs(last.maxY - span.maxY) <= 0.5 { return }
        scratch.newestLineSpan = span
        mendMisplacedStartSoon()
    }

    /// The pending/undelivered row sitting directly before the newest line was laid out with `span` in `ChatPin.space`.
    func beforeNewestPlaced(_ span: ChatRowSpan) {
        if let last = scratch.beforeNewestSpan, last.id == span.id,
           abs(last.minY - span.minY) <= 0.5, abs(last.maxY - span.maxY) <= 0.5 { return }
        scratch.beforeNewestSpan = span
        mendMisplacedStartSoon()
    }

    /// Nothing is drawn between the end sentinel (`bottomID`) and the first row of `stackRows`: no rewound-tail banner,
    /// voice captions, error label, live streamed text, or typing indicator.
    var nothingBeforeStackRows: Bool {
        (editBranches.viewingHistory || branchProjection.tailDisclosure == nil || store.tailBranches.isEmpty)
            && !(viewing == nil && !editBranches.viewingHistory && (model.voice?.isBound(to: key) ?? false))
            && (store.error == nil || store.shouldShowItemsLoadError)
            && (editBranches.viewingHistory || !hasLiveTail)
            && (editBranches.viewingHistory || frozen != nil || (sendPhase == nil && !startingTurn(shownPending)))
    }

    /// Nothing is drawn between the end sentinel and the newest line (`chatRows`): no streamed words, typing line,
    /// bottom-anchored unsent message, error or call captions.
    var newestAlone: Bool {
        if !scratch.stackRows.isEmpty {
            return ChatLines.isNewestAlone(
                in: scratch.stackRows,
                newestLineID: scratch.lines.last?.id,
                nothingBeforeStackRows: nothingBeforeStackRows
            )
        }
        return shownPending.isEmpty && (editBranches.viewingHistory || keptUndelivered.isEmpty) && nothingBeforeStackRows
    }

    /// The stack placed its newest end by estimate (#7382) or mislaid the pending/newest boundary (#22618): the sentinel
    /// off the stack's top, the newest line overlapping the sentinel or its preceding pending bubble, a blank gap past
    /// them, or a drawn newest line collapsed to <= 1 pt.
    var startMisplaced: Bool {
        let newestID = scratch.lines.last?.id
        let newestExpected = scratch.lines.last.map { ChatStackRow.line($0).expectsVisibleBox(assistantStyle: style == .assistant) } ?? false
        let newestDrawn = newestID.map { scratch.drawnLines.contains($0) } ?? false
        let beforeID = scratch.beforeNewestID
        let beforeIsFirst = beforeID != nil && nothingBeforeStackRows && scratch.stackRows.first?.id == beforeID
        return ChatLines.isStartMisplaced(
            startY: scratch.startY,
            newestLine: scratch.newestLineSpan,
            newestLineID: newestID,
            beforeNewest: scratch.beforeNewestSpan,
            beforeNewestID: beforeID,
            beforeNewestIsFirst: beforeIsFirst,
            newestAlone: newestAlone,
            newestDrawn: newestDrawn,
            newestExpectedVisible: newestExpected,
            spacing: layout.rowSpacing,
            slack: Self.startSlack
        )
    }

    /// Expected-visible row missing from `scratch.drawnLines` while rows on both sides of it are drawn (an unmaterialized
    /// interior hole in the flipped `LazyVStack`), or the newest line absent above a drawn pending bubble despite ample
    /// open viewport space above it (#22618).
    func missingVisibleRowID() -> String? {
        let rows = scratch.stackRows
        guard !rows.isEmpty else { return nil }
        var drawn = Set(scratch.drawnLines)
        #if DEBUG
        if Self.simulateMissingRow, scratch.missingRowMends == 0,
           !shownPending.isEmpty,
           (pin.measuredNewestGap ?? scratch.newestGap) > 80,
           let newestID = scratch.lines.last?.id,
           drawn.contains(newestID) {
            drawn.remove(newestID)
        }
        #endif
        let assistant = style == .assistant
        if let hole = ChatLines.missingVisibleRowID(in: rows, drawn: drawn, assistantStyle: assistant) {
            return hole
        }
        if let beforeID = scratch.beforeNewestID,
           let before = scratch.beforeNewestSpan, before.id == beforeID {
            let gap = max(0, pin.measuredNewestGap ?? scratch.newestGap)
            let visibleHeight = max(0, scratch.listFrame.height - Self.endRoom - headerRoom - 10)
            let knownNextHeight = scratch.newestLineSpan.flatMap { $0.id == scratch.lines.last?.id ? $0.height : nil }
            if let blank = ChatLines.blankRowAboveAnchorID(
                in: rows,
                drawn: drawn,
                anchorID: beforeID,
                anchorMaxY: before.maxY,
                visibleMaxY: gap + visibleHeight,
                spacing: layout.rowSpacing,
                knownNextHeight: knownNextHeight,
                assistantStyle: assistant
            ) {
                return blank
            }
        }
        return nil
    }

    /// How far off the newest end may be placed before the list is built again (rounding, a pixel).
    static let startSlack: CGFloat = 1

    /// `mendMisplacedStart` a moment later, if the stack still has it so then: rows coming in or going out at the newest
    /// end are placed over a few frames.
    func mendMisplacedStartSoon() {
        guard scratch.presentationActive, startMisplaced else { return }
        scratch.startMendTask?.cancel()
        let generation = jumpRun.generation
        scratch.startMendTask = Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(300))
            guard !Task.isCancelled, generation == jumpRun.generation else { return }
            mendMisplacedStart()
        }
    }

    /// `mendMissingRow` a moment later if an interior row or the newest reply above a pending bubble stays missing from
    /// `drawnLines` once the list comes to rest (#22618).
    func mendMissingRowSoon() {
        guard scratch.presentationActive else { return }
        guard missingVisibleRowID() != nil else {
            scratch.missingRowTask?.cancel()
            scratch.missingRowTask = nil
            return
        }
        scratch.missingRowTask?.cancel()
        let generation = jumpRun.generation
        scratch.missingRowTask = Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(200))
            guard !Task.isCancelled, generation == jumpRun.generation else { return }
            mendMissingRow()
        }
    }

    /// The lazy stack placed its newest rows away from where its content starts (#7382, #1942, #22618). After a landing
    /// far from the newest end or after queuing an offline bubble above a long reply, SwiftUI can leave rows placed by
    /// estimated heights, never corrected: rows taller than estimated overlap the sentinel or pending bubble, while shorter
    /// estimates leave blank room. Done once the newest line (or its preceding pending bubble) is on screen and nothing
    /// moves the list: not under a finger, in a glide, a jump, a landing or a held row; otherwise the next time the list
    /// comes to rest. Logged (category `chat-landing`) with numbers only.
    func mendMisplacedStart() {
        guard startMisplaced, !scratch.userDragging, entry == nil, landing == nil, !pin.holding,
              let newest = scratch.lines.last else { return }
        let newestOrPendingDrawn = scratch.drawnLines.contains(newest.id)
            || (scratch.beforeNewestID.map { scratch.drawnLines.contains($0) } ?? false)
        guard newestOrPendingDrawn else { return }
        if let list = pin.list, list.isTracking || list.isDecelerating || jumpRun.running { return }
        // A list that keeps reporting a misplaced start is left alone after one try a second: never a loop of builds.
        guard Date.now.timeIntervalSince(scratch.startMendedAt) > 1, spendListMend() else { return }
        scratch.startMendedAt = .now
        let start = Int(scratch.startY), placed = Int(scratch.newestLineSpan?.minY ?? 0)
        #if DEBUG
        scratch.startMends += 1
        #endif
        let savedGap = max(0, pin.measuredNewestGap ?? scratch.newestGap)
        let viewportHeight = max(pin.list?.bounds.height ?? 0, scratch.listFrame.height)
        let stackRowIDs = scratch.stackRows.map(\.id)
        var anchorID = ChatLines.misplacedStartAnchorID(
            savedGap: savedGap,
            viewportHeight: viewportHeight,
            stackRowIDs: stackRowIDs,
            visibleLines: scratch.visibleLines,
            drawnLines: scratch.drawnLines,
            newestID: newest.id
        )
        if savedGap > ChatListRebuildRestore.snapTolerance, anchorID == newest.id,
           let readingAnchor = ChatLines.visibleReadingAnchorID(
               stackRowIDs: stackRowIDs,
               visibleLines: scratch.visibleLines,
               drawnLines: scratch.drawnLines,
               newestID: newest.id
           ) {
            anchorID = readingAnchor
        }
        rebuildListPreservingPosition(
            anchorID: anchorID,
            reason: "misplaced newest end: sentinel at \(start), newest line at \(placed) pt"
        )
    }

    /// Rebuilds the flipped lazy stack when SwiftUI leaves an expected-visible row unmaterialized in the middle of the
    /// viewport (or leaves blank space above a drawn pending bubble), restoring the user's scrolled reading spot (#22618).
    func mendMissingRow() {
        guard !scratch.userDragging, entry == nil, landing == nil, !pin.holding,
              let missingID = missingVisibleRowID() else { return }
        if let list = pin.list, list.isTracking || list.isDecelerating || jumpRun.running { return }
        guard Date.now.timeIntervalSince(scratch.startMendedAt) > 1, spendListMend() else { return }
        scratch.startMendedAt = .now
        let drawnCount = scratch.drawnLines.count
        let rowCount = scratch.stackRows.count
        #if DEBUG
        scratch.missingRowMends += 1
        #endif
        rebuildListPreservingPosition(
            anchorID: missingID,
            reason: "missing visible row in flipped stack (drawn \(drawnCount)/\(rowCount))"
        )
    }

    /// One of the builds these rows have left (`ListMendBudget`): the two mends above share them.
    func spendListMend() -> Bool {
        scratch.mendBudget.spend(.init(conversation: shownKey, width: Int(scratch.listFrame.width.rounded()),
                                       rows: scratch.stackRows.map(\.id)))
    }

    /// Rebuilds the flipped `LazyVStack` (`listBuild += 1`) to clear corrupted lazy layout/eviction state, then restores
    /// the user's reading position on the newly attached `UIScrollView` (or returns to the newest end when already there).
    func rebuildListPreservingPosition(anchorID: String?, reason: String) {
        let key = shownKey
        let oldList = pin.list
        let savedGap = max(0, pin.measuredNewestGap ?? scratch.newestGap)
        let wasFollowing = follow.follows
        let viewportHeight = max(oldList?.bounds.height ?? 0, scratch.listFrame.height)
        let restore = ChatListRebuildRestore.plan(
            savedGap: savedGap,
            wasFollowing: wasFollowing,
            viewportHeight: viewportHeight,
            anchorID: anchorID
        )
        scratch.startY = 0
        scratch.newestLineSpan = nil
        scratch.beforeNewestSpan = nil
        scratch.drawnLines = []
        Self.landingLog.notice("\(reason, privacy: .public); built again (gap \(Int(savedGap.rounded()), privacy: .public) pt)")
        switch restore {
        case .snapToNewest:
            listBuild += 1
            setFollow { $0.follow() }
            position.scrollTo(edge: .top)
            return
        case .directOffset, .anchorRow:
            // Forget any retained `.top` edge before recreating the ScrollView so the new UIScrollView is not pinned
            // to the newest end while the scrolled reading offset is restored.
            position = ScrollPosition(idType: String.self)
            listBuild += 1
        }
        land {
            for _ in 0..<10 {
                try await Task.sleep(for: .milliseconds(30))
                guard scratch.presentationActive, shownKey == key, !scratch.userDragging, entry == nil, landing == nil else { return }
                if let newList = pin.list, newList !== oldList {
                    switch restore {
                    case .snapToNewest:
                        return
                    case .directOffset(let gap, let fallbackAnchorID):
                        // Wait for the rebuilt flipped LazyVStack to lay out enough content height to hold `gap`
                        // rather than clamping immediately to `oldest == newest` (the bottom).
                        for _ in 0..<10 {
                            try await Task.sleep(for: .milliseconds(30))
                            guard scratch.presentationActive, shownKey == key, pin.list === newList, !scratch.userDragging,
                                  !newList.isTracking, !newList.isDecelerating else { return }
                            if let target = ChatListRebuildRestore.directTarget(
                                newest: ChatJumpRun.newest(newList),
                                oldest: ChatJumpRun.oldest(newList),
                                savedGap: gap
                            ) {
                                newList.setContentOffset(CGPoint(x: newList.contentOffset.x, y: target), animated: false)
                                reconcileNewestGeometry()
                                return
                            }
                        }
                        if let fallbackAnchorID {
                            setFollow { $0.read() }
                            position.scrollTo(id: fallbackAnchorID, anchor: .center)
                        } else if let target = ChatListRebuildRestore.fallbackDirectTarget(
                            newest: ChatJumpRun.newest(newList),
                            oldest: ChatJumpRun.oldest(newList),
                            savedGap: gap
                        ) {
                            newList.setContentOffset(CGPoint(x: newList.contentOffset.x, y: target), animated: false)
                            reconcileNewestGeometry()
                        }
                    case .anchorRow(let id):
                        try await Task.sleep(for: .milliseconds(30))
                        guard scratch.presentationActive, shownKey == key, pin.list === newList, !scratch.userDragging,
                              !newList.isTracking, !newList.isDecelerating else { return }
                        setFollow { $0.read() }
                        position.scrollTo(id: id, anchor: .center)
                    }
                    return
                }
            }
            if scratch.presentationActive, let anchorID, shownKey == key, !scratch.userDragging {
                setFollow { $0.read() }
                position.scrollTo(id: anchorID, anchor: .center)
            }
        }
    }

    /// Opened again at the place it was left, a chat on a phone showed only its header, ↓ and the composer, no line
    /// drawn anywhere, until it was closed (#1386; never on a simulator). A landing that leaves no line in the viewport
    /// builds the list again and lands once more; still nothing, it goes to the newest. Each step writes one line to the
    /// system log (category `chat-landing`) with counts and geometry only, never ids or text.
    func mendBlankLanding(on id: String) async throws {
        let key = shownKey
        var pretend = false
        #if DEBUG
        pretend = Self.blankLanding
        if pretend, let list = pin.list { list.contentOffset.y = list.contentSize.height + 2 * list.bounds.height }
        #endif
        for attempt in 1...2 {
            try await Task.sleep(for: .milliseconds(150))
            guard scratch.presentationActive else { return }
            let lines = scratch.lines
            let blank = scratch.drawnLines.isEmpty || pretend
            pretend = false
            guard shownKey == key, !lines.isEmpty, blank, !scratch.userDragging, entry == nil else {
                if attempt > 1 { logLanding("mended", attempt: attempt - 1, on: id, lines: lines) }
                return
            }
            logLanding("blank", attempt: attempt, on: id, lines: lines)
            #if DEBUG
            scratch.blankLandings += 1
            #endif
            listBuild += 1
            try await Task.sleep(for: .milliseconds(50))
            guard scratch.presentationActive else { return }
            if attempt == 1, lines.contains(where: { $0.id == id }) {
                setFollow { $0.land() }
                position.scrollTo(id: id, anchor: .bottomLeading)
                try await Task.sleep(for: .milliseconds(300))
                if scratch.presentationActive { position.scrollTo(id: id, anchor: .bottomLeading) }
                landed()
            } else {
                setFollow { $0.follow() }
                position.scrollTo(edge: .top)
            }
        }
        try await Task.sleep(for: .milliseconds(150))
        guard scratch.presentationActive, shownKey == key else { return }
        logLanding(scratch.drawnLines.isEmpty ? "still blank" : "mended", attempt: 2, on: id, lines: scratch.lines)
    }

    static let landingLog = Logger(subsystem: "persona", category: "chat-landing")

    /// One line about a landing: where the target is among the lines, what is drawn, where the list is.
    func logLanding(_ what: String, attempt: Int, on id: String, lines: [ChatLine]) {
        let at = lines.firstIndex(where: { $0.id == id }) ?? -1
        let list = pin.list
        let offset = list.map { Int($0.contentOffset.y) } ?? -1
        let content = list.map { Int($0.contentSize.height) } ?? -1
        let height = list.map { Int($0.bounds.height) } ?? -1
        Self.landingLog.notice("""
            \(what, privacy: .public) after landing (try \(attempt, privacy: .public)): line \(at, privacy: .public) of \(lines.count, privacy: .public), \
            drawn \(scratch.drawnLines.count, privacy: .public), visible \(scratch.visibleLines.count, privacy: .public), \
            offset \(offset, privacy: .public), content \(content, privacy: .public), height \(height, privacy: .public), \
            mode \(String(describing: follow.mode), privacy: .public), build \(listBuild, privacy: .public)
            """)
    }

    /// New content arrived: following goes to the newest, unless a tapped header is held in place (`ChatPin`). Nothing
    /// here turns following on; that is `ChatFollow`'s (it used to, at the newest end untouched, to make up for the
    /// sentinel and following disagreeing: #754).
    func contentArrived(foldChrome: Bool) {
        // A finger on the list: not even at the newest end. The scroll phase says `tracking` only once the finger has
        // moved; touched down near the newest, the chat jumped there under it (`ScrollUnderPushTests`, 263 pt).
        if pin.list?.isTracking == true { return }
        guard follow.follows, !pin.holding else { return }
        // ↓ is on its way to the newest end: it gets there whatever arrives meanwhile (the flipped list's newest end is
        // offset 0 however much comes in), and a jump of this one's would cut its glide short. It looks again once there.
        if jumpRun.running { return }
        // More than a screen away while following: a work line opened at the newest end of a running turn, its steps
        // between the header and the newest. Its next step glides there rather than jumping a screen or more.
        scrollToEnd(animated: scratch.listFrame.height > 0 && scratch.newestGap > scratch.listFrame.height)
        if foldChrome, userScrolled { hideChrome() }
    }

    /// How much of your last message stays on screen above the answer: about its last line (and the bubble's edge).
    static let inputTail: CGFloat = 34

    /// A finished turn you have not seen: your message's last line at the top of the page, the agent's answer under it.
    /// Jumps to the message, then moves by what is measured (rows not drawn yet only have estimated heights). The
    /// header folds to its slim bar at once (you came to read; it would fold a moment later anyway and uncover more of
    /// your message), so the page is laid out against the slim bar.
    func landUnderInput(_ input: String) {
        scratch.landingSpan = nil
        pin.touched = false
        land(on: input) {
            position.scrollTo(id: input, anchor: .bottomLeading)
            for n in 0..<8 {
                try await Task.sleep(for: .milliseconds(60))
                if n == 1 { hideChrome() } // once the header has measured itself
                guard let bottom = scratch.landingSpan?.upperBound, scratch.listFrame.height > 0 else { continue }
                let want = scratch.listFrame.minY + (style == .dev ? (sideBars ? sideHeaderHeight : chrome.settledHeight) : AssistantTopBar.room(railEdge) + topExtra) + Self.inputTail
                let off = want - bottom // > 0: too high; the flipped list scrolls toward older to lower it
                if abs(off) < 1 { break }
                scrollList(to: chrome.offset + off)
            }
            landed()
            try await keepLandingForFiles(\.upperBound)
            try await mendBlankLanding(on: input)
        }
    }

    /// The landing's last step. Files named on the first screen turn into their names as the computer answers, usually within a
    /// moment: they wait until the list is where it lands (`FilePresence.settled`), and are put in from here on, the `edge` of
    /// the line landed on put back in the same pass as each is laid out (`ChatScratch.landingSpan`), so that nothing moves
    /// (#40074). An answer that takes longer, or comes after a finger touched the list, waits for the newest end.
    func keepLandingForFiles(_ edge: KeyPath<ClosedRange<CGFloat>, CGFloat>) async throws {
        defer {
            scratch.landingKeeps = nil
            if !Task.isCancelled { // else what took the list has its own landing, or none
                landing = nil
                mendMisplacedStartSoon()
                mendMissingRowSoon()
            }
        }
        let files = FileScope(machine: key.machineRef, cwd: session?.cwd ?? "")
        // At the newest end the list keeps its place by itself.
        guard !pin.touched, pin.readsHistory, let at = scratch.landingSpan?[keyPath: edge],
              pin.waits || model.filePresence.asking(in: files) else { return }
        // From here on only this moves the list: holding the row's id, SwiftUI put it back too, a frame later, and the page stood
        // twice as far off.
        position = ScrollPosition(idType: String.self)
        scratch.landingKeeps = (edge, at, pin)
        pin.runWaiting()
        for _ in 0..<25 where !pin.touched && model.filePresence.asking(in: files) { try await Task.sleep(for: .milliseconds(60)) }
        try await Task.sleep(for: .milliseconds(100)) // laid out
    }

    func savedReadPosition() -> String? {
        #if DEBUG
        if streamScrollFixture != nil { return nil }
        #endif
        if store.clearFloorSeq == nil { return UserDefaults.standard.string(forKey: readKey) }
        let saved = UserDefaults.standard.dictionary(forKey: readKey)
        return ChatStore.restoreReadingLine(history: store.history, savedHistory: saved?["history"] as? String,
                                            line: saved?["line"] as? String)
    }

    var readingScope: ChatReadingCheckpoint.Scope? {
        guard !backgroundActivity, viewing == nil, let chat = model.existingChat(shownKey) else { return nil }
        return .current(in: chat)
    }

    /// Only the checkpoint selected by the last visible layout is needed on departure.
    func rememberReadPosition() {
        #if DEBUG
        if streamScrollFixture != nil { return }
        let projections = ChatBaseline.lifecycle ? ChatBaseline.snapshot()["transcriptProjection", default: 0] : 0
        defer {
            if ChatBaseline.lifecycle {
                scratch.checkpointProjections += ChatBaseline.snapshot()["transcriptProjection", default: 0] - projections
            }
        }
        #endif
        let loadingSavedLine = if case .line = entry { true } else { false }
        guard let position = scratch.reading.leave(scope: readingScope, nearNewest: follow.near,
                                                   landing: loadingSavedLine || follow.mode == .landing || !entered) else { return }
        #if DEBUG || PERF_SIGNPOST
        let boundary: StaticString
        switch position {
        case .newest: boundary = scenePhase == .background ? "Background clear anchor" : "View clear anchor"
        case .line: boundary = scenePhase == .background ? "Background reading anchor" : "View reading anchor"
        }
        let interval = ChatBaseline.begin(boundary)
        defer { ChatBaseline.end(boundary, interval) }
        #endif
        position.save(to: .standard, key: readKey)
        #if DEBUG
        if case .line(let id, _) = position { scratch.checkpointLine = id } else { scratch.checkpointLine = nil }
        if scenePhase == .background {
            if position == .newest { scratch.latestCheckpoints += 1 } else { scratch.savedCheckpoints += 1 }
        }
        #endif
    }

    /// Requests a wider turn window when the oldest visible row is a collapsed background fold so older hubs that
    /// slice `turns` before background folding clear consecutive background runs cleanly.
    static func olderPageTurns(for lines: [ChatLine]) -> Int {
        let oldest = lines.first {
            if case .day = $0.content { return false }
            return true
        }
        func isBackground(_ line: ChatLine) -> Bool {
            switch line.content {
            case .backgroundGroup, .backgroundFold, .supervision: true
            default: false
            }
        }
        // The phone can present these same rows inside one work disclosure alongside ordinary receipts.
        let foldedBackground = oldest.map { isBackground($0) || $0.processRecords.contains(where: isBackground) } ?? false
        return ChatOlderPagingBudget.pageTurns(oldestIsFoldedBackground: foldedBackground)
    }

    func prefetchOlder() {
        let store = store
        guard userScrolled else { return }
        if store.hasMore, !store.isLoadingOlder {
            guard scratch.olderPaging.begin(hasMore: store.hasMore, loading: store.isLoadingOlder) else { return }
            let key = shownKey
            let turns = Self.olderPageTurns(for: scratch.lines)
            Task { @MainActor in
                defer { scratch.olderPaging.finish() }
                _ = await model.loadOlder(key, turns: turns)
            }
            return
        }
        #if canImport(PersonaAgentSwitch)
        if let next = scratch.nextEngineWindow,
           next.session.sessionID.rawValue != shownKey.sessionID,
           !engineHistory.isFailed(next.session.sessionID.rawValue) {
            Task { await engineHistory.loadNext(window: next, machineRef: shownKey.machineRef, api: model.api(shownKey.group)) }
        }
        #endif
    }

    /// The newest message is at offset 0 of the flipped list: an exact jump, no estimate involved.
    func scrollToEnd(animated: Bool = false) {
        guard scratch.presentationActive else { return }
        scratch.landingKeeps = nil // the line landed on is left: kept, it would pull the list back
        #if DEBUG
        scratch.endJumps += 1
        #endif
        // Reissuing the same SwiftUI edge is a no-op. Layout can move UIKit before its geometry callback, so
        // read and restore the actual offset if an existing edge request is already in place.
        if !animated, position.edge == .top, pin.restoreNewestEdge() { return }
        if animated {
            // On the list itself, as ↓ (`ChatJumpRun`): SwiftUI's animated scroll drew every text it passed again on
            // every frame (#5076). Its stored position is forgotten first, as ↓ does (#4788).
            if let list = pin.list, !Self.swiftUIJumps {
                if pin.holding { pin.release() }
                position = ScrollPosition(idType: String.self)
                jumpRun.start(list) { landedAtNewest(list, again: true) }
                return
            }
            jumpRun.cancel()
            let generation = jumpRun.generation
            withAnimation(Theme.Motion.standard, completionCriteria: .removed) {
                #if DEBUG || PERF_SIGNPOST
                ChatBaseline.count("followWrite")
                #endif
                position.scrollTo(edge: .top)
            } completion: {
                guard jumpRun.generation == generation else { return }
                reconcileNewestGeometry()
            }
        } else {
            #if DEBUG || PERF_SIGNPOST
            ChatBaseline.count("followWrite")
            #endif
            position.scrollTo(edge: .top)
        }
    }

    /// Revealing held-back rows can move UIKit to the end without another SwiftUI geometry callback (#1211).
    /// Read the real final position, including an interrupted jump, rather than forcing following or near=true.
    func reconcileNewestGeometry() {
        guard scratch.presentationActive, model.isSubscribed(shownKey, by: owner), let gap = pin.measuredNewestGap else { return }
        scratch.newestGap = gap
        scratch.atNewest = gap <= 0.5
        setFollow { $0.scrolled(gap: gap) }
    }

    /// On entry / returning to the chat tab: at the newest (already the natural start of the flipped list).
    func settleAtEnd() {
        let generation = jumpRun.generation
        Task { @MainActor in
            await Task.yield()
            if generation == jumpRun.generation, entry == nil, follow.follows { scrollToEnd() }
            try? await Task.sleep(for: .milliseconds(400))
            settled = true
        }
    }

    /// ↓: to the newest end, following, from anywhere and at any moment, a glide included (#3027). On the phone the jump
    /// runs on the list itself (`ChatJumpRun`): it stops the glide where it is, comes from a screen away at most and
    /// says when it is there; then what came in meanwhile is caught up with, and the geometry read from the list.
    func jumpToEnd() {
        #if DEBUG && (os(iOS) || os(visionOS))
        if pin.list?.isDecelerating == true { scratch.glideTaps += 1 }
        #endif
        Haptics.tap()
        invalidateScrollWork()
        entry = nil
        setFollow { $0.follow() }
        if style == .assistant, dock.canReexpandOnJumpToBottom {
            withAnimation(Theme.Motion.state) {
                _ = dock.handleJumpToBottom()
            }
        }
        if let list = pin.list {
            if pin.holding { pin.release() } // a tapped header held in place would put the list back each frame
            // SwiftUI's stored position still says where the user's own scrolling left the list. The jump moves the
            // scroll view, not that position: on the next change of content (the rows held back while reading, let in
            // by this tap; a streamed line; a row laid out taller than guessed) SwiftUI put the list back there, during
            // the jump or after it, and as it was following by then, ↓ was gone and nothing brought it back (#4788).
            // Forgotten here, as `ChatPin` forgets it before it moves the list; the newest end is stored once there.
            position = ScrollPosition(idType: String.self)
            #if DEBUG
            scratch.endJumps += 1
            let tapped = CACurrentMediaTime()
            #endif
            jumpRun.start(list) {
                #if DEBUG
                scratch.jumpMs = Int((CACurrentMediaTime() - tapped) * 1000)
                #endif
                landedAtNewest(list, again: true)
            }
            return
        }
        scrollToEnd(animated: true)
    }

    static let jumpLog = Logger(subsystem: "persona", category: "chat-jump")

    /// ↓'s jump is over: the geometry is read from the list (#1211), and following, SwiftUI's position is the newest end
    /// again, as every other way there leaves it, so what streams in next keeps the list there (it is there already:
    /// nothing moves). A finger that took the list meanwhile has decided already. `again`: a moment later the list is
    /// looked at once more, and if anything took it away from the newest end while it follows, it goes there again.
    func landedAtNewest(_ list: UIScrollView, again: Bool) {
        guard scratch.presentationActive, pin.list === list else { return }
        reconcileNewestGeometry()
        if follow.follows { scrollToEnd() }
        guard again else { return }
        land {
            try await Task.sleep(for: .milliseconds(300))
            guard pin.list === list, follow.follows, !jumpRun.running, !list.isTracking, !list.isDecelerating,
                  let gap = pin.measuredNewestGap, gap > ChatJump.there else { return }
            Self.jumpLog.notice("A jump to the newest landed, then the list moved \(Int(gap), privacy: .public) pt from it: again")
            #if DEBUG
            scratch.jumpSlips += 1
            #endif
            position = ScrollPosition(idType: String.self)
            jumpRun.start(list) { landedAtNewest(list, again: false) }
        }
    }

    /// ↓ shows: the follow state says so, once the chat has settled on entry.
    var arrowShows: Bool { follow.arrow && settled && !pinRising }

    func registerScrollCallbacks() {
        pin.letGo = { [position = $position] in position.wrappedValue = ScrollPosition(idType: String.self) }
        pin.onRising = { [rising = $pinRising] in rising.wrappedValue = $0 }
        pin.toggled = { [weak pin, follow = $follow, landing = $landing, scratch] closing in
            guard let pin else { return (false, false) }
            pin.jumps.cancel()
            if landing.wrappedValue != nil { landing.wrappedValue = nil }
            let how = Self.setFollow(follow, pin: pin) {
                let how = $0.toggledRow(closing: closing, atNewest: scratch.atNewest)
                $0.landed()
                return how
            }
            return (keep: how != .moment, rise: how == .rising)
        }
        pin.landed = { [weak pin, follow = $follow] in
            guard let pin, follow.wrappedValue.anchored else { return }
            Self.setFollow(follow, pin: pin) { $0.follow() }
        }
        pin.keepsPlace = { [weak scratch] in scratch?.landingKeeps != nil }
        pin.isRowDrawn = { [weak scratch] id in scratch?.drawnLines.contains(id) ?? false }
        #if DEBUG && (os(iOS) || os(visionOS))
        // The page measurements move the list's scroll view themselves (`PagePerf`): tell the chat a finger is on
        // it, as a drag does (`onScrollPhaseChange`), or it keeps following the newest end and puts its stored
        // position back whenever rows come in, and the list never gets far (#4970).
        PagePerf.touchers[ObjectIdentifier(pin)] = { [pin] list, down in
            guard pin.list === list else { return }
            if down {
                invalidateScrollWork()
                scratch.userDragging = true
                scratch.lastUserScroll = .now
                entry = nil
                userScrolled = true
                setFollow { $0.touched() }
                pin.letGo?()
                pin.release() // as a finger lets go of a kept header: it would put the list back (`ChatPin.keepHeld`)
            } else {
                scratch.userDragging = false
                setFollow { $0.released() }
                syncPlanLineShown()
            }
        }
        #endif
        #if DEBUG
        guard ScrollTrace.enabled else { return }
        ScrollTrace.shared.start(owner: ObjectIdentifier(pin), list: { [pin] in pin.list }) { [store, scratch, pin, follow = $follow, frozen = $frozen, position = $position] in
            Self.traceLine(follow: follow.wrappedValue, frozen: frozen.wrappedValue, scratch: scratch, store: store,
                           position: position.wrappedValue) + " sv \(pin.traceFrame) pin \(pin.traceHeld)"
        }
        #endif
    }

    /// Changes the follow state; written back only if it changed (the geometry reports every frame of a scroll, and
    /// each write would evaluate the page again).
    func setFollow(_ change: (inout ChatFollow) -> Void) {
        Self.setFollow($follow, pin: pin, change)
    }

    static func setFollow<Result>(_ follow: Binding<ChatFollow>, pin: ChatPin,
                                          _ change: (inout ChatFollow) -> Result) -> Result {
        var next = follow.wrappedValue
        let result = change(&next)
        guard next != follow.wrappedValue else { return result }
        // Out of a kept hold (↓, sending, the user's scrolling, a jump to a saved place): the pin lets go of the header
        // too; into another hold (folded, another line opened), what was tapped settles first.
        if follow.wrappedValue.anchored, !next.anchored || next.mode == .landing {
            if next.mode == .holding { pin.unkeep() } else { pin.release() }
        }
        follow.wrappedValue = next
        return result
    }

    /// An anchored header (`changeWork`) lost: the steps under it laid out all at once and the lazy list then measured
    /// them taller than it had guessed, so the header went off the top and left the list, and the pin had nothing to
    /// put back (BeautifulUI, #1173's test failed on master too). By id the list lays that row out exactly:
    /// it goes to the top, under the bar as far as `rise` let it, and the pin holds it from there.
    func keepHeader(_ key: String, rise: CGFloat) {
        let target = riseTop
        land(on: key) {
            defer { if landing == key { landing = nil } }
            for _ in 0..<3 {
                try await Task.sleep(for: .milliseconds(300))
                guard follow.anchored, isOpen(key), !scratch.userDragging,
                      scratch.stackRows.contains(where: { $0.id == key }) else { return }
                let drawn = scratch.drawnLines.contains(key)
                guard ChatWorkHeaderRecovery.needsRecovery(
                    rowDrawn: drawn,
                    y: scratch.workHeadY[key],
                    target: target,
                    listMaxY: scratch.listFrame.maxY
                ) else { return }
                pin.release()
                // Flipped: the scroll view's bottom edge is the top of the screen.
                position.scrollTo(id: key, anchor: .bottomLeading)
                try await Task.sleep(for: .milliseconds(100))
                guard follow.anchored, isOpen(key), !scratch.userDragging else { return }
                // The rest on the list itself, as the pin moves it (`ChatPin.list`): a point asked of `ScrollPosition`
                // was taken now as the offset, now as the offset past the content inset at the newest end (80 pt), and
                // the header was left that much short, under the top bar (y 69 for 149, 2026-12-10), where the pin then
                // kept it. Clamp and bound the delta so a stale or off-screen `workHeadY` can never throw the list
                // screens upward into older history.
                if let list = pin.list,
                   let corrected = ChatWorkHeaderRecovery.correctedOffset(
                       currentOffset: list.contentOffset.y,
                       targetY: target,
                       measuredY: scratch.workHeadY[key],
                       viewportHeight: scratch.listFrame.height,
                       newestOffset: ChatJumpRun.newest(list),
                       oldestOffset: ChatJumpRun.oldest(list),
                       rowDrawn: scratch.drawnLines.contains(key)
                   ) {
                    position = ScrollPosition(idType: String.self)
                    let x = list.contentOffset.x
                    list.setContentOffset(CGPoint(x: x, y: corrected), animated: false)
                }
                try await Task.sleep(for: .milliseconds(100))
                guard follow.anchored, isOpen(key), !scratch.userDragging else { return }
                pin.hold(key, slow: true, keep: true)
            }
        }
    }

    /// A header opened or folded: held while it settles (`ChatPin`'s hold), then as before; anchored, until something
    /// ends it (`ChatFollow.hold(anchored:)`).
    func holdFollow(anchored: Bool = false) {
        setFollow { $0.hold(anchored: anchored) }
        scratch.holds += 1
        let n = scratch.holds, generation = jumpRun.generation
        if anchored { return }
        Task { @MainActor in
            try? await Task.sleep(for: .seconds(ChatPin.holdTime))
            guard scratch.holds == n else { return }
            setFollow { $0.endHold() }
            guard jumpRun.generation == generation else { return }
            // Following again short of the newest (folded from an anchored open): back there.
            if follow.follows, !scratch.atNewest { scrollToEnd(animated: true) }
        }
    }

    /// Streamed words are drawn after the lines (`ChatLiveText`'s rule: not once the message is in the rows).
    var liveShown: Bool { store.hasLiveText }
    /// The chat draws live text: the assistant's in the main chat, and an agent's as Claude shows it in any chat of it
    /// (docs/integrations/claude-integration.md "Live replies (MessageDisplay)"), the same way.
    var drawsLive: Bool { !minimalReplies && !backgroundActivity && (style == .assistant || store.liveIsAgents) }

    var minimalReplies: Bool {
        #if os(iOS)
        #if DEBUG
        if streamScrollFixture != nil { return false }
        #endif
        return style == .assistant && !backgroundActivity && horizontalSizeClass == .compact
            && UIDevice.current.userInterfaceIdiom == .phone && prefersMinimalReplies
        #else
        false
        #endif
    }

    /// A delta can arrive before the session reports working. In that gap a quiet status takes the live text slot.
    var showsMinimalReplyProgress: Bool {
        minimalReplies && (frozen?.minimalReplyProgress ?? (liveTurnID == nil && sendPhase == nil && store.hasLiveText))
    }

    var hasLiveTail: Bool {
        showsMinimalReplyProgress || (drawsLive && (frozen.map { !$0.text.isEmpty } ?? store.hasLiveText))
    }

    /// Local feedback is per conversation, never a speculative change to the runtime's session state.
    var sendPhase: ChatSendFeedback.Phase? {
        _ = awaitTick
        guard !backgroundActivity, viewedAgent == nil, let feedback = store.sendFeedback else { return nil }
        // The queue strip already owns queued messages; do not add another progress home for them.
        if store.pending.contains(where: { $0.id == feedback.id }), !shownPending.contains(where: { $0.id == feedback.id }) { return nil }
        return feedback.visible(now: .now)
    }

    /// A message of yours is the newest thing and the agent has not begun on it: no turn running yet, the session at
    /// work or starting up, or the message just sent and the hub not saying working yet (#3853).
    func startingTurn(_ pending: [PendingMessage]) -> Bool {
        // A failed one is going nowhere (and may sit up in the chat, #6023).
        guard pending.contains(where: { $0.state != .failed }), liveTurnID == nil else { return false }
        return status.isActive || session?.starting == true || awaiting == .sending
    }

    var liveTurnID: String? {
        ChatLiveTurnResolver.liveTurnID(
            lastBlock: store.blocks.last,
            status: status,
            session: session,
            viewingSubagent: viewedAgent != nil,
            hasLiveText: store.hasLiveText,
            workIsForPending: viewedAgent == nil && ChatAwaitingTurn.workIsForPending(
                shownPending,
                status: status,
                stateSince: session?.stateSince,
                newestLine: store.newestLineAt
            ),
            sendFeedback: store.sendFeedback,
            sendPhase: sendPhase,
            awaitingTurnID: awaiting.turnID,
            lastTurnClosed: store.lastTurnClosed,
            hasPendingForegroundTool: store.hasPendingForegroundTool
        )
    }

    /// The live turn's reply, while it is still at work: no cost under it until the turn stops. Waiting on you, the
    /// reply is in, so the cost shows (#5470).
    var hiddenUsageAnswer: String? {
        guard let id = liveTurnID, session?.state != .needsYou,
              case .turn(let turn) = store.blocks.last, turn.id == id,
              let item = turn.answer?.answerItem else { return nil }
        return item.id
    }

    /// Messages sent from here that the transcript does not have yet, minus those Claude holds in its queue (the queue
    /// strip shows them).
    var shownPending: [PendingMessage] { backgroundActivity ? [] : pendingPlacement.chat }

    /// The row's kept messages (#10194) the transcript does not have yet (the row may lag behind the line).
    var keptUndelivered: [UndeliveredMessage] {
        guard !backgroundActivity, let list = session?.undelivered, !list.isEmpty else { return [] }
        return UndeliveredMessage.shown(list, landed: store.items.compactMap(\.clientMsgID),
                                        drawn: (store.pending + store.arriving).map(\.id.uuidString))
    }

    /// What was sent from here and is not in the transcript yet, split between the chat and the queue strip (#1461).
    var pendingPlacement: (strip: [PendingMessage], chat: [PendingMessage]) {
        QueuePlacement.split(store.arriving + store.pending, working: session?.status.isActive == true, queued: session?.queued ?? [],
                             stripShown: (style == .dev || session?.assistant == true))
    }

    /// The wait between a send and the hub's working (`ChatAwaitingTurn`); not for a subagent being viewed.
    var awaiting: ChatAwaitingTurn {
        _ = awaitTick
        guard viewedAgent == nil else { return .none }
        if let feedback = store.sendFeedback {
            if store.pending.contains(where: { $0.id == feedback.id }) || store.arriving.contains(where: { $0.id == feedback.id }) { return .none }
            if case .turn(let turn) = store.blocks.last, feedback.belongs(to: turn) { return .none }
        }
        let failed = session?.failureReason == nil ? nil : (session?.stateSince ?? .distantFuture)
        return ChatAwaitingTurn.of(pending: store.arriving + store.pending, last: store.blocks.last, status: status,
                                   failedSince: failed, now: .now)
    }

    /// When that wait runs out by itself, so the chat stops showing it as started then.
    var awaitDeadline: Date? {
        if let feedback = store.sendFeedback, feedback.phase != .finished { return feedback.deadline }
        return ChatAwaitingTurn.deadline(pending: store.arriving + store.pending, last: store.blocks.last)
    }

    var lastPromptID: String? { store.lastPromptID }

    var userInputIndexTrigger: ChatUserInputIndexLoader.Trigger {
        ChatUserInputIndexLoader.Trigger(
            key: shownKey,
            enabled: layout.on,
            resets: store.resets,
            latestInputID: store.latestIndexedInputID,
            history: store.history,
            reloading: store.isReloadingHistory,
            config: model.api(shownKey.group)?.config,
            includeBeforeClear: store.showingEarlierHistory && (store.clearFloorSeq ?? 0) > 0
        )
    }

    // Read the capsule state outside both the pane and the transcript. Changing the overlap
    // must not resolve the lines again or replace the inverted scroll view.
    var chatTranscript: some View {
        let transcript = ChatRegion(name: "ChatTranscript.body") { chatScroll() }
        return ChatRegion(name: "ChatTranscriptChrome.body") {
            let floatingCollapsed = compactFloatingLayoutCollapsed
            let under = floatingCollapsed ? 0 : underFooter
            transcript
                // Run on under the home indicator past the footer (`floatsComposer`) without taking its inset: safe
                // areas land on the wrong end of the flipped list, which keeps its own room (`underFooter`).
                .ignoresSafeArea(.container, edges: (floatsComposer || compactFloatingActive) ? .bottom : [])
                // Use the same overlap as the flipped list's content margin, including the bottom safe area.
                .overlay(alignment: .bottom) {
                    if !floatingCollapsed {
                        Self.footerFog(under: under, floatsComposer: floatsComposer,
                                       hasStatusRows: hasFooterStatusBackdrop, layout: layout)
                    }
                }
                // The navigator and the arrow keep to the part of the list over the footer.
                .overlay { if layout.on { EdgeScrubOverlay(state: scrub).padding(.bottom, under) } }
                .modifier(EdgeScrubbing(on: layout.on, band: scrubBand, changed: scrubbed))
                .stackSegment()
                .onChange(of: userInputIndexTrigger, initial: true) { _, next in
                    scratch.inputIndexLoader().note(next)
                }
                .tabActiveTask(id: shownKey) {
                    await runUserInputIndexLoader()
                }
                // not `tabActiveTask`: the app coming back to the front asks nothing (#10297)
                .task(id: "\(shownKey)|\(session?.permissionMode ?? "")|\(session?.bypassPending == true)") {
                    await loadModeChanges()
                }
                .tabActiveTask(id: navigationJump) {
                    guard let mark = navigationJump else { return }
                    await jumpToInput(mark)
                }
                .stackSegment()
                .overlay(alignment: .bottomTrailing) {
                    if !floatingCollapsed { arrowLayer.padding(.bottom, under) }
                }
                #if DEBUG
                .overlay(alignment: .topLeading) { if Self.scrollProbe || streamScrollFixture != nil { scrollState } }
                .screenProbe("chat", page: style == .assistant ? "assistant" : "agents",
                             ChatShown(key: shownKey.machineID + "/" + shownKey.sessionID, appeared: appearCount, highlighted: quoteFlash?.line))
                .overlay(alignment: .topLeading) {
                    #if DEBUG
                    if UnfoldTrace.enabled { unfoldProbe } else if ScreenProbe.enabled { rowsProbe }
                    #else
                    if ScreenProbe.enabled { rowsProbe }
                    #endif
                }
                #endif
                // It may get as short as the cards make it while the keyboard is up (its margins set no minimum of their own).
                .frame(minHeight: .zero)
                // On behind the top of the footer, which is drawn after it, over it (`underFooter`).
                .padding(.bottom, -under)
        }
    }

    var chatFooter: some View {
        ChatRegion(name: "ChatFooter.body") {
            VStack(alignment: .leading, spacing: 0) {
                #if os(iOS)
                directionClearFooter
                #endif
                pickOrFooter
            }
            .frame(maxWidth: readingMeasure, alignment: .leading)
            .frame(maxWidth: .infinity)
        }
            // Never wider than the page offers, whatever it holds (#18438). Pinning leading alignment keeps
            // the action bar and composer horizontally anchored across keyboard height transitions (#32101).
            .frame(minWidth: .zero, maxWidth: .infinity, alignment: .leading)
            .background {
                if !compactFloatingLayoutCollapsed && hasFooterStatusBackdrop {
                    Theme.pageBackground.ignoresSafeArea(.container, edges: .bottom)
                }
            }
            .layoutPriority(usesShellComposer ? 1 : 0)
            #if os(iOS)
            .overlay(alignment: .top) { MessageCopyToast(menu: menu) }
            #endif
            // What the footer takes of the page: the pending cards grow into the rest while the keyboard is up.
            // Exact, like the cards' own height inside it (`PendingCards.shown`): the cards take one from the other for
            // what the footer holds besides them, which must not move with their own height (#1580).
            .onGeometryChange(for: CGFloat.self) { geometry in
                #if DEBUG || PERF_SIGNPOST
                ChatBaseline.count("footerMeasurement")
                #endif
                return geometry.size.height
            } action: { h in
                if abs(footerRoom.footer - h) >= 0.5 { footerRoom.footer = h }
            }
            #if os(iOS)
            .modifier(CompactFloatingFooter(isCollapsed: { compactFloatingCollapsed },
                                            usesZeroHeight: { compactFloatingLayoutCollapsed }))
            #endif
            #if DEBUG
            // Where the foot of the conversation actually landed on the window, noted with the shell's events so
            // a test can read the whole history after a push instead of racing it (#25538): the footer went below
            // the screen for about a frame as a chat was pushed, which no query made in time could catch.
            .onGeometryChange(for: CGFloat.self) {
                $0.frame(in: .global).maxY // perf-ok: DEBUG only, one scalar, no release cost
            } action: { y in
                ShellTrace.shared.note("footer \(Int(y.rounded()))")
            }
            #endif
    }

    /// The chat is an upside-down list (newest first, flipped back on screen), the way chat apps do it: the newest
    /// message sits at scroll offset 0, so opening the page, following new messages and ↓ are exact jumps to 0 — a
    /// lazy stack never has to estimate its way to the bottom (that is what left pages blank). Older pages load at the
    /// far end and never push what you are reading.
    @ViewBuilder var chatPane: some View {
        // The list above, the composer below — stacked, not overlaid: with the keyboard up the whole page gets
        // shorter and the newest message (offset 0 of the flipped list) stays right above the composer.
        VStack(spacing: 0) {
            // A hairline above the list: a scroll view touching the top safe area extends under it and adds its
            // inset — at the wrong end once flipped. Not touching it, the list gets no safe area at all (the
            // composer below keeps it off the bottom and the keyboard).
            Color.clear.frame(height: Theme.Size.line)
            if editBranches.viewingHistory {
                HistoryBranchBanner(
                    banner: branchProjection.banner,
                    loading: editBranches.loadingBranchID != nil,
                    error: editBranches.branchError,
                    partial: branchProjection.activePayload?.partial == true,
                    archivedNotice: editBranches.archivedNotice,
                    onRetry: { editBranches.retrySelectedBranch(key: shownKey, model: model) },
                    onReturn: { invalidateScrollWork(); editBranches.returnToCurrent() }
                )
                .padding(.top, headerRoom)
            } else if store.shouldShowItemsLoadError {
                ItemsLoadErrorBanner(
                    kind: store.pageErrorKind ?? .failed,
                    detail: store.pageError,
                    retrying: store.retryingItems,
                    autoRetryPending: store.autoRetryPending,
                    onRetry: { model.retryLoadItems(shownKey) }
                )
                .padding(.top, headerRoom)
            }
            chatTranscript
            // A stack of its own, laid out before the list (which may get as short as nothing): with an attachment over the
            // shell's composer (a photo, a quote) the footer kept its height while the draft grew, and the field held a line
            // and a half of it, cut at its top (#3703, the open iPhone Duo on its side with the keyboard up). Priority on
            // the region alone did not do it. Not the classic composer's island, which takes what it is offered until it
            // has measured itself.
            chatFooter
        }
        #if os(iOS)
        .overlay(alignment: .bottomTrailing) {
            ChatRegion(name: "ChatCapsule.body") {
                if compactFloatingCollapsed { compactFloatingBottomOverlay() }
            }
        }
        .background {
            if compactFloatingActive {
                compactFloatingObservers()
            }
        }
        #endif
        // The height the page offers, even when what is in it is taller: the pending cards size themselves by it. A
        // frame with both bounds takes the offered size whatever the content (not a design value: no token for it).
        .frame(minHeight: .zero, maxHeight: .infinity)
        #if os(iOS)
        // On unfolded iPhone Duo landscape:
        // - Bottom (when no docked software keyboard is up): ignore container bottom safe area and apply
        //   `DuoExpandedBottomLayout.restingBottomClearance` inside `mainFooter` so the composer aligns with the left
        //   sidebar footer instead of stacking full `safeAreaInsets.bottom + Theme.Space.s`.
        // - Horizontal side-bar edge (when `DuoTrailingActionRail` is off): ignore the container's `duoSideBarEdge`
        //   safe area so the transcript, bubbles/cards, and composer expand to the edge while only the top floating
        //   header (`AssistantTopBar` / `ChatView.sideHeader`) stays clear of the status-bar corner.
        .ignoresSafeArea(.container, edges: DuoExpandedReadingAreaLayout.ignoredContainerEdges(
            ignoresBottom: duoLandscapeBottomClearance != nil,
            expandedEdge: duoExpandedSideEdge
        ))
        #endif
        // A floating keyboard floats over the page: the composer stays at the bottom, the list keeps its height (#2565).
        .keepsHeightUnderUndockedKeyboard()
        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { h in
            if abs(footerRoom.height - h) >= 1 { footerRoom.height = h }
        }
        .onGeometryChange(for: CGFloat.self) { $0.safeAreaInsets.bottom } action: { b in
            if abs(paneSafeBottom - b) >= 1 { paneSafeBottom = b }
        }
        // As short as the list may get while the keyboard is up: the header over it (folded or not) and the hairline above
        // it. The cards take the rest (#1912).
        .onChange(of: headerRoom, initial: true) { _, h in
            footerRoom.listFloor = Theme.Size.line + Theme.Space.s // and a gap over 「N 个待处理」
            footerRoom.fixedHeader = h
            footerRoom.chrome = style == .dev && !sideBars ? chrome : nil
            pin.riseTop = scratch.listFrame.minY + h + Theme.Space.l // `riseTop`, with the header's new height
        }
        .background {
            ChatCodexFollowDriver(
                key: key,
                awaitingPane: session?.awaitingFirstMessage == true ? session?.paneID : nil,
                model: model
            ) { next in
                switchTo(next)
            }
        }
        .environment(\.chatLayout, layout)
        .modifier(ReplyUsageLoader(
            items: store.items,
            lines: currentLines(),
            persona: style == .assistant,
            hideAnswerID: hiddenUsageAnswer,
            canAsk: model.api(shownKey.group) != nil,
            group: shownKey.group,
            catalog: { ids in
                guard let api = model.api(shownKey.group) else { throw CancellationError() }
                return try await api.catalogPrices(ids)
            }))
        .stackSegment()
        .environment(\.openSubagent, actions.openSubagent)
        .environment(\.openChildSession, childOpener)
        .environment(\.openPlan, actions.openPlan)
        .environment(\.subagentsByCall, subagentsByCall)
        .environment(\.childSessionRows, Dictionary(scratch.childRows.map { ($0.key, $0) }, uniquingKeysWith: { _, newer in newer }))
        .environment(\.showsChildHarness, style != .assistant)
        .task(id: model.revealChild) {
            guard let reveal = model.revealChild,
                  let target = ChildSessionLines.target(matching: reveal, in: ChatLines.navigationLines(currentLines())) else { return }
            if let sid = target.supervisionID { revealRecord(sid) }
            if !isOpen(target.groupID) { flipWork(target.groupID) }
        }
        .stackSegment()
        .environment(\.workflowChat, key)
        .environment(\.chatActions, actions)
        .environment(\.subagentParent, key)
        .environment(\.openFold, actions.openFold)
        .environment(\.taskIndex, store.tasks)
        .environment(\.jumpToCall, actions.jumpToCall)
        .environment(\.openQuote, actions.openQuote)
    }

    /// How the chat draws (#1666): the new conversation layout in Persona's conversations on iPhone and iPad.
    var layout: ChatLayout {
        var layout = ChatLayoutSettings.shared.layout(assistant: style == .assistant)
        layout.reading = layout.on && !backgroundActivity && shell?.phoneChats == true
        return layout
    }

    /// Resolves the list's live window frame on demand (only when an edge-scrub touch begins/moves) from the attached
    /// `UIScrollView`, avoiding per-frame `.frame(in: .global)` geometry updates during horizontal shell/drawer slides.
    func listWindowFrame() -> CGRect {
        if let list = pin.list, list.window != nil {
            var f = list.convert(list.bounds, to: nil)
            if scratch.listFrame.height > 0 { f.size.height = min(f.height, scratch.listFrame.height) }
            return f
        }
        return scratch.listFrame
    }

    /// Where a finger held still opens the right-edge navigator (window coordinates): the band along the list's right
    /// edge, below the top bar floating over it.
    var scrubBand: () -> CGRect {
        let room = headerRoom
        return {
            let f = listWindowFrame()
            return CGRect(x: f.maxX - Theme.Size.edgeBand, y: f.minY + room, width: Theme.Size.edgeBand, height: max(0, f.height - room))
        }
    }

    #if os(iOS)
    /// The right-edge navigator's finger (`EdgeScrubGesture`): opens on the messages the user typed, picks as it moves,
    /// goes to the picked one as it lets go, if it moved to one (#2615).
    func scrubbed(_ p: CGPoint, _ phase: UIGestureRecognizer.State) {
        let windowFrame = listWindowFrame()
        let y = p.y - windowFrame.minY
        switch phase {
        case .began:
            let opened = withAnimation(Theme.Motion.state) {
                scrub.open(navigationMarks(), height: scratch.listFrame.height, top: headerRoom, at: y)
            }
            if opened { EdgeScrubHaptics.open() }
        case .changed:
            if scrub.move(to: y) { EdgeScrubHaptics.tick() }
        case .ended:
            // The tick it opened on is only where the finger happened to be: letting go there is no choice.
            let chosen = scrub.moved
            if let mark = withAnimation(Theme.Motion.state, { scrub.close() }), chosen { navigationJump = mark }
        default:
            withAnimation(Theme.Motion.state) { _ = scrub.close() }
        }
    }
    #else
    func scrubbed(_ p: CGPoint, _ phase: Int) {}
    #endif

    /// Derive only when opening the navigator, never on scroll frames. Loaded history expands the initial window.
    func navigationMarks() -> [EdgeMark] {
        ChatUserNavigation.marks(index: userInputIndex?.key == shownKey ? userInputIndex?.index : nil,
                                 lines: currentLines(), history: store.history, revealingOlder: userScrolled)
    }

    func runUserInputIndexLoader() async {
        let key = shownKey, store = store, loader = scratch.inputIndexLoader()
        loader.note(userInputIndexTrigger)
        await loader.run(
            for: key,
            fetch: { targetKey in
                guard let api = model.api(targetKey.group) else { throw CancellationError() }
                let includesEarlierItems = store.showingEarlierHistory && (store.clearFloorSeq ?? 0) > 0
                return try await api.userInputIndex(targetKey, includeBeforeClear: includesEarlierItems)
            },
            reload: { targetKey in
                await model.reload(targetKey, shouldApply: { !Task.isCancelled && shownKey == targetKey })
            },
            currentHistory: { store.history },
            apply: { result in
                guard shownKey == result.key else { return }
                userInputIndex = (result.key, result.index)
            }
        )
    }

    /// An Agent's chat reads its permission mode changes when it opens and when its mode changes, nothing else: not on a
    /// timer, a refresh, the page shown again or the app back in front (one request; the energy lane counts them). A
    /// restart into Full access queued or called off (`bypassPending`) counts as a change of mode: the mode stays the
    /// same, and its line would only show on reopening (#11410). After a change of mode it looks once more 2 s later: the
    /// manager records the change as the node answers, which can be a moment after the row says the new mode. Off the
    /// main actor; a failure (an older hub, offline) keeps what there was and asks again next time. Persona's own
    /// conversations have none.
    func loadModeChanges() async {
        guard style == .dev, let api = model.api(shownKey.group) else { return }
        let key = shownKey, read = "\(key)|\(session?.permissionMode ?? "")|\(session?.bypassPending == true)"
        guard modeChangesRead != read else { return }
        let modeChanged = modeChangesRead?.hasPrefix("\(key)|") == true
        for wait in modeChanged ? [0, 2] : [0] {
            if wait > 0 { try? await Task.sleep(for: .seconds(wait)) }
            guard !Task.isCancelled, let changes = try? await api.modeChanges(key), !Task.isCancelled, shownKey == key else { continue }
            modeChangesRead = read
            // none (most chats), or the same again: nothing to draw again
            if changes.isEmpty && modeChanges?.key != key { continue }
            if modeChanges?.key == key && modeChanges?.changes == changes { continue }
            modeChanges = (key, changes)
        }
    }

    /// The agent's "while you were away" recap shown open, while it is the newest thing in the chat and has not been
    /// closed (a tap, or starting to type). It is the chat's last line, in the flow with the agent's words (#1360: above
    /// the composer it covered the end of the reply): `recapInFlow`; closed, it is the one-line marker again.
    var pendingRecap: Item? {
        guard style == .dev, case .row(.recap(let i))? = model.chat(key).blocks.last else { return nil }
        return closedRecap == i.id ? nil : i
    }

    var closedRecap: String? {
        (try? JSONDecoder().decode([String: String].self, from: closedRecapsData))?[key.machineID + "/" + key.sessionID]
    }

    /// The open recap's line: the earlier recaps folded with it as their chip, then the newest in full.
    func recapInFlow(_ open: ChatLines.OpenRecap) -> some View {
        VStack(alignment: .leading, spacing: Theme.Space.s) {
            if !open.earlier.isEmpty { RecapCard(items: open.earlier) }
            RecapStrip(item: open.newest) { dismissRecap(open.newest, line: open.line) }
        }
        .transition(.opacity)
        .chatPinned("recap-" + open.line)
    }

    /// Closes the open recap; tapped (`line`: its line), the line stays where it is in the chat, the marker it folds to
    /// in its place (#3757).
    func dismissRecap(_ recap: Item, line: String? = nil) {
        var all = (try? JSONDecoder().decode([String: String].self, from: closedRecapsData)) ?? [:]
        all[key.machineID + "/" + key.sessionID] = recap.id
        if all.count > 300 { all = Dictionary(uniqueKeysWithValues: all.suffix(200).map { ($0.key, $0.value) }) }
        let close = { closedRecapsData = (try? JSONEncoder().encode(all)) ?? Data() }
        if let line { toggleInPlace(pin, "recap-" + line, animation: Theme.Motion.standard, closing: true, close) } else { withAnimation(Theme.Motion.standard, close) }
    }

    /// The list's rows, newest first: apart from `chatScroll`, which as one expression Swift 6.2 could not type-check in time.
    func chatRows(store: ChatStore, lines: [ChatLine], pending: [PendingMessage],
                          questionLayout: ChatQuestionReadLayout?) -> some View {
        let rows = store.rows
        let newestID = lines.last?.id
        return LazyVStack(alignment: .leading, spacing: layout.rowSpacing) {
            // Newest first (the list is drawn upside down): the end sentinel, live text, unsent messages, lines (a failed
            // message among them, before the first line written after it).
            // It takes no room: past it come only the rows' spacing and the list's room at its end (`endRoom`).
            Color.clear
                .frame(height: Theme.Size.line)
                .padding(.bottom, -Theme.Size.line)
                .onGeometryChange(for: CGFloat.self, of: { $0.frame(in: .named(ChatPin.space)).minY }) { y in startPlaced(at: y) }
                .id(Self.bottomID)
            if !editBranches.viewingHistory, let tail = branchProjection.tailDisclosure, let firstBranch = store.tailBranches.first {
                RewoundTailRow(count: tail.count) {
                    invalidateScrollWork()
                    editBranches.openTailBranch(firstBranch, key: shownKey, model: model)
                }
                .flippedBack()
                .id("rewound-tail-disclosure")
            }
            if !editBranches.viewingHistory, viewing == nil, !backgroundActivity, pending.isEmpty {
                RewindStuckTurn(key: key, menu: menu)
            }
            // A voice call's captions, the thread's last rows while it is bound here (docs/assistant/voice.md 6.2): they read the
            // call themselves; the page only asks whether one is bound.
            if viewing == nil, !editBranches.viewingHistory, let voice = model.voice, voice.isBound(to: key) {
                voice.threadTail(key: key, held: frozen != nil)
                    .flippedBack()
                    .id("voice-tail")
            }
            if let err = store.error, !store.shouldShowItemsLoadError {
                Label(err, systemImage: Theme.Icon.error).font(Theme.Font.label).foregroundStyle(Theme.danger).flippedBack()
            }
            // Sent from here, not in the transcript yet (ones Claude queued show in the queue strip instead). One that
            // failed with messages sent after it sits before the first of them, among the lines below (#6023). While
            // history is read (`Frozen`) each stays where it was drawn when the freeze began: nothing moves under the
            // reader then (#1243). Live, pending, undelivered, and saved rows share one flat `ForEach` and String IDs.
            // A reply can replace live text with several saved parts while the sentinel and the rest of the stack
            // keep their identities. An unsent bubble can enter the same stack above a long reply (#22618).
            let activePending = editBranches.viewingHistory ? [] : pending
            let placed = frozen.map { f in
                ChatLines.placeFrozen(lines, activePending.filter { f.pending.contains(ChatLines.frozenKey($0)) }, at: f.failedAt)
            }
                ?? ChatLines.placeFailed(lines, activePending, writtenAt: store.writtenAt)
            let kept = editBranches.viewingHistory ? [] : keptUndelivered
            let placedUndelivered = frozen.map { f in
                ChatLines.placeFrozenUndelivered(lines, kept, at: f.undeliveredAt)
            }
                ?? ChatLines.placeUndelivered(lines, kept, writtenAt: store.writtenAt)
            let stackRows = ChatLines.stackRows(lines: lines, placed: placed, undelivered: placedUndelivered,
                                               leading: transientRows(lines: lines, pending: pending), liveBefore: scratch.liveReplyBefore)
            let beforeNewestID = ChatLines.rowBeforeNewestID(in: stackRows, newestLineID: newestID)
            let _ = {
                scratch.stackRows = stackRows
                scratch.beforeNewestID = beforeNewestID
            }()
            // Every message, timer line, tool count and answer is its own lazy row (a running turn can hold
            // hundreds of steps; one stack of them froze the page).
            let openRecap = ChatLines.openRecap(lines, pending: viewing == nil ? pendingRecap : nil)
            let lastLineID = ChatLines.lastOfChat(lines)?.id
            ForEach(stackRows) { row in
                stackRowView(row, openRecap: openRecap, newestID: newestID, beforeNewestID: beforeNewestID,
                             lastLineID: lastLineID, questionLayout: questionLayout)
            }
            // The first message of a conversation, not in the transcript yet: its day over it, as the new-conversation
            // page drew it (`FirstMessagePending`) and the transcript's lines will (#1911).
            if style == .assistant, lines.isEmpty, !pending.isEmpty { DayLine(date: .now).flippedBack() }
            switch ChatLines.placeholder(lines: lines, hasTranscript: !backgroundActivity && (!rows.isEmpty || !store.tailBranches.isEmpty || editBranches.viewingHistory),
                                         hasPending: !kept.isEmpty || !pending.isEmpty || !store.pending.isEmpty || !store.arriving.isEmpty,
                                         hasLiveText: hasLiveTail,
                                         loadedOnce: store.blocksWindow.loadedOnce || store.blocksWindow.anchored, historyNotFound: store.historyNotFound) {
            case .loading:
                ChatSkeleton().flippedBack().accessibilityIdentifier("chat-loading-placeholder")
            case .empty:
                if backgroundActivity {
                    EmptyStateView(symbol: Theme.Icon.recent, title: String(localized: "No background activity"),
                                   message: String(localized: "Completed quiet rounds stay here for you to inspect."))
                        .flippedBack().accessibilityIdentifier("background-activity-empty")
                } else if model.session(key)?.isStopped == true, !canAutoResumeStopped() { // read-only (#4754): nothing to start from here
                    EmptyStateView(symbol: Theme.Icon.conversation, title: String(localized: "No messages"),
                                   message: String(localized: "This Agent stopped before it left any messages."))
                        .flippedBack().accessibilityIdentifier("chat-empty-placeholder")
                } else if model.session(key)?.awaitingFirstMessage == true {
                    // A Codex opened with no first message (docs/integrations/codex.md「Standalone TUI takeover」):
                    // it waits for one, sent from here or typed in its terminal. Said once, here, as the web's note.
                    let computer = model.machine(key.machineRef)?.title ?? key.machineID
                    EmptyStateView(symbol: Theme.Icon.conversation, title: String(localized: "No messages yet"),
                                   message: String(localized: "Codex is open on \(computer). Send its first message below, or type it in its terminal."))
                        .flippedBack().accessibilityIdentifier("chat.codexWaiting")
                } else {
                    EmptyStateView(symbol: Theme.Icon.conversation, title: String(localized: "No messages yet"), message: String(localized: "Send a message to get started."))
                        .flippedBack().accessibilityIdentifier("chat-empty-placeholder")
                }
            case .historyNotFound:
                ItemsLoadErrorHintView(
                    canCompose: canComposeHistoryNotFound,
                    retrying: store.retryingItems,
                    onRetry: { model.retryLoadItems(shownKey) }
                )
                .flippedBack()
            case .none: EmptyView()
            }
            #if canImport(PersonaAgentSwitch)
            let nextEngineWindow = scratch.nextEngineWindow
            let hasLoadingEarlierLeg = nextEngineWindow != nil
                && nextEngineWindow?.session.sessionID.rawValue != shownKey.sessionID
                && !engineHistory.isFailed(nextEngineWindow!.session.sessionID.rawValue)
            let earlierLegTaskKey = nextEngineWindow.map { "\($0.index):\($0.session.sessionID.rawValue):\(engineHistory.version)" } ?? ""
            #else
            let hasLoadingEarlierLeg = false
            let earlierLegTaskKey = ""
            #endif
            if store.hasMore || hasLoadingEarlierLeg || (store.showingEarlierHistory && store.earlierBefore != nil) {
                // Reaching the far (oldest) end loads the page before it — only once the user has dragged the list.
                ProgressView()
                    .controlSize(.small)
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, Theme.Space.sm)
                    .task(id: "\(rows.first?.id ?? "")|\(store.earlierBefore ?? 0)|\(earlierLegTaskKey)|\(userScrolled)") {
                        guard userScrolled else { return }
                        if store.hasMore {
                            guard scratch.olderPaging.begin(hasMore: store.hasMore, loading: store.isLoadingOlder) else { return }
                            defer { scratch.olderPaging.finish() }
                            await model.loadOlder(shownKey, turns: Self.olderPageTurns(for: lines))
                        } else if store.showingEarlierHistory && store.earlierBefore != nil {
                            await model.loadOlder(shownKey, turns: Self.olderPageTurns(for: lines))
                        } else {
                            #if canImport(PersonaAgentSwitch)
                            if let next = scratch.nextEngineWindow,
                               next.session.sessionID.rawValue != shownKey.sessionID,
                               !engineHistory.isFailed(next.session.sessionID.rawValue) {
                                await engineHistory.loadNext(window: next, machineRef: shownKey.machineRef, api: model.api(shownKey.group))
                            }
                            #endif
                        }
                    }
            }
            #if os(iOS)
            earlierHistoryFooter
            #endif
        }
        .scrollTargetLayout()
        .coordinateSpace(.named(ChatPin.space))
        .background { ChatPin.Finder(pin: pin) }
    }

    var assistantRetryLabel: String? {
        !backgroundActivity && isAssistantConversation ? model.liveRetry(shownKey)?.attemptText : nil
    }

    var canComposeHistoryNotFound: Bool {
        let currentSession = session
        let offlineManager: Bool
        if let s = currentSession {
            offlineManager = model.offlineManager(of: s) != nil
        } else {
            offlineManager = model.assistantItemManagers[key]
                .flatMap { model.managerRosters[key.group]?.offlineManager(of: $0) } != nil
        }
        let offlineCannotHold = currentSession.map { model.offlineAgent($0)?.canHold == false } ?? false
        let healthWritable = model.link(key.group)?.loadsHealth == true
        return ItemsLoadErrorHintView.canCompose(
            backgroundActivity: backgroundActivity,
            viewingSubagent: viewedAgent != nil,
            viewingHistory: editBranches.viewingHistory,
            session: currentSession,
            canAutoResumeStopped: canAutoResumeStopped(),
            offlineManager: offlineManager,
            offlineCannotHold: offlineCannotHold,
            healthWritable: healthWritable
        )
    }

    func transientRows(lines: [ChatLine], pending: [PendingMessage]) -> [ChatStackRow] {
        guard !editBranches.viewingHistory else { return [] }
        var rows: [ChatStackRow] = []
        let retry = frozen == nil ? assistantRetryLabel : nil
        if hasLiveTail, retry == nil || !showsMinimalReplyProgress,
           !ChatLines.hidesLiveSupervision(lines, open: openSupervision, openAll: Self.debugOpenSupervision) {
            rows.append(.live)
        }
        if let retry {
            if let row = ChatStackRow.standaloneRetry(retry, lines: lines) { rows.append(row) }
            return rows
        }
        // Before the turn is running, keep feedback in the same list as the work line that will replace it.
        if frozen == nil {
            if let phase = sendPhase, phase == .sending || liveTurnID == nil || hidesWorkStepsInLayout {
                rows.append(.sendFeedback(phase))
            } else if startingTurn(pending) {
                rows.append(.startingTurn)
            }
        }
        return rows
    }

    /// One direct row inside the flipped transcript `LazyVStack`. Split out of `chatRows` to keep `chatRows` small
    /// for Swift type-checking and Debug stack depth (`MainPagesStackTests`).
    @ViewBuilder func stackRowView(
        _ row: ChatStackRow,
        openRecap: ChatLines.OpenRecap?,
        newestID: String?,
        beforeNewestID: String?,
        lastLineID: String?,
        questionLayout: ChatQuestionReadLayout?
    ) -> some View {
        switch row {
        case .live:
            if showsMinimalReplyProgress {
                TypingIndicator(text: String(localized: "Working…"), compact: true)
                    .accessibilityIdentifier("assistant-reply-progress")
                    .flippedBack()
            } else {
                ChatLiveText(store: store, held: frozen?.text, hidesBotmuxSentinel: isBotmuxSession && botmuxMode == .decoded)
            }
        case .retry(let label):
            TypingIndicator(text: label, compact: minimalReplies)
                .minimumScaleFactor(0.5)
                .flippedBack()
        case .sendFeedback(let phase):
            TypingIndicator(text: phase.label)
                .flippedBack()
                #if DEBUG
                .onAppear { store.traceSendFeedback(phase) }
                .onChange(of: phase) { _, phase in store.traceSendFeedback(phase) }
                #endif
        case .startingTurn:
            TypingIndicator(text: String(localized: "\(style == .assistant ? model.assistantShownName : (session?.agentLabel ?? "Claude")) is getting ready…"))
                .flippedBack()
        case .pending(let msg):
            pendingBubble(msg)
                #if os(iOS)
                .allowsHitTesting(!pick.on) // not sent yet: never picked, and quiet while selecting
                #endif
                .background {
                    if row.id == beforeNewestID {
                        rowSpanProbe(id: row.id, onSpan: beforeNewestPlaced)
                    }
                }
        case .undelivered(let m):
            undeliveredBubble(m)
                #if os(iOS)
                .allowsHitTesting(!pick.on) // not sent yet: never picked, and quiet while selecting
                #endif
                .background {
                    if row.id == beforeNewestID {
                        rowSpanProbe(id: row.id, onSpan: beforeNewestPlaced)
                    }
                }
        case .line(let line):
            Group {
                if let openRecap, openRecap.line == line.id {
                    recapInFlow(openRecap)
                } else if let slice = line.processSlice, let owner = line.processParentID {
                    lineView(line, lastLineID: lastLineID)
                        .padding(.leading, WorkCardSlice.contentLeading(typeSize))
                        .padding(.trailing, WorkCardSlice.inset)
                        .workStepSlice(slice)
                        .unfolding(stepUnfolding(owner))
                } else {
                    lineView(line, lastLineID: lastLineID)
                }
            }
                .transformEnvironment(\.openFold) { open in
                    guard let parent = line.backgroundFoldParentID else { return }
                    open = { [model, shownKey] inner in
                        if !(await model.expandBackgroundInnerFold(shownKey, parentID: parent, fold: inner)) {
                            throw CancellationError()
                        }
                    }
                }
                #if os(iOS)
                .pickable(Self.pickBar(line), mark: Self.pickMark(line), pick: pick, selecting: pick.on, refused: pickRefused)
                #endif
                .background { if let flash = quoteFlash, flash.line == line.id { QuoteFlash(hold: flash.hold).id(flash.id) } }
                .flippedBack()
                .debugLineY(line.id, scratch)
                #if DEBUG
                .background {
                    if let fixture = streamScrollFixture { ScrollTrace.RowProbe(handoff: fixture.handoff, id: line.id) }
                }
                #endif
                // In the list's content, which scrolling does not change: reported only on the newest line when laid out.
                .background {
                    if line.id == newestID {
                        rowSpanProbe(id: line.id, onSpan: newestPlaced)
                    }
                }
                #if os(iOS)
                .background {
                    if let questionLayout, let part = line.questionReadPart {
                        ChatQuestionReadBounds(layout: questionLayout, id: line.id, part: part)
                    }
                }
                #endif
                .landingFrame(line.id == landing, scratch)
                .zIndex(menu.selected != nil && line.holds(menu.selected) ? 1 : 0)
        }
    }

    /// Zero-draw content-space span observer placed in a row's `.background` so only boundary rows (`newestID` and
    /// `beforeNewestID`) observe layout geometry without altering the row's structural identity.
    func rowSpanProbe(id: String, onSpan: @escaping (ChatRowSpan) -> Void) -> some View {
        Color.clear
            .onGeometryChange(for: ChatRowSpan.self, of: { g in
                let f = g.frame(in: .named(ChatPin.space))
                return ChatRowSpan(id: id, minY: f.minY, maxY: f.maxY)
            }) { span in
                onSpan(span)
            }
    }

    /// A message sent from here, not in the transcript yet: its bubble with Retry / Discard when it failed.
    func pendingBubble(_ msg: PendingMessage) -> some View {
        PendingBubble(
            msg: msg,
            sendPhase: PendingBubble.scopedSendPhase(for: msg.id, feedbackID: store.sendFeedback?.id, phase: sendPhase),
            animatesTransition: false,
            retry: { model.retry(key, msg) },
            discard: { model.discard(key, msg) }
        )
            .chatMark("chat.outbox.\(msg.state).\(msg.id.uuidString)")
            .flippedBack()
    }

    /// A message kept by the hub after it could not be delivered yet, shown across devices.
    func undeliveredBubble(_ m: UndeliveredMessage) -> some View {
        let target = m.heldForComputer ? model.heldTarget(key, m.id, row: session) : nil
        let offer = HeldRetryOffer(target, m)
        return UndeliveredBubble(
            message: m,
            canManage: !m.heldForComputer || target != nil,
            retryDisabled: model.heldRetryDisabled(offer),
            stoppingBackground: m.isBackgroundBlocked && model.isStoppingBackgroundUndelivered(key),
            animatesTransition: false,
            retry: { Task { await model.retryUndelivered(key, m.id, shown: offer) } },
            discard: { Task { await model.deleteUndelivered(key, m.id, target: target) } },
            stopBackgroundAndSend: m.isBackgroundBlocked ? { Task { await model.stopBackgroundTasksAndSend(key, m.id) } } : nil
        )
            .chatMark("chat.undelivered.\(m.state).\(m.id)")
            .flippedBack()
    }

    @inline(never) func resolveScrollLines() -> [ChatLine] {
        _ = linesHydration.round // the rest of a chat opened with its newest blocks (`ChatTailFirst`)
        let lines = VisibleScenePolicy.permits(scenePhase) && scratch.presentationActive ? currentLines() : scratch.lines
        scratch.showsTail = scratch.tailWindow != nil
        return lines
    }

    @inline(never) func chatScroll() -> AnyView {
        let lines = resolveScrollLines()
        return buildChatScroll(lines: lines)
    }

    @inline(never) func buildChatScroll(lines: [ChatLine]) -> AnyView {
        let store = store
        let pending = shownPending
        #if os(iOS)
        let questionLayout = scratch.questionReadLayout(for: shownKey, build: listBuild)
        let drawnThreshold = Double.ulpOfOne
        #else
        let questionLayout: ChatQuestionReadLayout? = nil
        let drawnThreshold = 0.01
        #endif
        // Two statements: as one expression Swift 6.2 could not type-check it in time.
        let list = ScrollView {
            chatRows(store: store, lines: lines, pending: pending, questionLayout: questionLayout)
                .environment(\.markdownUnboundedProse, usesUnboundedMarkdownProse)
                .frame(maxWidth: readingMeasure, alignment: .leading)
                .frame(maxWidth: .infinity)
                // A long code block's title bar stays under the header while the block scrolls (#25186).
                .environment(\.codeBarTop, codeBarTop)
                .environment(chrome)
        }
        .id(listBuild) // built again after a fold that left it drawing nothing (`listBuild`)
        // Side margins as scroll content margins, not padding: jumping to a row aligns its leading edge with the
        // margin instead of the screen edge (padding shifted the page 16pt sideways after landing on a row).
        .contentMargins(.horizontal, layout.reading ? Theme.PhoneChats.inset : Theme.Space.m, for: .scrollContent)
        .onScrollTargetVisibilityChange(idType: String.self) { ids in
            guard scratch.presentationActive else { return }
            scratch.visibleLines = ids
            // Avoid inserting/removing PlanPill in the footer mid-drag, which shifts the inverted ScrollView under
            // the user's finger; `handleScrollPhaseChange` syncs once scrolling returns to `.idle`.
            if !scratch.userDragging { syncPlanLineShown() }
        }
        // Any part of a row on screen: `visibleLines` counts a row once half of it is, and a line taller than two
        // screens never is. None at all after a landing is a blank page (`mendBlankLanding`).
        .onScrollTargetVisibilityChange(idType: String.self, threshold: drawnThreshold) { ids in
            guard scratch.presentationActive else { return }
            scratch.drawnLines = ids
            if !ids.isEmpty { // #40918
                SDKOperations.chatDrawn(shownKey, lines: scratch.tailWindow?.estimatedLines(drawnLines: lines.count) ?? lines.count,
                                        streaming: liveShown)
                hydrateTail() // the newest blocks are on screen: now the rest of the chat
            }
            // The oldest dozen lines start loading the page before them: by the time you reach the top it is usually
            // there (pages with screenshots run to megabytes and take seconds). Here, not an `onAppear` on every row:
            // each row the lazy list made while scrolling then ran an action and an update of the page for nothing.
            let oldestWindow = lines.prefix(12)
            if oldestWindow.contains(where: { ids.contains($0.id) }) {
                prefetchOlder()
            } else if !oldestWindow.isEmpty {
                scratch.olderPaging.oldestEdgeCleared()
            }
            mendMissingRowSoon()
            #if os(iOS)
            scratch.observeQuestionReads(questionLayout)
            #endif
        }
        .flippedBack() // the scroll view itself upside down; every row above is flipped back
        .coordinateSpace(.named(CodeBarTop.list)) // the list's frame, margins and all: where a pinned code bar's line starts
        let viewport = ChatRegion(name: "ChatScrollViewport.body") {
            scrollViewport(list, questionLayout: questionLayout)
        }
        return observeChatScroll(viewport, lines: lines, store: store)
    }

    private func scrollViewport(_ list: some View, questionLayout: ChatQuestionReadLayout?) -> some View {
        let collapsed = compactFloatingLayoutCollapsed
        let under: CGFloat = collapsed ? 0 : underFooter
        #if os(iOS)
        let bottomContentMargin = collapsed
            ? CompactFloatingChromeMetrics.bottomScrollClearance(safeBottom: paneSafeBottom)
            : under
        #else
        let bottomContentMargin = under
        #endif
        return list
        // Safe areas would land on the wrong ends of a flipped scroll view: ignore them and add the room ourselves.
        // (Content top = the composer side on screen, content bottom = the navigation side.) The newest end has the
        // room that says the conversation ends there (`endRoom`); it scrolls with the rows, so a little way up they still
        // go right down to the footer.
        // The header floats over the list (Agents): the oldest end leaves its full height free, so nothing hides
        // under it; the list's own frame never changes as it folds, so folding never moves the messages.
        // Where the list runs on behind the footer (`underFooter`) its newest end has that much more room: every message
        // rests where it would on a list ending at the footer, and the offset past the inset (`newestGap`) is the same.
        .contentMargins(.top, Self.endRoom + bottomContentMargin, for: .scrollContent)
        .contentMargins(.bottom, headerRoom + Theme.Space.xs, for: .scrollContent)
        .scrollIndicators(.hidden)
        // iOS 26's soft edge blur works out its region on the unflipped view and fogged the whole list.
        .scrollEdgeEffectHiddenWhenSupported(true, for: .all)
        .scrollPosition($position)
        .transaction { transaction in
            if !scratch.presentationActive { transaction.disablesAnimations = true }
            // The flipped list already has an exact edge to follow. Keeping a replaced row by its estimated
            // height lets SwiftUI offset that edge when a live reply becomes several measured transcript rows.
            // A short user glance near the newest end has no `.top` edge, but needs the same protection while
            // work rows and their background-built replacements update.
            if ChatListRebuildRestore.disablesContentOffsetAdjustment(
                follows: follow.follows,
                nearNewest: follow.near,
                edgeIsNewest: position.edge == .top,
                userPositioned: position.isPositionedByUser,
                holding: pin.holding,
                jumping: jumpRun.running
            ) {
                transaction.scrollContentOffsetAdjustmentBehavior = .disabled
            }
        }
        // The part over the footer: what the page shows of the list, as the follow, the landings and the navigator take it.
        // Measured in `MessageMenu.area` (local to this chat page) and quantized to whole points so horizontal shell/drawer
        // slides never fire `onGeometryChange` (#48751).
        .onGeometryChange(for: ListFrame.self, of: { g in
            #if DEBUG || PERF_SIGNPOST
            ChatBaseline.count("transcriptMeasurement")
            #endif
            let raw = g.frame(in: .named(MessageMenu.area))
            let minY = raw.minY.rounded()
            let edge = raw.maxY.rounded()
            let shownHeight = max(0, (edge - minY) - under).rounded()
            let f = CGRect(x: raw.minX.rounded(), y: minY, width: raw.width.rounded(), height: shownHeight)
            return ListFrame(shown: f, edge: edge)
        }) { frame in
            let rect = frame.shown
            let old = scratch.listFrame, oldEdge = scratch.listEdge
            // SwiftUI may deliver this frame before the scene becomes active and keep it on activation.
            scratch.listFrame = rect
            scratch.listEdge = frame.edge
            pin.listFrame = CGRect(x: rect.minX, y: rect.minY, width: rect.width, height: max(0, frame.edge - rect.minY))
            guard scratch.presentationActive else { return }
            pin.riseTop = riseTop
            // Drawn upside down from its bottom edge, the list moves everything on it when that edge moves: what sits
            // under it came or went (the queue strip taken as the next turn started moved the rows the user had open
            // 60 pt down, #3005). The pin puts a held row back. Only that edge: its top edge moving moves nothing on
            // it, and going by the list's height the pin moved a work line's header 40 pt by itself (`UnfoldTests`).
            // The list's own edge, not the foot of the part over the footer: under a floating composer the footer's
            // height changing moves that foot and not the list (#28118). The list's edge went 40 pt down and back in
            // two passes as the footer changed, the room under the footer changed with the second, and only the first
            // reached the pin: the tapped row moved 40 pt, and a work line opened at the newest end rose past the bar.
            // Not for the keyboard: the newest stays above it, as it always has.
            if old.height > 0, !KeyboardState.shared.isUp { pin.resized(by: frame.edge - oldEdge) }
            #if os(iOS)
            if let questionLayout { scratch.observeQuestionReads(questionLayout) }
            #endif
        }
        .scrollDismissesKeyboard(.interactively)
        .contentShape(.rect)
        .simultaneousGesture(TapGesture().onEnded { menu.dismiss(); Keyboard.dismiss() })
        // Only the user's own scrolling closes the bar; content streaming in also moves the offset (.animating).
        .onScrollGeometryChange(for: ListScroll.self, of: {
            ListScroll(offset: $0.contentOffset.y, height: $0.containerSize.height - under, x: $0.contentOffset.x,
                       top: $0.contentInsets.top, content: $0.contentSize.height,
                       shown: $0.containerSize.height + $0.contentInsets.top + $0.contentInsets.bottom - under,
                       farthest: $0.contentSize.height - $0.containerSize.height - $0.contentInsets.top)
        }) { old, new in
            guard scratch.presentationActive else { return }
            #if os(iOS)
            if let questionLayout { scratch.observeQuestionReads(questionLayout) }
            #endif
            scratch.offsetX = new.x
            #if DEBUG
            scratch.scrollY = new.offset
            scratch.contentHeight = new.content
            #endif
            // A work line folded with hundreds of points of it open, and what is left fits on one screen: the scroll view
            // put its offset back inside the shorter content (from far up to the newest end) and the upside-down lazy
            // list drew nothing there, ever: the content area blank, nothing to drag, no new line arriving in a held-back
            // chat to lay it out again, until the app was killed (#686). It is built again; all of it fits, so nothing
            // of where it was is lost. Nothing above to read any more either: it follows again.
            // Fits on one screen by what the page shows of the list (`shown`): `height` leaves out the content insets
            // (80 pt at each end in Persona's chat, 2026-12-09), and a work line folded to about 600 pt there, shorter
            // than the screen and longer than `height`, was left blank now and then (ScrollToBottomTests' testC).
            // The content goes in two steps, up to a second apart (3400, 1300, 600 pt): after the first, the list already
            // rested past the end of what was left, blank and with ↓ up for that second. Left past its end after folding
            // a line it held anchored (opened at the newest end, and going back there now), it is built again then too.
            // Not after a fold where the user reads: at the oldest end the list rests past it for a moment too, and the
            // scroll view puts it back, the tapped row under the finger (`KeepTappedRowTests`); built again, it went to
            // the newest end.
            if new.content < old.content, Date.now.timeIntervalSince(scratch.foldedAt) < 1.5, !scratch.userDragging,
               new.content <= new.shown && old.content > old.shown
                || scratch.foldedAnchored && new.offset > new.farthest + 0.5 {
                listBuild += 1
                setFollow { $0.follow() }
                // Built again, the list goes to its newest end, and SwiftUI did not always report that last move: the
                // page kept the offset from before (49 pt short) and took the chat for one not at its newest. Read from
                // the list.
                let generation = jumpRun.generation
                Task { @MainActor in
                    for _ in 0..<12 where (pin.measuredNewestGap ?? .infinity) > 0.5 {
                        try? await Task.sleep(for: .milliseconds(50))
                    }
                    if generation == jumpRun.generation { reconcileNewestGeometry() }
                }
            }
            scratch.atNewest = new.offset <= -new.top + 0.5
            scratch.newestGap = new.offset + new.top
            setFollow { $0.scrolled(gap: scratch.newestGap) }
            handleAssistantDockScroll(heightChanged: abs(old.height - new.height) >= 0.5, userDragging: scratch.userDragging)
            chrome.offset = new.offset
            // A height change (keyboard) moves the offset too: that is not the user scrolling.
            if old.height != new.height { return }
            scrolled(by: new.offset - old.offset)
        }
        .onScrollPhaseChange { old, phase in
            if scratch.presentationActive || phase == .idle { handleScrollPhaseChange(from: old, to: phase) }
        }
    }

    @inline(never) private func observeChatScroll(_ list: some View, lines: [ChatLine], store: ChatStore) -> AnyView {
        // In parts: as one expression Xcode 26.0 could not type-check it in time (#2571), and Xcode 26.3 not even in two (#2963).
        let base = list
        .environment(menu)
        .environment(\.chatPin, pin)
        #if os(iOS)
        .environment(\.messagePlacementHub, model.link(shownKey.group))
        .background {
            FullPageEnvironmentReader(page: fullPage)
            FullPageAnchor { [fullPage] in fullPage.setAnchor($0) }
        }
        #endif
        let hooked = base
        #if DEBUG
        .onAppear {
            if let fixture = streamScrollFixture { startHandoffTrace(fixture) }
        }
        .onDisappear { streamScrollFixture?.handoff.stop() }
        #endif
        // The sheets and the rest of the chain start from an erased list (#9709, `MainPagesStackTests`): as one type,
        // the list's chain with its scroll view and rows was about a hundred levels deep, and the chat pane's first
        // render built its runtime metadata on top of the page's getters, 515 KB deep in a Debug build.
        let presented = applyChatMessageMoreDialog(applyChatMessageSheets(hooked.stackSegment()))
        // Stage the onChange/task modifier tail as its own expression. Written as a dot-continuation of
        // `return presented` it was one ~18-level generic chain that Xcode 26.0 could not type-check in
        // reasonable time (ChatView.swift:3757 error, #21353; the same split as #2971). Runtime unchanged.
        let tailed = presented
        // New content while following: back to offset 0 (exact; nothing to estimate).
        .onChange(of: store.clearGeneration) { _, _ in
            invalidateScrollWork()
            if case .line = entry { entry = nil }
            userInputIndex = nil
            navigationJump = nil
            scrub = EdgeScrubState()
            scratch.olderPaging.reset()
            frozen = nil
            userScrolled = false
            quoteFlash = nil
            scratch.scrollGesture.reset()
            scratch.visibleLines.removeAll()
            visiblePlanCallID = nil
            #if os(iOS)
            directionLink = nil
            directionLinkRequest = nil
            earlierHistoryRequest = 0
            earlierFeedFailed = false
            #endif
            pin.release()
            setFollow { $0.follow() }
            position = ScrollPosition(idType: String.self)
            settleAtEnd()
        }
        .onChange(of: store.history) { old, _ in
            if old != nil { invalidateScrollWork() }
        }
        .onChange(of: store.showingEarlierHistory) { _, _ in
            invalidateScrollWork()
            userInputIndex = nil
            navigationJump = nil
            scrub = EdgeScrubState()
        }
        .onChange(of: store.resets) { _, _ in
            frozen = nil // the snapshot's items are gone
            editBranches.noteTranscriptChanged(history: store.history, tailID: store.items.last?.id)
        }
        .onChange(of: follow.holdsBack) { _, holds in
            ChatTrace.shared.note(shownKey, "\(holds ? "hold back" : "let go") mode=\(follow.mode) near=\(follow.near ? 1 : 0) touching=\(follow.touching ? 1 : 0)")
            if !holds {
                frozen = nil
            } else if let last = store.items.last {
                let current = currentLines()
                let failed = ChatLines.placeFailed(current, store.pending, writtenAt: store.writtenAt).before
                let undeliveredFailed = ChatLines.placeUndelivered(current, keptUndelivered, writtenAt: store.writtenAt).before
                frozen = Frozen(seq: last.seq, part: last.part, live: liveTurnID,
                                text: drawsLive && liveShown ? store.liveText : "",
                                minimalReplyProgress: showsMinimalReplyProgress,
                                pending: Set(store.pending.map(ChatLines.frozenKey)), failedAt: ChatLines.failedLines(failed),
                                undeliveredAt: ChatLines.failedUndeliveredLines(undeliveredFailed))
            }
        }
        // Split the long dot-continuation tail into staged expressions (#21353, same split as #2971): a single
        // `let tailed = presented` still leaves every following modifier in one initializer expression, and the
        // multi-statement onChange/task closures are re-checked with the whole chain during solver backtracking
        // (measured ~13.7s -> ~1.4s for chatScroll's body under Swift 6.4.3). Runtime and modifier order unchanged.
        let tailedB = tailed
        .onChange(of: store.rows.last?.id) { _, _ in contentArrived(foldChrome: false) }
        .onChange(of: lines.count, initial: true) { _, _ in landEntry(lines) }
        .onChange(of: store.backlogBuilt) { _, _ in landEntry(lines) }
        .onChange(of: liveTurnID) { _, _ in contentArrived(foldChrome: false) }
        .task(id: awaitDeadline) {
            guard let end = awaitDeadline, end > .now else { return }
            try? await Task.sleep(for: .seconds(end.timeIntervalSinceNow + 0.1))
            if !Task.isCancelled { awaitTick &+= 1 }
        }
        // Following the newest as it streams in folds the chrome too (once the user has taken the list).
        // Not while a tapped header is held in place (`ChatPin`): opening a work line loads its steps.
        .onChange(of: store.items.count) { _, _ in
            contentArrived(foldChrome: true)
            if !scratch.userDragging { syncPlanLineShown() }
            editBranches.noteTranscriptChanged(history: store.history, tailID: store.items.last?.id)
            Task { await editBranches.syncBranchOverlayIfNeeded(key: shownKey, store: store, model: model) }
        }
        let tailedC = tailedB
        .modifier(ChatStreamFollow(store: store, enabled: !minimalReplies) { contentArrived(foldChrome: true) })
        .background { model.voice?.tailFollower(key: key) { contentArrived(foldChrome: false) } } // a voice call's captions, likewise
        // Your own message brings you to the newest — only yours (one typed on the computer, or sent by another session,
        // used to pull you out of the history you were reading too), and only if you have not scrolled since sending it:
        // Claude can take it in seconds later, while you went back up to read (2026-10-30).
        .onChange(of: lastPromptID) { old, new in
            guard old != nil, let new, let item = store.items.last(where: { $0.id == new }), let text = item.text,
                  let i = scratch.sentHere.firstIndex(where: { PendingMessage.tied(item, to: $0.id) ?? PendingMessage.same(text, $0.text) })
            else { return }
            scratch.sentHere.remove(at: i)
            guard scratch.lastUserScroll < scratch.sentAt else { return }
            invalidateScrollWork()
            setFollow { $0.follow() }
            scrollToEnd()
        }
        .onChange(of: store.pending.count) { old, new in
            guard new > old else { return }
            scratch.sentHere = Array((scratch.sentHere + store.pending.map { (id: $0.id, text: $0.text) }).suffix(20))
            scratch.sentAt = .now
            invalidateScrollWork()
            setFollow { $0.follow() }
            scrollToEnd(animated: true)
        }
        // Parse what rows will show (Markdown, paths) in the background as messages load: scrolling then only lays out.
        .tabActiveTask(id: prewarmKey) { await prewarmRows() }
        return tailedC.stackSegment()
    }

    #if DEBUG
    /// Posted (Darwin notification) when a flick of the user's starts to glide, with `-probes YES`.
    static let glideNote = "dev.persona.test.chat-glide"

    func startHandoffTrace(_ fixture: StreamScrollFixture.Model) {
        fixture.handoff.start { [weak fixture] now in
            guard let fixture else { return false }
            let trace = fixture.handoff
            trace.list = pin.list
            guard fixture.phase == .streaming || fixture.phase == .finishing || fixture.phase == .finished else { return true }
            return traceHandoffFrame(fixture, now: now)
        }
    }

    func traceHandoffFrame(_ fixture: StreamScrollFixture.Model, now: CFTimeInterval) -> Bool {
        let trace = fixture.handoff
        let viewport = scratch.listFrame
        func visible(_ frame: CGRect?) -> Bool {
            guard let frame else { return false }
            return frame.intersection(viewport).height > 1
        }
        var parts = 0
        var finalReplyVisible = false
        var workLive = false
        var hasWork = false
        for line in scratch.lines {
            switch line.content {
            case .answerPart(let item, _, _, let count) where item.id == fixture.replyID:
                parts = count
                finalReplyVisible = finalReplyVisible || visible(trace.frame(line.id))
            case .row(.assistant(let item)) where item.id == fixture.replyID:
                finalReplyVisible = visible(trace.frame(line.id))
            case .work(let id, _, let live, _, _) where id == fixture.workID:
                hasWork = true
                workLive = live
            default: break
            }
        }
        let reading = follow.mode == .reading
        let liveVisible = visible(trace.liveFrame)
        // A reader may have frozen the projection before the turn started. Its saved transcript can finish the
        // work while the reading snapshot continues to render the same rows.
        let finishedWorkBehindAnchor = reading && fixture.scenario == .work
            && store.items.contains { $0.kind == .toolUse } && liveTurnID == nil
        let anchor = reading ? trace.anchor(in: viewport, locking: fixture.phase != .streaming) : (nil, false)
        let gap = pin.list.map { list in
            let offset = list.layer.presentation()?.bounds.minY ?? list.contentOffset.y
            let inset = list.adjustedContentInset.top
            let measured = list.contentOffset.y + inset
            let drawn = offset + inset
            return abs(drawn) > abs(measured) ? drawn : measured
        }
        let frame = ScrollTrace.HandoffFrame(
            newestGap: gap, following: follow.follows, reading: reading, replyVisible: liveVisible || finalReplyVisible,
            finalReplyVisible: finalReplyVisible, waitingForItem: store.liveDone && store.rows.last?.id != fixture.replyID,
            anchorY: anchor.0, anchorIsLive: anchor.1, startMends: scratch.startMends, splitParts: parts,
            workLive: workLive || (reading && fixture.scenario == .work && liveTurnID != nil),
            workFinished: (hasWork && liveTurnID == nil) || finishedWorkBehindAnchor
        )
        return trace.record(frame, now: now, measuring: fixture.phase != .streaming, finished: fixture.phase == .finished)
    }

    /// One `ScrollTrace` state line. Out of the modifier chain: inline, its interpolation helped the chain time out (#2963).
    static func traceLine(follow: ChatFollow, frozen: Frozen?, scratch: ChatScratch, store: ChatStore,
                                  position: ScrollPosition) -> String {
        let mode = "\(follow.mode)\(follow.anchored ? "+anchored" : "") near \(follow.near ? 1 : 0) touch \(follow.touching ? 1 : 0) drag \(scratch.userDragging ? 1 : 0)"
        let held = "frozen \(frozen == nil ? 0 : 1) ftext \(frozen?.text.count ?? -1)"
        let list = " list \(Int(scratch.listFrame.minY))-\(Int(scratch.listFrame.maxY)) ph \(scratch.phase)"
        return "\(mode) \(held) live \(store.liveText.count) items \(store.items.count) gap \(Int(scratch.newestGap)) jumps \(scratch.endJumps)"
            + list + " pos \(traced(position)) slips \(scratch.jumpSlips)"
    }

    /// What SwiftUI's stored position holds, for the trace: an edge, a point, a row's id, or nothing; `user` when the
    /// user's own scrolling put it there (#4788).
    static func traced(_ p: ScrollPosition) -> String {
        let at = if let e = p.edge { "edge:\(e)" } else if let pt = p.point { "pt:\(Int(pt.y))" }
            else if let id = p.viewID(type: String.self) { "id:\(id.suffix(12))" } else { "none" }
        return at + (p.isPositionedByUser ? "/user" : "")
    }
    #endif


    /// The flipped list's offset grows toward older messages. Like Safari's toolbar, the chrome follows the finger:
    /// reading on (toward the newest) folds it as far as the finger goes, going back into the history unfolds it.
    /// Idle time before the open chrome folds itself.
    #if DEBUG
    /// `-openSendMessage` went out this launch.
    static var debugSent = false
    #endif

    static var chromeIdleSeconds: TimeInterval {
        #if DEBUG
        // `-holdChromeOpen YES`: the header never folds by itself (UI tests that tap in it).
        if UserDefaults.standard.bool(forKey: "holdChromeOpen") { return .infinity }
        #endif
        return 3
    }

    /// Something is up over the page (a sheet from the header — the space's tabs —, its ⋯ menu): the header waits. Folded,
    /// it leaves the view tree (`ChromeHeader`), and what it presented would go with it.
    static var somethingPresented: Bool {
        UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.flatMap(\.windows)
            .contains { $0.isKeyWindow && $0.rootViewController?.presentedViewController != nil }
    }

    static func scrollPhase(_ phase: ScrollPhase) -> ChatScrollGesture.Phase {
        if phase == .tracking { return .tracking }
        if phase == .interacting { return .interacting }
        if phase == .decelerating { return .decelerating }
        if phase == .animating { return .animating }
        return .idle
    }

    @inline(never) func handleScrollPhaseChange(from old: ScrollPhase, to phase: ScrollPhase) {
        // The user's own scrolling: a drag, and the glide after a flick. Deceleration alone is not proof — landing
        // on the entry line produced it with no finger down and folded the chrome on open.
        if phase != .idle { scratch.lastActivity = .now }
        SDKOperations.chatScroll(dragging: phase == .interacting, idle: phase == .idle, lines: scratch.lines.count,
                                 streaming: liveShown) // the person's drag, to its end (#40918)
        #if DEBUG
        scratch.phase = "\(old)>\(phase)"
        #endif
        let step = scratch.scrollGesture.transition(from: Self.scrollPhase(old), to: Self.scrollPhase(phase))
        #if DEBUG
        // The user's flick glides on: UI tests that tap during the glide wait for this (`TouchScript`, #3027).
        if step.flick, old != .decelerating, ScreenProbe.enabled { notify_post(Self.glideNote) }
        #endif
        if phase == .idle {
            if step.outcome != .none {
                // Where the user's scrolling stopped decides (nothing if it was the app's). A stationary tap
                // (`.idle -> .tracking -> .idle`, the list never scrolled or glided) is no scrolling: deciding there
                // ended the hold on a row just opened (#3005). Catching a decelerating glide with a tap
                // (`.decelerating -> .tracking -> .idle`) did scroll and settles via `released()`.
                setFollow {
                    switch step.outcome {
                    case .tapped: $0.tapped()
                    case .released: $0.released()
                    case .none: break
                    }
                }
                if scratch.presentationActive {
                    settleChrome()
                    handleAssistantDockScroll(heightChanged: false, userDragging: false)
                    mendMisplacedStartSoon()
                    mendMissingRowSoon()
                }
            }
            if scratch.presentationActive { syncPlanLineShown() }
            #if os(iOS)
            floatingChrome.state.endDrag()
            #endif
        }
        // On this upside-down list (`flippedBack`) `.scrollDismissesKeyboard(.interactively)` never put the keyboard
        // away while scrolling (#1823). A real drag does it; a touch that may still be a tap (.tracking) does not, so
        // a field inside the list ("Other answer…") keeps the keyboard it opens.
        if phase == .interacting || (phase == .tracking && old == .decelerating) {
            invalidateScrollWork()
        }
        if phase == .interacting {
            #if os(iOS)
            if old != .interacting { floatingChrome.state.beginDrag() }
            #endif
            Keyboard.dismiss()
            // Clear any stale row ID left in SwiftUI's ScrollPosition (from a prior landing, quote jump, or earlier
            // drag) once the user begins dragging so subsequent content/layout changes cannot pull the list back to
            // that old row. Preserves edge-mode positions, active pin holds, and in-flight programmatic jumps.
            if !pin.holding, landing == nil, !jumpRun.running,
               position.viewID(type: String.self) != nil {
                position = ScrollPosition(idType: String.self)
            }
        }
        if phase == .tracking || phase == .interacting {
            scratch.lastUserScroll = .now
            menu.dismiss()
            entry = nil // the user scrolls on their own: no landing on the saved place after this
            userScrolled = true
            setFollow { $0.touched() } // nothing changes until the finger lets go
        }
        if phase == .interacting || step.flick {
            scratch.olderPaging.userDragged()
            if scratch.olderPaging.shouldPrefetchOnDrag(
                hasMore: store.hasMore,
                loading: store.isLoadingOlder,
                oldestLines: scratch.lines.prefix(12).map(\.id),
                drawnLines: scratch.drawnLines
            ) {
                prefetchOlder()
            }
        }
    }

    func syncPlanLineShown() {
        let visible = latestPlan.flatMap { plan in
            scratch.planRowIDs[plan.callID].flatMap { scratch.visibleLines.contains($0) ? plan.callID : nil }
        }
        if visiblePlanCallID != visible { visiblePlanCallID = visible }
    }

    @inline(never) func handleAssistantDockScroll(heightChanged: Bool, userDragging: Bool) {
        guard style == .assistant, !(model.voice?.isLive(on: key) ?? false) else { return }
        if let action = dock.evaluateScroll(gap: scratch.newestGap, userDragging: userDragging, heightChanged: heightChanged) {
            withAnimation(Theme.Motion.state) { dock.apply(action) }
        }
    }

    func scrolled(by delta: CGFloat) {
        #if os(iOS)
        handleCompactFloatingDrag(delta: delta)
        #endif
        guard style == .dev, pane == .chat, scratch.userDragging, delta != 0 else { return }
        scratch.lastActivity = .now
        let folded = min(max(chrome.collapse - delta, 0), chrome.maxCollapse)
        guard folded != chrome.collapse else { return }
        chrome.fold(to: folded)
        if folded > 0, overviewUI.showOverview { overviewUI.showOverview = false } // the sheet goes with the chrome
    }

    func appeared() {
            ChatTrace.shared.note(shownKey, "open items=\(store.items.count) covered=\(store.covered)")
            #if DEBUG
            let id = shownKey.machineID + "/" + shownKey.sessionID
            Self.appearances[id, default: 0] += 1
            appearCount = Self.appearances[id, default: 0]
            ShellTrace.shared.note("chat appeared \(style == .assistant ? "assistant" : "agents") #\(appearCount)")
            #endif
            bindMenu()
            #if os(iOS)
            takeAgentMenuDestination()
            #endif
            if !entered { // only on entry: coming back from a full-screen cover must not move what you were reading
                entered = true
                if takeMessageJump() {
                    // opened from a hub link to one of its messages (#2696): that message, not the newest
                } else if style == .dev, session?.state == .unread || takeLatestAnswer() || Self.debugAsUnread {
                    entry = .latestAnswer // finished, not seen (or opened from its notification): the latest answer from its start
                } else if let saved = savedReadPosition() {
                    #if DEBUG
                    scratch.restoredLine = saved
                    #endif
                    entry = .line(saved) // where you left off (Persona's conversations too, #1666)
                }
                settleAtEnd()
                #if DEBUG && os(iOS)
                if style == .assistant, Self.debugEdgeScrub > 0 { Task { await showEdgeScrub(Self.debugEdgeScrub) } }
                #endif
            }
            if style == .dev { model.rememberAgentVisit(key) }
            #if DEBUG
            if UserDefaults.standard.bool(forKey: "openTerminalPane") { openTerminal() }
            if UserDefaults.standard.bool(forKey: "openSpaceFromChat") { // chat → its space page
                UserDefaults.standard.set(false, forKey: "openSpaceFromChat")
                Task {
                    try? await Task.sleep(for: .seconds(5)) // the session list may not be in yet
                    if let space = session?.spaceKey { openSpace?(space) }
                }
            }
            if UserDefaults.standard.bool(forKey: "showScrollToOldest") { // testing: flick toward the oldest, log progress
                Task {
                    try? await Task.sleep(for: .seconds(8))
                    userScrolled = true // as if dragged: older pages only load after the user took the list
                    setFollow { $0.read() }
                    var log: [String] = []
                    var y: CGFloat = chrome.offset
                    for step in 0..<20 {
                        y += 4000
                        withAnimation(Theme.Motion.reveal.speed(Theme.Motion.revealTime / 1.5)) { scrollList(to: y) }
                        try? await Task.sleep(for: .seconds(2.5))
                        let s = model.chat(shownKey)
                        log.append("step \(step) offset=\(Int(chrome.offset)) target=\(Int(y)) items=\(s.items.count) rows=\(s.rows.count) first=\(s.items.first?.seq ?? 0) more=\(s.hasMore) loading=\(s.isLoadingOlder) follows=\(follow.follows) near=\(follow.near) ends=\(scratch.endJumps)")
                        y = max(y, chrome.offset)
                    }
                    if let dir = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first {
                        try? log.joined(separator: "\n").write(to: dir.appending(path: "oldest.txt"), atomically: true, encoding: .utf8)
                    }
                }
            }
            if UserDefaults.standard.bool(forKey: "showFoldProbe") { // folding keeps what you read in place: Documents/fold.txt
                Task { await foldProbe() }
            }
            if UnfoldTrace.enabled, UserDefaults.standard.bool(forKey: "showUnfoldLab") { // UNFOLD lines on the console
                Task { await unfoldLab() }
            }
            if UserDefaults.standard.bool(forKey: "showFreezeProbe") { // reading history holds still: Documents/freeze.txt
                Task { await freezeProbe() }
            }
            if UserDefaults.standard.bool(forKey: "showChatDump") { // what the chat holds, every 2 s: Documents/chat-dump.json
                Task {
                    let dir = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
                    while !Task.isCancelled {
                        let s = model.chat(shownKey)
                        let dump: [String: Any] = ["session": shownKey.sessionID, "covered": s.covered, "history": s.history ?? "",
                                                   "has_more": s.hasMore, "lines": currentLines().count, "visible": scratch.visibleLines.count,
                                                   "items": s.items.map { [$0.id, $0.seq, $0.kind.rawValue, $0.fullSize ?? 0] as [Any] }]
                        if let data = try? JSONSerialization.data(withJSONObject: dump) {
                            try? data.write(to: dir.appending(path: "chat-dump.json"), options: .atomic)
                        }
                        try? await Task.sleep(for: .seconds(2))
                    }
                }
            }
            #if os(iOS)
            if UserDefaults.standard.bool(forKey: "showJumpPerf") { Task { await jumpPerf() } } // the four jumps, measured (#5076)
            #endif
            if UserDefaults.standard.bool(forKey: "showAutoScroll") { // profiling: flicks through the history, frames counted
                Task {
                    try? await Task.sleep(for: .seconds(12)) // the history loads (-loadAll) and the page settles
                    // Sitting on the page first (a script may push hub updates meanwhile: /mock/churn), then the flicks.
                    FrameStats.shared.start()
                    try? await Task.sleep(for: .seconds(8))
                    FrameStats.shared.stop(label: "idle")
                    // Typing: a character every 120 ms into the draft, as the text field's binding writes it.
                    FrameStats.shared.start()
                    for i in 0..<40 {
                        model.drafts[key] = String(repeating: "字", count: i + 1) // i18n-ignore
                        try? await Task.sleep(for: .milliseconds(120))
                    }
                    model.drafts[key] = ""
                    FrameStats.shared.stop(label: "type")
                    // A reply streaming in (a script starts it as soon as frames-type.json is written: /mock/say).
                    FrameStats.shared.start()
                    try? await Task.sleep(for: .seconds(6))
                    FrameStats.shared.stop(label: "stream")
                    try? await Task.sleep(for: .seconds(2))
                    FrameStats.shared.start()
                    // Programmatic jumps: four of 3000 pt back into the history, then four back to the newest, as the chat
                    // jumps (`ChatJumpRun`), or with `-showSwiftUIJumps YES` as SwiftUI's animated scroll (before #5076).
                    var y: CGFloat = 0
                    for step in 0..<8 {
                        y = max(0, y + (step < 4 ? 3000 : -3000))
                        debugJump(to: y, seconds: 2.5)
                        try? await Task.sleep(for: .seconds(2.8))
                    }
                    FrameStats.shared.stop(label: "sweep")
                    // Short jumps, less than a screen: the whole way animates either way (frames-hop.json).
                    try? await Task.sleep(for: .seconds(1))
                    FrameStats.shared.start()
                    for step in 0..<8 {
                        y = max(0, y + (step < 4 ? 600 : -600))
                        debugJump(to: y, seconds: nil)
                        try? await Task.sleep(for: .seconds(1))
                    }
                    FrameStats.shared.stop(label: "hop")
                    // The same distance as a finger's glide: the list's own scroll view moved every display frame at
                    // 2000 pt/s (no SwiftUI state written), four seconds back into the history and four to the newest.
                    try? await Task.sleep(for: .seconds(2))
                    if let list = pin.list {
                        FrameStats.shared.start()
                        await ListGlide.run(list, seconds: 4, speed: 2000)
                        await ListGlide.run(list, seconds: 4, speed: -2000)
                        FrameStats.shared.stop(label: "glide")
                    }
                }
            }
            if UserDefaults.standard.bool(forKey: "showCompactChrome") { // folded, once the header has its height
                Task { try? await Task.sleep(for: .seconds(3)); chrome.fold(to: chrome.maxCollapse, animation: Theme.Motion.layout) }
            }
            if UserDefaults.standard.bool(forKey: "showShareCard") { // the share card of the latest answer
                Task {
                    try? await Task.sleep(for: .seconds(5))
                    let answer = model.chat(key).blocks.reversed().lazy.compactMap { b -> Item? in
                        if case .turn(let t) = b { t.answer?.answerItem } else { nil }
                    }.first
                    if let a = answer {
                        let items = model.chat(key).items
                        let text = a.kind == .visualization ? a.pageLabel : (a.text ?? "")
                        let shared = ReplyPage.withPageNames(text, reply: a, in: items)
                        menu.sharing = menu.shareMessage(text: text, isUser: false, date: a.ts,
                                                         sharedText: shared == text ? nil : shared)
                    }
                }
            }
            #if os(iOS)
            // `-showExport replies|all` (#9468): selecting with every reply (or every message) picked, then Export Image.
            if let what = UserDefaults.standard.string(forKey: "showExport") {
                Task {
                    try? await Task.sleep(for: .seconds(5))
                    let bars = currentLines().filter { Self.pickMark($0) }.compactMap { Self.pickBar($0) }.filter { what == "all" || !$0.isUser }
                    guard let first = bars.first else { return }
                    pick.start(first.id)
                    for b in bars.dropFirst() { _ = pick.toggle(b.id) }
                    exportPicks()
                }
            }
            #endif
            if UserDefaults.standard.bool(forKey: "showCloseAgent") { // the close confirmation, for screenshots
                Task { try? await Task.sleep(for: .seconds(3)); closing = session }
            }
            if UserDefaults.standard.bool(forKey: "showDeleteSession") { // Delete Chat's confirmation, for screenshots and UI tests
                UserDefaults.standard.set(false, forKey: "showDeleteSession") // once: the page appears again after Cancel
                Task { // once the session list is in (the chat can open before it)
                    for _ in 0..<30 {
                        try? await Task.sleep(for: .seconds(1))
                        if let s = session, s.canDelete { deleting = s; break }
                    }
                }
            }
            if UserDefaults.standard.bool(forKey: "openPreviewServers") { // `-openPreviewServers YES`: ⋯ › Preview's list (#150, screenshots)
                Task { try? await Task.sleep(for: .seconds(2)); if canPreview { previewing = true } }
            }
            if UserDefaults.standard.bool(forKey: "openAgentSharing"), style == .dev { // `-openAgentSharing YES`: ⋯ › Share (#24394, screenshots)
                Task {
                    for _ in 0..<40 where session == nil { try? await Task.sleep(for: .milliseconds(250)) }
                    try? await Task.sleep(for: .seconds(1))
                    if session?.assistant != true, session?.unlisted != true { sharingAgentSession = true }
                }
            }
            if let u = UserDefaults.standard.string(forKey: "openLinkURL").flatMap(URL.init(string:)) { // `-openLinkURL <url>`
                Task { try? await Task.sleep(for: .seconds(3)); actions.openLink(u) } // as a tap would: localhost is the machine's
            }
            if UserDefaults.standard.bool(forKey: "openFirstImage") {
                Task {
                    for _ in 0..<30 { // the cached copy drops images; wait for the hub's
                        try? await Task.sleep(for: .seconds(1))
                        let imgs = model.chat(key).items.compactMap(\.image)
                        if !imgs.isEmpty, debugImages == nil { debugImages = imgs; break }
                    }
                }
            }
            if UserDefaults.standard.bool(forKey: "showInfo") { overviewUI.openOverview() }
            // `-showAgentInfo YES`: an Agent chat's own overview sheet (`-showInfo` also opens the assistant's, which is mounted too).
            if UserDefaults.standard.bool(forKey: "showAgentInfo"), session?.assistant != true { overviewUI.openOverview() }
            if UserDefaults.standard.bool(forKey: "openTodoDetail") { showTodoDetail = true }
            // `-openSendMessage <text>`: refusals (SendSafety). Once per launch: the chat appears, goes and appears again
            // while the app starts (three times in 0.2 s), and each one wrote the message anew, with its own id
            // (ConnectionTests saw it reach the hub three times; a message the user writes is written once).
            if let t = UserDefaults.standard.string(forKey: "openSendMessage"), !Self.debugSent {
                Self.debugSent = true
                // `-openSendDelay <s>`: later (ConnectionTests sends while the hub is down)
                let delay = UserDefaults.standard.object(forKey: "openSendDelay") != nil ? UserDefaults.standard.double(forKey: "openSendDelay") : 3
                Task { try? await Task.sleep(for: .seconds(delay)); model.sendNow(key, text: t) }
            }
            if let p = UserDefaults.standard.string(forKey: "openPane").flatMap(SessionPane.init(rawValue:)) {
                if p == .terminal { openTerminal() } else { pane = p } // the terminal comes up over the page (in its place on the Mac)
            }
            if let f = UserDefaults.standard.string(forKey: "openFilePath") {
                // Once the session is known (its cwd resolves a relative path) and the push is over: a sheet asked for
                // during the push is dropped (a fresh install, FileViewerUITests).
                Task {
                    for _ in 0..<40 where session == nil { try? await Task.sleep(for: .milliseconds(250)) }
                    try? await Task.sleep(for: .seconds(1))
                    // `-openFileLine <n>`: at that line, as a message's `path:n` opens it.
                    let line = UserDefaults.standard.object(forKey: "openFileLine") != nil ? UserDefaults.standard.integer(forKey: "openFileLine") : nil
                    file = FileRef(group: key.group, machineID: key.machineID, path: f, cwd: session?.cwd, line: line)
                }
            }
            if let id = UserDefaults.standard.string(forKey: "openAgent") { // `-openAgent <agent id>`: that subagent
                Task {
                    try? await Task.sleep(for: .seconds(4))
                    if let a = session?.subagents?.first(where: { $0.id == id }) { view(a) }
                }
            }
            if UserDefaults.standard.bool(forKey: "showOldest") { // the start of what is loaded (with -showFromSeq: that turn's top)
                Task {
                    try? await Task.sleep(for: .seconds(5))
                    userScrolled = true
                    setFollow { $0.read() }
                    position.scrollTo(edge: .bottom)
                }
            }
            if UserDefaults.standard.bool(forKey: "jumpEnd") { // what tapping the ↓ arrow does, from the top
                Task {
                    try? await Task.sleep(for: .seconds(6))
                    userScrolled = true
                    position.scrollTo(edge: .bottom) // the oldest end of the flipped list
                    try? await Task.sleep(for: .seconds(4))
                    jumpToEnd()
                }
            }
            if UserDefaults.standard.bool(forKey: "showMenu") { // the long-press bar on the last answer, for screenshots
                Task {
                    try? await Task.sleep(for: .seconds(UserDefaults.standard.bool(forKey: "loadAll") ? 40 : 6))
                    let from = UserDefaults.standard.integer(forKey: "showFromSeq")
                    let answers = model.chat(key).blocks.compactMap { b -> ChatRow? in if case .turn(let t) = b { t.answer } else { nil } }
                    let last = from > 0
                        ? answers.first { $0.answerItem.map { $0.seq > from } ?? false }
                        : answers.last
                    menu.anchor = CGPoint(x: 160, y: 30)
                    menu.selected = last?.id
                }
            }
            if let what = UserDefaults.standard.string(forKey: "showRewind") { // Rewind on the second-to-last message of yours: bar / ask / run
                Task {
                    try? await Task.sleep(for: .seconds(6))
                    let users = model.chat(key).blocks.flatMap { b -> [Item] in
                        guard case .turn(let t) = b else { return [] }
                        return t.users.compactMap { if case .user(let i) = $0 { i } else { nil } }
                    }
                    guard let pick = users.dropLast().last ?? users.last else { return }
                    if what == "ask" {
                        menu.rewinding = RewindAsk(id: pick.id, text: pick.text ?? "")
                    } else if what == "run" { // what Rewind Chat Only does, through the hub
                        menu.rewind?(pick.id, pick.text ?? "", .conversation)
                    } else {
                        menu.anchor = CGPoint(x: 260, y: 20)
                        menu.selected = pick.id
                    }
                }
            }
            if UserDefaults.standard.bool(forKey: "loadAll") {
                Task {
                    try? await Task.sleep(for: .seconds(3))
                    while model.chat(key).hasMore { await model.loadOlder(key) }
                    try? await Task.sleep(for: .seconds(1))
                    if UserDefaults.standard.integer(forKey: "showFromSeq") == 0 { position.scrollTo(edge: .bottom) } // oldest end
                }
            }
            #endif
    }

    /// Simulator automation: `-openAllWork YES` shows every work line unfolded (screenshots of the expanded state).
    #if DEBUG
    static let foldProbe = UserDefaults.standard.bool(forKey: "showFoldProbe") || UserDefaults.standard.bool(forKey: "showFreezeProbe")
    /// `-showBlankLanding YES`: every landing is thrown past the end of the list and its first look finds nothing drawn,
    /// as on the page of #1386, for `mendBlankLanding` to bring back (`ChatReenterTests`). (Thrown alone, the list comes
    /// back inside its content by itself, somewhere else, with rows drawn.)
    static let blankLanding = UserDefaults.standard.bool(forKey: "showBlankLanding")
    /// `-showMissingRow YES`: drops the newest reply once from the drawn-row check after scrolling away from an offline
    /// queued message so UI tests can deterministically verify `mendMissingRow` rebuild and reading-position restoration (#22618).
    static let simulateMissingRow = UserDefaults.standard.bool(forKey: "showMissingRow")
    /// `-showAsUnread YES`: open the chat as if its answer had not been seen (where it lands).
    static let debugAsUnread = UserDefaults.standard.bool(forKey: "showAsUnread")
    /// `-showSwiftUIJumps YES`: the chat's jumps animate SwiftUI's scroll position, as before #5076, to measure the two
    /// ways in one build (`-showAutoScroll`'s sweep and hops).
    static let swiftUIJumps = UserDefaults.standard.bool(forKey: "showSwiftUIJumps")
    /// `-showEdgeScrub N`: Persona's conversation opens the right-edge navigator on the Nth newest message the user typed
    /// and keeps it open (screenshots of the new conversation layout, #1666).
    static let debugEdgeScrub = UserDefaults.standard.integer(forKey: "showEdgeScrub")
    #else
    static let debugAsUnread = false
    static let swiftUIJumps = false
    #endif

    #if DEBUG && os(iOS)
    /// `-showJumpPerf YES` (#5076): the chat's animated jumps through a long answer, three of each, every one measured
    /// (Documents/frames-jump-<kind>-<n>.json): ↓ from 8000 pt into the history (`end`), a message sent from there
    /// (`send`), from the newest end to a quote of the longest answer (its start, `quote`), to the oldest tool call
    /// (`call`) and to the oldest line on screen, as the navigator goes (`near`). With `-showSwiftUIJumps YES` as before.
    /// Documents/jump-perf.txt says where each one left the list.
    func jumpPerf() async {
        try? await Task.sleep(for: .seconds(12)) // the history loads and the page settles
        let dir = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
        var log: [String] = []
        defer { try? log.joined(separator: "\n").write(to: dir.appending(path: "jump-perf.txt"), atomically: true, encoding: .utf8) }
        let items = model.chat(shownKey).items
        guard let list = pin.list,
              let answer = items.filter({ $0.role == "assistant" && $0.kind == .text }).max(by: { ($0.text?.count ?? 0) < ($1.text?.count ?? 0) }),
              let call = items.first(where: { $0.kind == .toolUse && $0.toolUseID != nil })?.toolUseID else {
            return log.append("jump-perf: no list, answer or call")
        }
        func reading(at y: CGFloat) async { // as a finger leaves the list there
            PagePerf.touchers[ObjectIdentifier(pin)]?(list, true)
            list.setContentOffset(CGPoint(x: list.contentOffset.x, y: ChatJumpRun.newest(list) + y), animated: false)
            try? await Task.sleep(for: .milliseconds(300))
            PagePerf.touchers[ObjectIdentifier(pin)]?(list, false)
            try? await Task.sleep(for: .seconds(2))
        }
        func atNewest() async {
            setFollow { $0.follow() }
            scrollToEnd()
            try? await Task.sleep(for: .seconds(2))
        }
        func measure(_ kind: String, _ n: Int, _ act: () -> Void) async {
            let y0 = list.contentOffset.y
            FrameStats.shared.start()
            act()
            try? await Task.sleep(for: .seconds(1.5))
            FrameStats.shared.stop(label: "jump-\(kind)-\(n)")
            log.append("\(kind) \(n): from \(Int(y0 - ChatJumpRun.newest(list))) to \(Int(list.contentOffset.y - ChatJumpRun.newest(list))) pt from the newest end, at newest \(scratch.atNewest)")
        }
        for n in 1...3 {
            await reading(at: 8000)
            await measure("end", n) { jumpToEnd() }
            await reading(at: 8000)
            await measure("send", n) { log.append("sent \(model.sendNow(shownKey, text: "第 \(n) 次：再核对一遍"))") } // i18n-ignore
            await atNewest()
            await measure("quote", n) { _ = jumpToQuoted(ContextRef(kind: "quote", title: "", url: "", text: "", msg: answer.id)) }
            await atNewest()
            await measure("call", n) { jumpToCall(call) }
            await atNewest()
            let shown = Set(scratch.drawnLines)
            if let near = currentLines().first(where: { shown.contains($0.id) })?.id {
                await measure("near", n) { jumpToLine(near) }
            }
            await atNewest()
        }
        try? Data().write(to: dir.appending(path: "jump-perf-done"))
    }

    func showEdgeScrub(_ n: Int) async {
        try? await Task.sleep(for: .seconds(4)) // the chat loaded and settled
        let marks = navigationMarks()
        guard scrub.open(marks, height: scratch.listFrame.height, top: headerRoom, at: 0) else { return }
        scrub.pick(max(0, marks.count - n))
    }
    #endif

    static var debugOpenSupervision: Bool {
        #if DEBUG
        UserDefaults.standard.bool(forKey: "showSupervisionOpen")
        #else
        false
        #endif
    }

    static var debugOpenAll: Bool {
        #if DEBUG
        UserDefaults.standard.bool(forKey: "openAllWork")
        #else
        false
        #endif
    }

    /// `-showPlanSheet YES`: the chat opens with its plan sheet up (screenshots).
    static var debugPlanSheet: Bool {
        #if DEBUG
        UserDefaults.standard.bool(forKey: "showPlanSheet")
        #else
        false
        #endif
    }

    /// `-showRunsOpen YES`: every run of tool chips starts open, for screenshots of the steps in it.
    static var debugOpenRuns: Bool {
        #if DEBUG
        UserDefaults.standard.bool(forKey: "showRunsOpen")
        #else
        false
        #endif
    }

    /// Simulator automation: `-showFromSeq N` renders from the turn holding the user message with that seq
    /// (scrolling a long lazy history to a turn drifts while rows above size themselves).
    static func debugTrim(_ blocks: [ChatBlock]) -> [ChatBlock] {
        #if DEBUG
        let seq = UserDefaults.standard.integer(forKey: "showFromSeq")
        if seq > 0, let i = blocks.firstIndex(where: { b in
            if case .turn(let t) = b { return t.users.contains { if case .user(let u) = $0 { u.seq == seq } else { false } } }
            return false
        }) {
            var end = i + 1 // plus work background tasks woke the agent for right after it
            while end < blocks.count {
                if case .turn(let t) = blocks[end], !t.users.isEmpty { break } // up to the next message: recaps too
                end += 1
            }
            var out = Array(blocks[i..<end]) // near the newest end: no long scroll to reach it
            // `-dropUsers YES`: hide that turn's messages so its process row and answer fit one screenshot.
            if UserDefaults.standard.bool(forKey: "dropUsers"), case .turn(var t) = out[0] { t.users = []; out[0] = .turn(t) }
            return out
        }
        #endif
        return blocks
    }

    /// A user's line: a bubble, or what stands for it (a message from a source, one Persona injected, a loop's tick, a peer's).
    @ViewBuilder func userRow(_ i: Item, showsSource: Bool, hidesPrompt: Bool, compactSourceLabel: String?) -> some View {
        if botmuxMode == .decoded, i.botmux?.isInbound == true {
            BotmuxMessagesView(item: i).equatable()
        } else if let source = MessageSource.of(i) {
            SourceMessage(item: i, source: source, showsSource: showsSource, hidesPrompt: hidesPrompt,
                          compactLabel: compactSourceLabel).equatable()
        } else if let n = Injected.of(i) {
            // Persona's message for the model: one line in its place, never its words (docs/protocol/protocol.md「Messages injected by Persona」).
            InjectedLine(item: i, injected: n, conversation: style == .assistant ? shownKey.sessionID : nil)
        } else if (i.text ?? "").hasPrefix("/loop") {
            LoopTickRow(item: i)
        } else if let from = i.from {
            PeerMessage(item: i, from: from)
        } else if let edit = editBranches.activeEdit, edit.itemID == i.id {
            InPlaceEditBubble(
                text: Binding(
                    get: { editBranches.activeEdit?.draftText ?? edit.draftText },
                    set: { editBranches.activeEdit?.draftText = $0 }
                ),
                quotes: edit.payload.quotes,
                confirmNotice: edit.confirmNotice,
                turnsAfter: edit.turnsAfter,
                backgroundTurnsAfter: edit.backgroundTurnsAfter,
                hasImages: edit.payload.hasImages,
                branchChanged: edit.branchChanged,
                submitting: edit.submitting,
                error: edit.error,
                canSubmit: edit.canSubmit,
                onCancel: { editBranches.cancelEdit() },
                onSubmit: {
                    Task {
                        await editBranches.submitEdit(
                            model: model,
                            items: store.itemsWithBranchGroups,
                            currentHistory: store.history,
                            currentTailID: store.items.last?.id
                        )
                    }
                }
            )
        } else {
            let opening = externalOpening(i)
            let switcher = branchProjection.switchers[i.id]
            let group = switcher.flatMap { s in
                store.itemsWithBranchGroups.first(where: { $0.branchGroup?.groupID == s.groupID })?.branchGroup
            }
            UserBubble(
                item: i,
                external: opening?.source,
                opener: opening?.opener,
                branchSwitcher: switcher,
                onBranchPrev: group.map { g in
                    { invalidateScrollWork(); editBranches.navigateVersion(group: g, delta: -1, key: shownKey, model: model) }
                },
                onBranchNext: group.map { g in
                    { invalidateScrollWork(); editBranches.navigateVersion(group: g, delta: 1, key: shownKey, model: model) }
                },
                cardReplyPlace: scratch.cardReplyPlaces[i.id]
            ).equatable()
        }
    }

    @ViewBuilder func rowView(_ row: ChatRow, isLatest: Bool, live: Bool, showsSource: Bool = true,
                                     hidesPrompt: Bool = false, compactSourceLabel: String? = nil,
                                     replyModel: ReplyModel? = nil, showsPageShortcuts: Bool = true) -> some View {
        switch row {
        case .user(let i):
            userRow(i, showsSource: showsSource, hidesPrompt: hidesPrompt, compactSourceLabel: compactSourceLabel)
                .chatMark("chat.user." + i.id)
        case .assistant(let i):
            VStack(alignment: .leading, spacing: 0) {
                if botmuxMode == .decoded, i.botmux?.kind == "reply" {
                    BotmuxMessagesView(item: i).equatable().chatMark("chat.answer." + i.id)
                } else {
                    AssistantText(item: i).equatable().chatMark("chat.answer." + i.id)
                }
                if let replyModel { ReplyModelLabel(model: replyModel, itemID: i.id).equatable() }
                ReplyUsageFooter(item: i)
            }
        case .thinking(let i):
            if style == .dev && live { ThinkingRow(item: i) }
        case .tools(let steps):
            // Only a linked message's rows (`linkedDirectionMessage`, never live) reach here with tools: a chat's tool
            // rows are always in a turn's work line (`ChatBlock.build`).
            AssistantToolsRow(steps: steps)
        case .notice(let i): NoticeRow(item: i)
        case .recap(let i): RecapCard(item: i)
        case .page(let i):
            VStack(alignment: .leading, spacing: Theme.Space.flush) {
                ReplyPageCard(item: i, showsShortcuts: showsPageShortcuts).equatable().chatMark("chat.answer." + i.id)
                if let replyModel { ReplyModelLabel(model: replyModel, itemID: i.id).equatable() }
                ReplyUsageFooter(item: i)
            }
        case .backgroundFold: EmptyView()
        case .image(let i):
            if let p = i.image {
                if i.role == "user" {
                    let row = HStack { Spacer(minLength: 60); Base64Image(payload: p).scaledFrame(maxWidth: Theme.Size.box240) }
                    row
                        .messageLongPress(id: i.id) { row }
                        .messageActionBar(id: i.id, text: "", isUser: true, date: i.ts, starItem: i)
                } else {
                    HStack { Base64Image(payload: p).scaledFrame(maxWidth: Theme.Size.box240) }
                }
            }
        }
    }
}

struct ChatSkeleton: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var on = false
    var body: some View {
        VStack(alignment: .leading, spacing: Theme.Space.l) {
            ForEach(0..<5, id: \.self) { i in
                RoundedRectangle(cornerRadius: Theme.Radius.control)
                    .fill(on ? Theme.Fill.chip : Theme.Fill.well)
                    .scaledFrame(width: [220, 300, 180, 260, 140][i], height: Theme.Size.markS)
                    .frame(maxWidth: .infinity, alignment: i == 0 ? .trailing : .leading)
            }
        }
        .onAppear { if !reduceMotion { withAnimation(Theme.Motion.expand.speed(0.45).repeatForever()) { on = true } } }
    }
}

/// Pure scroll-recovery rules for expanding a `WorkLine` header in the inverted `LazyVStack` (`ChatView.changeWork`
/// and `ChatView.keepHeader`). Kept free of SwiftUI/UIKit types so unit tests can verify every edge case directly.
nonisolated enum ChatWorkHeaderRecovery {
    /// Treats a tiny sub-tolerance gap at the newest end (e.g. subpixel rounding or Duo footer inset) as sitting at the
    /// newest end so tapping the bottom work line rises the header instead of pinning it at the bottom with all expanded
    /// steps hidden below the composer.
    static func isAtNewest(reportedAtNewest: Bool, measuredNewestGap: CGFloat?) -> Bool {
        if reportedAtNewest { return true }
        guard let gap = measuredNewestGap, gap.isFinite else { return false }
        return gap <= ChatListRebuildRestore.snapTolerance
    }

    /// Whether an opened work header needs `scrollTo` recovery: always when evicted off-screen (`!rowDrawn`), or when
    /// drawn outside `[target - 1, listMaxY)`.
    static func needsRecovery(rowDrawn: Bool, y: CGFloat?, target: CGFloat, listMaxY: CGFloat) -> Bool {
        guard rowDrawn, let y, y.isFinite else { return true }
        return y < target - 1 || y >= listMaxY
    }

    /// Computes a bounded, clamped `UIScrollView.contentOffset.y` adjustment after `position.scrollTo(id:anchor:)`.
    /// Returns `nil` when the header row is not currently drawn on screen or the measured delta exceeds one viewport
    /// height (stale off-screen geometry), preventing unbounded multi-screen jumps into older history.
    static func correctedOffset(
        currentOffset: CGFloat,
        targetY: CGFloat,
        measuredY: CGFloat?,
        viewportHeight: CGFloat,
        newestOffset: CGFloat,
        oldestOffset: CGFloat,
        rowDrawn: Bool
    ) -> CGFloat? {
        guard rowDrawn, viewportHeight > 0, let measuredY, measuredY.isFinite,
              currentOffset.isFinite, targetY.isFinite, newestOffset.isFinite, oldestOffset.isFinite else {
            return nil
        }
        let delta = targetY - measuredY
        guard abs(delta) <= viewportHeight else { return nil }
        let lower = min(newestOffset, oldestOffset)
        let upper = max(newestOffset, oldestOffset)
        return min(max(currentOffset + delta, lower), upper)
    }
}

/// Pure resolver for `ChatView.liveTurnID`: settles the bottom work line when only background work remains (matching
/// web `ChatView.tsx` `backgroundEnded`) or when the transcript already recorded a closing foreground boundary
/// (`turn_duration`, interrupt, or model refusal), while preserving live feedback for active foreground turns.
nonisolated enum ChatLiveTurnResolver {
    static func liveTurnID(
        lastBlock: ChatBlock?,
        status: SessionStatus,
        session: Session?,
        viewingSubagent: Bool,
        hasLiveText: Bool,
        workIsForPending: Bool,
        sendFeedback: ChatSendFeedback?,
        sendPhase: ChatSendFeedback.Phase?,
        awaitingTurnID: String?,
        lastTurnClosed: Bool,
        hasPendingForegroundTool: Bool
    ) -> String? {
        guard case .turn(let turn) = lastBlock else { return nil }
        // The work is for a message of yours still on its way, not for this turn: that message's getting-ready line
        // stands for it until its copy comes in (`startingTurn`).
        if !viewingSubagent && workIsForPending { return nil }

        let backgroundOnly: Bool = !viewingSubagent && !hasLiveText && awaitingTurnID != turn.id && !hasPendingForegroundTool && {
            guard let session else { return false }
            if session.backgroundWorking || session.backgroundWaiting { return true }
            if case .background = session.agentView.reason { return true }
            return false
        }()

        let transcriptClosed = !viewingSubagent && !hasLiveText && awaitingTurnID != turn.id && lastTurnClosed

        // Your message is in and nothing answered it yet: running already, before the hub's working comes (#3853).
        if let feedback = sendFeedback, feedback.belongs(to: turn) {
            if sendPhase == .sending { return nil }
            if sendPhase == .processing { return turn.id }
            // Finished local attempts must not be revived by transcript-only speculation.
            return (status.isActive && !backgroundOnly && !transcriptClosed) ? turn.id : nil
        }

        if awaitingTurnID == turn.id { return turn.id }
        return (status.isActive && !backgroundOnly && !transcriptClosed) ? turn.id : nil
    }
}
