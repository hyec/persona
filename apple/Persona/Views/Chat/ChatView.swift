import BeautifulUI
import MarkdownUI
import OSLog
import PersonaKit
import PersonaModuleAPI
import PhotosUI
import SwiftUI
#if os(iOS)
import UIKit
#endif
#if DEBUG
import notify
#endif
import PersonaWire
#if canImport(PersonaAgentSwitch)
import PersonaAgentSwitch
#endif

enum ChatStyle {
    /// Develop: every step visible, tab bar hidden.
    case dev
    /// Chat (assistant): thoughts hidden, tool runs folded into one line, lives at the root of its tab.
    case assistant

    func allowsSwipeQuotes(inHorizontalPager: Bool) -> Bool {
        self == .dev || !inHorizontalPager
    }
}

nonisolated enum AssistantReplyPresentation {
    static let preferenceKey = "assistant.minimalReplies"
    static let enabledByDefault = false
}

struct ChatView: View {
    @Environment(AppModel.self) var model
    #if DEBUG
    @Environment(\.streamScrollFixture) var streamScrollFixture
    #endif
    @Environment(\.scenePhase) var scenePhase
    @Environment(\.dynamicTypeSize) var typeSize
    @Environment(\.inHorizontalShellPager) var inHorizontalShellPager
    /// The session on screen; the sibling strip can switch it to another agent in the same space.
    @State var key: SessionKey
    var style: ChatStyle = .dev
    @StoredValue(BotmuxDisplayMode.storageKey) var botmuxMode: BotmuxDisplayMode = .decoded
    #if os(iOS)
    @Environment(\.horizontalSizeClass) var horizontalSizeClass
    @Environment(\.leadingIconRailShown) var leadingRail
    @StoredValue(AssistantReplyPresentation.preferenceKey) var prefersMinimalReplies = AssistantReplyPresentation.enabledByDefault
    #endif

    var isBotmuxSession: Bool { session?.host == "botmux" || session?.hostKind == "botmux" }
    @State var position = ScrollPosition(edge: .top) // .top is the newest end of the flipped list
    /// Where the chat stands with its newest end: ↓, following and holding back all come from it (#1046). Changed
    /// through `setFollow` only.
    @State var follow = ChatFollow()
    /// Hide the arrow for the first moment on entry (it would flash while the list settles at the end).
    @State var settled = false
    /// Bumped when a message's wait for the hub to say working runs out (`ChatAwaitingTurn.window`): drawn again then.
    @State var awaitTick = 0
    /// The pin is bringing a header up to show what opened under it (`ChatPin.onRising`): no ↓ for that moment.
    @State var pinRising = false
    @State var showTerminal = false
    /// The terminal a card's View Terminal brought up (this chat's or another session's card over the composer): held here,
    /// so a card that is withdrawn or made again under it does not take it away (#38698).
    @State var cardTerminal = CardTerminalPresenter()
    /// The terminal comes up to resume a stopped Agent at once (Resume in Terminal, #5521): it shows the resume's progress
    /// and connects as soon as the Agent is up.
    @State var resumeOnOpen = false
    @State var file: FileRef?
    /// A knowledge note's block from Add as Context (#3721), opened from the bubble.
    @State var openedKnowledge: KBEntry?
    /// Unified Session Overview sheet (iPhone) / inspector (iPad) and full Subagent Detail navigation (#27, #14322).
    /// Held as one reference so `ChatView` stays small on the stack (`MainPagesStackTests`).
    @State var overviewUI = SessionOverviewUI()
    #if os(iOS)
    /// Single reference holder for Duo Wave 2 extras (In-Chat Find, Context Inspector), keeping `ChatView` small.
    @State var duoExtras = ChatDuoExtrasUI()
    @StoredValue(CompactFloatingChromePrefs.enabledKey) var compactFloatingChrome = CompactFloatingChromePrefs.enabledByDefault
    @State var floatingChrome = CompactFloatingController()
    /// Opt-in wide reading measure on unfolded Duo / iPad (760 pt standard vs 1024 pt wide, aligned with Web ChatWidthToggle).
    @StoredValue("chat.wideWidth") var wideWidth = false
    #endif
    /// Opens a folded child's full detail from an inline `ChildSessionCard` (P5, reference object).
    @State var childOpener = ChildSessionOpener()
    /// Its side sessions' sheet and the side shown over it (#7944, `SideSessionsPresentation`): one reference, so the
    /// page's value stays as small as it was (`MainPagesStackTests`).
    @State var sideUI: SideSessionsUI
    #if os(iOS)
    /// The review page of this session's changes (#151).
    @State var reviewRequest: ReviewRequest?
    #endif
    /// A hosted header's goal mark opened (`GoalSheet`); the open header's `GoalBar` keeps its own.
    @State var showGoal = false
    /// A permission-mode pick waiting for its confirmation (`SessionModes.confirmation`, #3719).
    @State var modeConfirm: ModeConfirm?
    /// A mode change on its way to the node: the header's mode draws a spinner in place of its symbol.
    @State var modeChanging = false
    @State var debugImages: [ImagePayload]?
    @State var showTodoDetail = false
    /// A to-do, knowledge entry or computer opened by a hub link in this chat (#2696, #9926).
    @State var hubSheet: HubLinkSheet?
    @State var showLink = false
    @State var pane: SessionPane = .chat
    /// A file the Files pane shows in its folder (the preview's Show in Files Page, #5827).
    @State var filesReveal: String?
    /// Kept when the Files pane swaps back to Chat, so an unfinished remote operation can be seen again.
    @State var folderTransfers = FolderTransfers()
    var git: GitStatus? {
        session.flatMap { AgentMenuRouting.shared.gitStatus($0) }
    }
    @State var menu = MessageMenu()
    /// What Forward To picked (#3807): done once its sheet has gone, as a navigation made while it goes is dropped.
    @State var forwardPicked: ForwardOutcome?
    /// A forward on its way to a new Agent: New Chat with it over the first message.
    @State var forwardNewAgent: ForwardNewAgent?
    #if os(iOS)
    /// Select Messages (#3838): the messages picked to forward together, while selecting.
    @State var pick = MessagePick()
    /// Export Image (#9468): the picked messages on their way into a picture (`ChatExportSheet`).
    @State var exporting: ExportRequest?
    #endif
    #if os(iOS)
    /// Full Page in this chat's system screenshot (#1609).
    @State var fullPage = ChatFullPage()
    #endif
    /// Work lines the user tapped open (by line id; kept here so lazy rows coming back keep their state).
    @State var openWork: Set<String> = []
    @State var openSupervision: Set<String> = []
    /// Runs of tool calls (`ChatLine.toolRun`) opened into a row per call.
    @State var openRuns: Set<String> = []
    #if canImport(PersonaAgentSwitch)
    /// Lazy multi-leg `engine_history` controller (`EngineTimeline.stitch`, #23393).
    @State var engineHistory = EngineHistoryController()
    #endif
    /// While you read history, the chat is drawn from the items it had when you left the newest end (inserting at the
    /// newest end of the flipped list would push what you read); history loaded at the far end, and holes filled
    /// behind it, still show. Cleared when you are back at the newest. It used to keep the lines up to the newest
    /// line's id, but those ids change as a turn goes on (the answer folds into the work line, a finished turn's work
    /// lines merge), and losing the id let everything in at once.
    @State var frozen: Frozen?
    /// Bumped to build the chat's scroll view again (after a fold that left it drawing nothing).
    @State var listBuild = 0

    struct Frozen: Equatable {
        var seq: Int
        var part: Int
        /// The turn that was running: its lines stay as they were drawn (live work line, answer not yet picked).
        var live: String?
        /// The streamed words and the unsent messages on screen then: they stay as they were. Taken away, they went from
        /// under the finger the moment it drew the list away from a streaming reply, the list jumped by their height,
        /// and came back on release (the Mac, 2026-11-04: 80 pt into a drag the list was at the newest again, 380 pt
        /// away as it glided, then back).
        var text = ""
        var minimalReplyProgress = false
        /// By `ChatLines.frozenKey`, which a resend keeps (its id changes).
        var pending: Set<String> = []
        /// Where the failed ones among them were drawn: the line each sat before (`ChatLines.placeFrozen`).
        var failedAt: [String: String] = [:]
        /// Where failed server-kept undelivered messages were drawn: the line each sat before (`ChatLines.placeFrozenUndelivered`).
        var undeliveredAt: [String: String] = [:]
    }
    /// The user dragged the list at least once: only then does reaching the top load older pages (a lazy stack may
    /// lay out the top row while settling at the bottom, which used to chain-load history on entry).
    @State var userScrolled = false
    @State var entered = false
    #if DEBUG
    /// How many times each conversation has appeared since launch (`probe.chat`'s `appeared`). Opened at launch it
    /// appeared three times within 0.2 s while the shell's navigation went back and forth (2026-11-02): once it is.
    static var appearances: [String: Int] = [:]
    @State var appearCount = 0
    #endif
    /// Where to land on entry, once the lines are there: the start of the latest answer (finished, unread) or where
    /// you left off (finished, read), or the message a hub link named (`?at=`, #2696).
    @State var entry: Entry?
    /// Lines on screen (for remembering where you were).
    /// Bookkeeping written while scrolling (visible rows, finger down) and the cached lines: kept out of SwiftUI's
    /// state so writing it never re-renders the page.
    @State var scratch = ChatScratch()
    /// Builds the rest of a long chat opened with only its newest blocks (`ChatTailFirst`).
    @State var linesHydration = ChatTailFirst.Hydration()
    /// Keeps a tapped header in place while what it opens settles (`ChatPin`).
    @State var pin = ChatPin()
    /// ↓'s jump to the newest end, run on the list itself (#3027).
    var jumpRun: ChatJumpRun { pin.jumps }
    /// Work lines just opened, until when their steps fade in as they appear (they arrive from the hub after the tap,
    /// `Unfolding`). Closing has no such phase: what closes goes at once (#3005).
    @State var revealUntil: [String: Date] = [:]

    enum Entry: Equatable {
        case latestAnswer, line(String), message(String)
        /// The message a task's card is about (#12625), found once the items are in.
        case card(Interaction)
        #if os(iOS)
        case starred(MessageJump)
        #endif
    }
    #if os(iOS)
    @State var checkedStar: UUID?
    #endif
    /// The line being landed on, measured while landing and while its place is kept (`landingFrame`).
    @State var landing: String?

    /// Captured for this visit, not looked up while the old page goes away after an assistant switch.
    let readingOwner: String?
    var readKey: String {
        let key = ChatReadingCheckpoint.storageKey(shownKey)
        return readingOwner.map { key + ".phone." + $0 } ?? key
    }
    @State var renaming: Session?
    @State var closing: Session?
    @State var deleting: Session?
    @State var deletingAssistant = ConversationDeleteController()
    /// The plan sheet (`PlanSheet`), and whether the newest plan's line is on screen (if not, its pill shows).
    @State var planOpen = Self.debugPlanSheet
    @State var historicalPlan: ChatPlan?
    @State var visiblePlanCallID: String?
    /// The page's dismiss action, read by `DismissReader` and kept unobserved: `@Environment(\.dismiss)` on this view
    /// changed each time the shell's page went behind or came back, and drew the whole chat again (#5438).
    @State var dismissChat = DismissHolder()
    /// Hosted by a page about something else (a task's sheet, `HostedChat`): its header is the page's only one.
    @Environment(\.hostedChat) var host
    /// In the detail column of a split (iPhone Duo open): the list is beside the chat, the tab bar stays.
    @Environment(\.splitDetail) var split
    #if os(iOS)
    @Environment(\.duoExpandedSafeBottom) var duoExpandedSafeBottom
    @Environment(\.duoSideBarEdge) var duoSideBarEdge
    @Environment(\.duoTrailingActionRailShown) var duoTrailingActionRailShown
    #endif
    /// A task's detail goes on the stack's path, not pushed by view from here (#13156).
    @Environment(\.taskDetailByValue) var taskDetailByValue
    @Environment(\.splitPush) var splitPush
    @Environment(\.splitShowList) var showList
    /// The Persona conversation in the shell (docs/apple/ios.md「New shell」).
    @Environment(\.shellChat) var shellChat
    @Environment(\.shell) var shell
    /// iPhone Duo's bars down the side: the shell's bar over the Persona conversation is the side rail (`ShellSideRail`).
    @Environment(\.shellRailEdge) var railEdge
    /// Room under the assistant's top bar for what the page draws there (a space conversation's categories, #13500).
    @Environment(\.assistantTopExtra) var topExtra
    /// iPhone Duo's side column under the tab bar: how much of it this chat's buttons have (`sideButtons`, #9837).
    @Environment(\.sideColumn) var sideColumn
    /// The page draws this chat's lifted message (`MessageLiftHost`).
    @Environment(\.messageLiftHost) var liftHost
    #if os(iOS)
    @Environment(\.replySpeechContext) var replySpeechContext
    #endif
    /// The shell's composer (`ShellComposerBar`): the assistant's conversation and, in the shell, an agent's too, in every
    /// style (#1091). Other platforms retain `ComposerRow` / `PromptComposer` and their mode chips. On the Mac
    /// the card in every style but BeautifulUI's (its prompt bar is already one): the field, and under it Add, the model
    /// and its modes, send / stop, as Codex's and ChatGPT's desktop apps (#2113).
    var usesShellComposer: Bool { shellChat || shell != nil || ChatComposerKind.card }
    /// The system presents bars down the side of the screen (iPhone Duo closed, or open in landscape).
    @State var barsVertical = false
    /// The slim header's height while the actions are in the side column (`sideHeader`).
    @State var sideHeaderHeight: CGFloat = 0
    /// The keyboard is up on the composer: the slim header gives its rows to the chat (`sideHeader`).
    @State var composerTyping = false
    /// Safari-style chrome (title row, agent strip, tabs): it follows the finger as the list scrolls and settles
    /// open or folded when the finger lifts. Its own object so the per-frame updates only redraw the header.
    @State var chrome = ChatChrome()
    /// The page's height, read by the pending cards only (#926).
    @State var footerRoom = FooterRoom()
    /// The chat pane's bottom safe area (the home indicator, or the keyboard): a floating composer's list runs on under it.
    @State var paneSafeBottom: CGFloat = 0
    /// Where each pending card's message is in the chat, for its View in Chat (#9392).
    @State var cardSources = CardSources()
    /// The assistant's pager over the composer and its To Decide entry (#12831).
    @State var dock = QuestionDockState()
    /// The composer's @ list is open (`MentionMenuOpen`): the cards over the composer step aside until it closes, as on the
    /// new conversation's page; above the keyboard the cards, the list and the composer do not fit together.
    @State var mentionOpen = false
    @Environment(\.openSpace) var openSpace
    @State var link: LinkTarget?
    /// ⋯ › Preview's list of the session's dev servers, and the one picked there, opened once the list is gone (#150).
    @State var previewing = false
    @State var previewPicked: PreviewOption?
    /// ⋯ › Share: native Agent conversation sharing sheet (#24394).
    @State var sharingAgentSession = false
    /// Where a Model Not Connected card's Fix It goes (`ReadinessSheets`).
    @State var readinessRoute: ReadinessRoute?
    /// A Persona conversation's own model picker, shared by its composer (Main chat) and model-route remedy (#10365).
    @State var showAssistantModel = false
    @State var exhaustedAccount: AgyAccountChoice?
    @State var assistantPanel: AssistantModelPanelModel?
    /// The image viewer, shown by the page rather than the row it was opened from (`viewImages`).
    @State var viewingImages: ImageViewing?
    @Namespace var imageZoom
    /// Tool calls the user opened or closed (`openTools`).
    @State var openTools = OpenTools()
    /// What the environment's actions call (`ChatActions`).
    @State var actions = ChatActions()
    /// The line a quote just led back to, lit up for a moment (`QuoteFlash`).
    @State var quoteFlash: QuoteFlashMark?
    /// The right-edge navigator while a finger is on it (new conversation layout, `ChatEdgeScrub`).
    @State var scrub = EdgeScrubState()
    @State var userInputIndex: (key: SessionKey, index: ChatUserInputIndex)?
    /// The permission mode changes the hub recorded for an Agent's chat (#10297, `loadModeChanges`), by session, and
    /// the chat and mode they were last read for.
    @State var modeChanges: (key: SessionKey, changes: [APIClient.ModeChange])?
    @State var modeChangesRead: String?
    @State var navigationJump: EdgeMark?
    #if os(iOS)
    @State var directionLinkRequest: String?
    @State var directionLink: DirectionMessageLink?
    @State var earlierHistoryRequest = 0
    @State var earlierFeedRequest = 0
    @State var earlierFeedFailed = false
    #endif
    /// Offered once this chat's pending card was answered and another conversation needs you (#4348); nil until then.
    @State var offeredNext: SessionKey?
    /// Explicit `#1808` session review menu availability and submission state (kept as one reference for stack budget).
    @State var sessionReview = SessionReviewMenuModel()

    /// `sidePage`: the page is a side session's or subagent's own (`SideSessionPage`, `SubagentDetailPage`), which shows
    /// that session directly without redirecting to its parent. `initialSubagent`: an embedded `parent@agent` subagent to
    /// show immediately when hosted by `SubagentDetailPage`.
    init(key: SessionKey, style: ChatStyle = .dev, itemManager: String? = nil, sidePage: Bool = false,
         backgroundActivity: Bool = false, readOnlyTranscript: Bool = false, initialSubagent: Subagent? = nil, readingOwner: String? = nil) {
        self.readingOwner = readingOwner
        // Built again for the same path (a tree swap): the agent its header switched to, not the one it opened with.
        #if os(iOS)
        var start = style == .dev && !sidePage ? AppModel.shared.chatSwitched[key] ?? key : key
        #else
        var start = key
        #endif
        var landing: SessionKey?
        if style == .dev, !sidePage, let parent = AppModel.shared.sideParent(of: start) {
            landing = start
            start = parent
        }
        _sideUI = State(initialValue: SideSessionsUI(shown: landing))
        _key = State(initialValue: start)
        _viewing = State(initialValue: initialSubagent)
        opened = key
        self.style = style
        self.itemManager = itemManager
        self.readOnlyTranscript = readOnlyTranscript
        self.backgroundActivity = backgroundActivity || readOnlyTranscript
    }

    /// Read-only Background activity of the main conversation. It shares the transcript store and every line renderer,
    /// but never becomes the visible chat and never acknowledges anything as seen.
    let backgroundActivity: Bool
    /// Keep the read-only interaction policy but render the conversation's own timeline.
    let readOnlyTranscript: Bool

    /// The session this page was opened with (the path's), which `switchTo` records its switches under.
    let opened: SessionKey
    /// The manager of the inbox item this conversation was opened from (`InboxChatRoute`).
    let itemManager: String?

    /// A subagent of this session being looked at instead of the main agent (read-only, same message UI).
    @State var viewing: Subagent?
    @State var takeoverCoordinator = CodexTakeoverCoordinator()
    /// In-place message editing and read-only historical branch viewing (#18238).
    @State var editBranches = ChatRewindEditController()
    /// This view's claim on its subscriptions and on `visibleSession` (another view of the same chat has its own).
    @State var owner = UUID()

    /// What the chat shows: the main agent, or the subagent picked in the agent strip.
    var shownKey: SessionKey { Self.shownKey(key, viewing: viewing) }

    /// The session whose items are on screen: the subagent's own transcript while one is open (its items, images and
    /// full texts are fetched from it, not from the main session).
    static func shownKey(_ key: SessionKey, viewing: Subagent?) -> SessionKey {
        viewing.map { SessionKey(group: key.group, machineID: key.machineID, sessionID: $0.sessionID) } ?? key
    }
    var store: ChatStore { model.chat(shownKey) }
    #if DEBUG || PERF_SIGNPOST
    static let printsChanges = UserDefaults.standard.bool(forKey: "showPerfChanges")
    #endif
    /// The latest time this chat's model operated a Mac (#1343): pre-derived in `ChatStore`'s async `blocks` pipeline
    /// so `ChatView.body` never scans `store.items` (P4/P5, #48751).
    var computerActivity: ComputerActivity? {
        guard let call = store.latestComputerCall else { return nil }
        return ComputerActivity.from(call, chat: shownKey.machineRef, machines: model.namedMachines)
    }
    var session: Session? { model.session(key) }
    /// This chat's side sessions (#7944, `AppModel.sides(of:)`): an Agents chat of its own only, never a hosted one (a
    /// task's sheet, a side's own page).
    var sides: SideSessions { style == .dev && host == nil ? model.sides(of: key) : SideSessions() }
    /// The manager the links tapped here read through: the session's, else (a conversation not listed yet) the inbox
    /// item's it was opened from or the one the Persona page shows it for; nil for the default's.
    var linkManager: String? {
        model.linkManager(session?.manager ?? itemManager ?? (style == .assistant ? model.assistantManagerID : nil), group: key.group)
    }
    /// Unobserved live manager lookup for action closures (`handlers`) invoked on user tap.
    var linkManagerNow: String? {
        model.linkManager(model.latest(key)?.manager ?? itemManager ?? (style == .assistant ? model.assistantManagerID : nil), group: key.group)
    }
    /// The manager this conversation's feed is read from and its cards answer to (`AppModel.feedManager`): its own,
    /// whichever assistant the page shows. nil for the default's and with one manager: that client names none (and
    /// drops the page's current selection, `APIClient.manager`).
    var feedManager: String? { model.feedManager(listed: session, opened: itemManager, group: key.group) }
    nonisolated struct FeedScope: Hashable {
        var key: SessionKey
        var manager: String?
    }
    /// The latest state of the subagent being viewed (the list refreshes with the session).
    var viewedAgent: Subagent? {
        viewing.flatMap { v in (session?.subagents?.first { $0.id == v.id } ?? v).shown(in: model.chat(key).tasks, sessionWorks: sessionWorks) }
    }
    /// The session's subagents, each running or not as its own chat's lines tell it (`Subagent.running(in:)`, #5602):
    /// the session's, also while a subagent's is shown.
    var subagents: [Subagent] {
        let tasks = model.chat(key).tasks, works = sessionWorks
        return (session?.subagents ?? []).map { $0.shown(in: tasks, sessionWorks: works) }
    }
    /// At work, or waiting on the user (a subagent's question stops its session there).
    /// The session's subagents by their call, for their cards (`SubagentCard`).
    var subagentsByCall: [String: Subagent] {
        Dictionary(subagents.compactMap { a in a.toolUseID.map { ($0, a) } }, uniquingKeysWith: { a, _ in a })
    }
    var sessionWorks: Bool { session?.state == .working || session?.state == .needsYou }
    /// Derived incrementally inside `ChatStore`'s async `blocks` pipeline (and synced once per checklist change for
    /// older-node `.session` sources via `ChatSessionPlanDriver`) so `ChatView.body` never scans `store.items`,
    /// re-maps checklist items, or mutates scratch state (P4/P5, #48751).
    var latestPlan: ChatPlan? { store.latestPlan }
    /// The subagents the running exchange waits on (its work line says so).
    var agentsWorking: AgentsWorking? { AgentsWorking.of(subagents, tasks: model.chat(key).tasks) }
    var status: SessionStatus {
        if let a = viewedAgent { return a.running ? .working : .idle }
        return session?.status ?? .unknown
    }

    typealias Body = AnyView

    var body: AnyView {
        buildBody()
    }

    @inline(never) func buildBody() -> AnyView {
        #if DEBUG || PERF_SIGNPOST
        let _ = PerfTrace.body("ChatView")
        // `-showPerfChanges YES`: what made the page draw again, in the log (docs/apple/mac.md「Measuring hitches on Mac」).
        let _ = Self.printsChanges ? Self._printChanges() : ()
        #endif
        // Build the page sequentially across `@inline(never)` type-erased stages so an unoptimized Debug build never
        // keeps `chatLifecycle` + `chatActivity` + `chatPresentation` + `chatSurface` + `paneContent` + `chatPane`
        // live on the main thread stack simultaneously (#6735, `MainPagesStackTests`). Every stage wraps the same
        // static SwiftUI view tree in `AnyView`, preserving view identity and state.
        let stage0 = buildSwipeablePanes()
        let stage1 = applyChatSurface(stage0)
        let stage2 = applyChatPresentation(stage1)
        let stage3 = applyChatActivityTasks(stage2)
        let stage4 = applyChatSessionModals(stage3)
        let stage5 = applyChatDetailModals(stage4)
        let stage6 = applyChatEnvironmentAndTasks(stage5)
        let stage7 = applyChatSheetModals(stage6)
        let stage8 = applyChatModeConfirmAlert(stage7)
        let stage9 = applyChatLifecycleObservers(stage8)
        return applyChatPageShell(stage9)
            .modifier(ChatImagePresentation(viewing: $viewingImages, zoom: imageZoom) { [model, key] image in
                model.composerInbox[key, default: []].append(image)
            })
            .stackSegment()
    }

    @inline(never) func buildSwipeablePanes() -> AnyView {
        // An iPad's voice chat with a talking-head avatar: its column beside the conversation (#30533). It reads the call
        // itself and takes no room without one; the iPhone's page is as it was.
        if VoicePlatform.isPad, let voice = model.voice {
            return AnyView(HStack(spacing: Theme.Space.flush) {
                voice.avatarColumn(key: key, top: headerRoom)
                swipeablePanes
            })
        }
        return AnyView(swipeablePanes)
    }

    var questionReadOpening: ChatQuestionReadDisplay.Opening? {
        #if os(iOS)
        scratch.questionReadDisplay.opening(for: shownKey)
        #else
        nil
        #endif
    }

    #if os(iOS)
    var questionReadsHub: ChatQuestionReads? {
        guard pane == .chat, !backgroundActivity else { return nil }
        return model.link(shownKey.group)?.questionReads
    }

    var questionReadRoute: ChatQuestionReadRoute {
        .init(key: shownKey, hub: questionReadsHub?.id, isActive: scenePhase == .active)
    }

    func updateQuestionReads(shown: Bool? = nil) {
        let key = shownKey
        scratch.questionReadDisplay.update(shown: shown, key: key, hub: questionReadsHub, isActive: scenePhase == .active)
        if let layout = scratch.questionReadList?.layout { scratch.observeQuestionReads(layout) }
    }
    #endif

    #if os(iOS)
    /// What Full Page draws (#1609): the loaded lines, oldest first, as the list draws them; where the screen was.
    /// Unsent messages, the live text and the composer are not part of it.
    func fullPageDocument() -> ChatFullPage.Document? {
        let lines = currentLines()
        guard !lines.isEmpty, let environment = fullPage.environment, scratch.listFrame.width > 0 else { return nil }
        let visible = Set(scratch.visibleLines)
        let anchor = scratch.atNewest ? nil : lines.first { visible.contains($0.id) }?.id
        let lastLineID = ChatLines.lastOfChat(lines)?.id
        return ChatFullPage.Document(lines: lines.map { line in .init(id: line.id, view: AnyView(lineView(line, lastLineID: lastLineID))) },
                                     width: scratch.listFrame.width, background: UIColor(Theme.pageBackground),
                                     environment: environment, anchor: anchor, viewport: scratch.listFrame.height)
    }
    #endif

    /// The chat as a flat list of lines (see `ChatLine`): every message of a turn opens its own exchange — the
    /// message, one work line for what the agent did after it, and the agent's last words before the next message.
    /// The chat's lines, rebuilt only when what they come from changed: the store's blocks, the running turn and
    /// which work lines are open. (Every re-render used to walk the whole history again.)
    /// Projected active or historical branch view (#18238).
    var branchProjection: BranchViewProjection {
        let activeItems = store.itemsWithBranchGroups
        let activeFeed = style == .assistant ? ChatLines.drawnFeed(TasksStore.shared.feed(shownKey.sessionID, includeBeforeClear: store.showingEarlierHistory)) : []
        return editBranches.projection(
            activeItems: activeItems,
            activeFeed: activeFeed,
            tailBranches: store.tailBranches,
            key: shownKey
        )
    }

    /// Pending-history signal for U7 anchor resolution: an explicit earlier pre-clear page still unloaded keeps
    /// missing anchors held while the before-clear history view is active.
    nonisolated static func u7PendingHistory(storeHasMore: Bool, beforeClear: Bool, earlierBefore: Int?) -> Bool {
        if beforeClear, earlierBefore != nil { return true }
        return storeHasMore
    }

    func currentLines() -> [ChatLine] {
        #if DEBUG || PERF_SIGNPOST
        ChatBaseline.count("transcriptProjection")
        #endif
        let historyActive = editBranches.viewingHistory || editBranches.activeEdit?.optimisticCutItemID != nil
        let viewingBranchHistory = historyActive && editBranches.isViewingHistory(for: shownKey)
        // Frozen: binary-search the prefix cutoff only when frozen and not in branch history (no array copy).
        let frozenCut: Int? = (!historyActive && frozen != nil)
            ? frozen.map { f in Self.prefixCount(store.items) { ($0.seq, $0.part) <= (f.seq, f.part) } }
            : nil
        let usesPublishedBlocks = !historyActive && !(frozenCut != nil && ((frozenCut ?? 0) < store.items.count || store.isRebuilding))
        let publishedFeedWindow: ChatLines.FeedWindow? = usesPublishedBlocks ? {
            let window = store.blocksWindow
            return ChatLines.feedWindow(
                assistant: style == .assistant,
                viewingBranchHistory: false,
                loadedOnce: window.loadedOnce || window.anchored,
                hasMore: window.hasMore,
                reloadingHistory: store.isReloadingHistory,
                earliestTimestamp: window.earliestTimestamp,
                anchored: window.anchored,
                settledUnanchored: store.unanchoredFeedSettled
            )
        }() : nil
        let unanchoredFeedFlags: ChatScratch.FeedWindowFlags? = usesPublishedBlocks ? nil : ChatScratch.FeedWindowFlags(
            loadedOnce: store.loadedOnce,
            hasMore: store.hasMore,
            reloadingHistory: store.isReloadingHistory,
            anchored: store.anchored,
            settledUnanchored: store.unanchoredFeedSettled
        )
        let u7Conversation = shownKey.sessionID
        let u7BeforeClear = store.showingEarlierHistory && !historyActive
        let u7HasMore = Self.u7PendingHistory(
            storeHasMore: usesPublishedBlocks ? store.blocksWindow.hasMore : store.hasMore,
            beforeClear: u7BeforeClear, earlierBefore: store.earlierBefore
        )
        let u7Error = style == .assistant
            && ((session?.failureReason?.isEmpty == false) || (session?.turnError?.isEmpty == false))
        let u7Settled: Bool = {
            guard style == .assistant else { return false }
            if viewingBranchHistory { return true }
            let ready = store.blocksWindow.anchored || store.anchored || store.unanchoredFeedSettled
            let working = shownRoundActive || status.isActive || store.hasLiveText
                || !store.pending.isEmpty || !store.arriving.isEmpty
            return ready && !working && !store.isRebuilding && !store.isReloadingHistory
        }()
        let holdUnanchoredFeed = publishedFeedWindow?.holdUnanchored ?? false
        let feedRevision: TasksStore.FeedRevision = (style == .assistant && !holdUnanchoredFeed)
            ? TasksStore.shared.feedRevision(for: u7Conversation, includeBeforeClear: store.showingEarlierHistory)
            : .zero
        let feedU7Version = (style == .assistant && !historyActive)
            ? ChatTimelineU7Store.shared.timelineVersion(for: u7Conversation) : 0
        let kids = model.childRows(shownKey)
        let childStamps: [ChatScratch.ChildStamp] = kids.isEmpty ? [] : kids.map {
            ChatScratch.ChildStamp(key: $0.key, rev: $0.rev, state: $0.state, updatedAt: $0.updatedAt)
        }
        let rawModes: [APIClient.ModeChange] = (style == .dev && !viewingBranchHistory && modeChanges?.key == shownKey)
            ? (modeChanges?.changes ?? []) : []
        let modeStamps: [ChatScratch.ModeStamp]
        if rawModes.isEmpty {
            modeStamps = []
        } else if let cut = frozenCut {
            let until = store.items[..<cut].last(where: { $0.ts != nil })?.ts ?? .distantPast
            modeStamps = rawModes.compactMap { $0.at <= until ? ChatScratch.ModeStamp(kind: $0.kind, at: $0.at) : nil }
        } else {
            modeStamps = rawModes.map { ChatScratch.ModeStamp(kind: $0.kind, at: $0.at) }
        }
        let branchStamp = ChatScratch.BranchStamp(
            selectedBranchID: editBranches.selectedBranch?.branchID,
            optimisticCutItemID: editBranches.activeEdit?.optimisticCutItemID,
            viewingHistory: viewingBranchHistory,
            payloadRevision: editBranches.payloadRevision,
            overlayVersion: store.branchOverlayVersion
        )
        #if canImport(PersonaAgentSwitch)
        let engineHistoryKey = (style == .dev && viewing == nil && !backgroundActivity && !historyActive)
            ? EngineHistoryController.historySignature(session?.engineHistory) : ""
        let engineHistoryVersion = engineHistoryKey.isEmpty ? 0 : engineHistory.version
        #else
        let engineHistoryKey = ""
        let engineHistoryVersion = 0
        #endif
        let liveModelState = !viewingBranchHistory && frozen == nil && viewing == nil
        let askedModel = liveModelState ? ModelNames.effectiveRequestedModel(session: session) : nil
        let replyModelAgent = liveModelState ? session?.agent : nil
        let activeModelFallback = liveModelState ? session?.modelFallback : nil
        let reportedModels = liveModelState ? session?.reportedModels : nil
        let transcript = ChatScratch.Transcript(store, frozenCut: frozenCut, usesPublishedBlocks: usesPublishedBlocks)
        let phoneProcess = phoneProcessActive
        #if os(iOS)
        // All three presentations of Background activity can be outside the chat's environment.
        // Use the active phone shell as well as the device opt-in, never the sheet's reading layout.
        let phoneActivity = style == .assistant && shownKey == model.assistantMain && viewing == nil && !historyActive
            && session?.inSpace != true && model.usesPhoneChats && (shell ?? (model.tabRouter as? ShellState))?.phoneChats == true
        #else
        let phoneActivity = false
        #endif
        // The sheet must classify the same silent rounds, without adopting the chat's disclosure state.
        let splitPolicy = phoneActivity && backgroundActivity ? model.timelineFoldPolicy(for: shownKey) : renderedTimelinePolicy
        let rawSubagents = session?.subagents ?? []
        let subagentStamps: [ChatScratch.SubagentStamp] = rawSubagents.isEmpty ? [] : rawSubagents.compactMap { a in
            a.toolUseID.map { ChatScratch.SubagentStamp(toolUseID: $0, running: a.running) }
        }
        let rawWorkflows = session?.workflows ?? []
        let workflowToolUseIDs: [String] = rawWorkflows.isEmpty ? [] : rawWorkflows.compactMap(\.toolUseID)
        let plansRevision = style == .assistant ? TasksStore.shared.plansRevision(for: u7Conversation) : 0
        let pendingInteractionStamps: [ChatScratch.PendingInteractionStamp]
        if style == .assistant {
            let pending = model.interactions(for: shownKey)
            pendingInteractionStamps = pending.isEmpty ? [] : pending.map {
                ChatScratch.PendingInteractionStamp(id: $0.id, toolUseID: $0.toolUseID)
            }
        } else {
            pendingInteractionStamps = []
        }
        let plainMainChat = NativeTemplateStore.shared.plainMainChat && !layout.reading && style == .assistant && !backgroundActivity
        let chipRuns = StyleSpec.current.components == .beautiful
        let parentTasksVersion = viewing == nil ? 0 : model.chat(self.key).version
        let key = ChatScratch.LinesKey(transcript: transcript,
                                       live: viewingBranchHistory ? nil : (frozen == nil ? liveTurnID : frozen?.live),
                                       open: openWork,
                                       runs: openRuns, frozen: historyActive ? nil : frozen,
                                       feedRevision: feedRevision,
                                       phoneProcess: phoneProcess,
                                       phoneActivity: phoneActivity,
                                       usesPublishedBlocks: usesPublishedBlocks,
                                       feedEarliest: publishedFeedWindow?.earliest,
                                       holdUnanchoredFeed: holdUnanchoredFeed,
                                       unanchoredFeedFlags: unanchoredFeedFlags,
                                       storeClearFloorSeq: store.clearFloorSeq,
                                       feedSettled: u7Settled, feedError: u7Error,
                                       feedHasMore: u7HasMore, feedBeforeClear: u7BeforeClear,
                                       feedU7Version: feedU7Version,
                                       streaming: viewingBranchHistory ? false : (drawsLive && (frozen.map { !$0.text.isEmpty } ?? liveShown)),
                                       minimalReplies: minimalReplies,
                                       plainMainChat: plainMainChat,
                                       chipRuns: chipRuns,
                                       sessionWorks: sessionWorks,
                                       parentTasksVersion: parentTasksVersion,
                                       subagents: subagentStamps,
                                       workflowToolUseIDs: workflowToolUseIDs,
                                       day: style == .assistant ? Calendar.current.startOfDay(for: .now) : nil,
                                       supervision: openSupervision, active: viewingBranchHistory ? false : shownRoundActive, background: foldsBackground,
                                       compactBackgroundSources: style == .assistant && shownKey == model.assistantMain && !backgroundActivity,
                                       foldRoutineRelayReplies: foldRoutineRelayReplies, latestReplyNeedsAttention: latestReplyNeedsAttention,
                                       detachBackground: detachBackground,
                                       closeout: viewingBranchHistory ? false : (shownCloseout != nil),
                                       children: childStamps,
                                       modes: modeStamps,
                                       turnChanges: showsTurnChanges, cwd: showsTurnChanges ? (session?.cwd ?? "") : "",
                                       processLayout: messageProcessLayout,
                                       botmuxMode: botmuxMode, botmuxSession: isBotmuxSession, branchStamp: branchStamp,
                                       collaborationRoles: model.collaborationRolesEnabled(for: shownKey),
                                       engineHistoryKey: engineHistoryKey, engineHistoryVersion: engineHistoryVersion,
                                       askedModel: askedModel, replyModelAgent: replyModelAgent,
                                       activeModelFallback: activeModelFallback,
                                       reportedModels: reportedModels,
                                       backgroundFoldStatesVersion: store.backgroundFoldStatesVersion,
                                       plansRevision: plansRevision,
                                       pendingInteractions: pendingInteractionStamps,
                                       timelinePolicyFingerprint: splitPolicy?.fingerprint ?? "",
                                       timelineEntriesVersion: store.timelineEntriesVersion,
                                       feedTimelineEntriesVersion: style == .assistant ? TasksStore.shared.timelineEntriesVersion(for: u7Conversation) : 0)
        let scope = readingScope
        if scratch.linesKey == key, scratch.reading.scope == scope {
            #if DEBUG
            scratch.linesCacheHits &+= 1
            ChatScratch.debugLinesCacheObserver?(shownKey, true, scratch.lines.count)
            #endif
            return scratch.lines
        }
        #if DEBUG
        scratch.linesCacheMisses &+= 1
        #endif
        scratch.childRows = kids
        let branchView = historyActive ? branchProjection : nil
        let items = branchView?.visibleItems ?? store.items
        let cut = branchView != nil ? items.count : (frozenCut ?? items.count)
        let visibleItems = items.prefix(cut)
        let feedWindow: ChatLines.FeedWindow
        if let publishedFeedWindow {
            feedWindow = publishedFeedWindow
        } else {
            feedWindow = ChatLines.feedWindow(
                assistant: style == .assistant,
                viewingBranchHistory: branchView?.viewingHistory == true,
                loadedOnce: store.loadedOnce || store.anchored,
                hasMore: store.hasMore,
                reloadingHistory: store.isReloadingHistory,
                items: visibleItems,
                anchored: store.anchored,
                settledUnanchored: store.unanchoredFeedSettled
            )
        }
        let allFeed: [FeedItem]
        if feedWindow.holdUnanchored {
            allFeed = []
        } else if let branchFeed = branchView?.visibleFeed {
            allFeed = branchFeed
        } else if style == .assistant {
            allFeed = ChatLines.drawnFeed(TasksStore.shared.feed(u7Conversation, includeBeforeClear: store.showingEarlierHistory))
        } else {
            allFeed = []
        }
        let feedEarliest = feedWindow.earliest
        let modes: [APIClient.ModeChange] = modeStamps.isEmpty ? [] : shownModes(until: frozenCut == nil ? nil : items[..<cut].last(where: { $0.ts != nil })?.ts ?? .distantPast)
        var blocks = store.blocks
        if branchView != nil {
            blocks = ChatStore.rebuild(items, settled: nil).blocks
        } else if frozen != nil, cut < items.count || store.isRebuilding {
            blocks = scratch.frozenBlocks(in: store, cut: cut)
        }
        if blocks.isEmpty && allFeed.isEmpty && modes.isEmpty && engineHistoryKey.isEmpty {
            #if canImport(PersonaAgentSwitch)
            scratch.nextEngineWindow = nil
            #endif
            scratch.lines = []
            scratch.reading.commit([], scope: scope, style: style, visible: scratch.visibleLines)
            scratch.planRowIDs = [:]
            scratch.liveReplyBefore = nil
            scratch.cardReplyPlaces = [:]
            scratch.linesKey = key
            scratch.tailWindow = nil
            #if DEBUG
            ChatScratch.debugLinesCacheObserver?(shownKey, false, 0)
            #endif
            return []
        }
        // A long Agent chat just opened: its newest blocks first, the rest once they are on screen (`ChatTailFirst`).
        let tailWindow = ChatTailFirst.window(blocks: blocks.count, firstProjection: !scratch.projectedOnce, conditions: .init(
            agentChat: style == .dev,
            landing: entry != nil,
            plainTranscript: usesPublishedBlocks && frozen == nil && !historyActive,
            aside: viewing != nil || backgroundActivity || readOnlyTranscript,
            earlierEngines: !engineHistoryKey.isEmpty,
            childSessions: !kids.isEmpty,
            unsent: !store.pending.isEmpty || !store.arriving.isEmpty || !(session?.undelivered ?? []).isEmpty
        ))
        scratch.projectedOnce = true
        if let tailWindow { blocks = Array(blocks.suffix(tailWindow.drawn)) }
        let u7Timeline: U7.LiveTimeline? = style == .assistant && branchView == nil
            ? ChatTimelineU7Store.shared.timeline(for: u7Conversation) : nil
        let u7ClearFloorSeq = store.clearFloorSeq ?? (style == .assistant ? TasksStore.shared.feedClearFloorSeq(for: u7Conversation) : nil)
        let u7ClearFloor: Int64? = u7BeforeClear ? 0 : U7.clearFloorInclusive(u7ClearFloorSeq.map(Int64.init))
        let u7AuthoritativeTranscript = !(frozen != nil && cut < items.count)
        let u7Context: ChatLines.U7Context? = style == .assistant
            ? ChatLines.U7Context(
                items: Array(visibleItems), timeline: u7Timeline, settled: u7Settled, error: u7Error,
                hasMore: u7HasMore, clearFloor: u7ClearFloor, beforeClear: u7BeforeClear,
                transcriptAuthoritative: u7AuthoritativeTranscript,
                liveCardIDs: TasksStore.shared.liveOnlyCardIDs(for: u7Conversation),
                stateFeed: TasksStore.shared.feed(u7Conversation)
            )
            : nil
        var builder = lineBuilder
        builder.phoneProcess = phoneProcess
        builder.phoneActivity = phoneActivity
        builder.processLayout = key.processLayout
        builder.collaborationRoles = key.collaborationRoles
        builder.backgroundFoldStates = store.backgroundFoldStates
        builder.activePending = style == .assistant ? pendingBackgroundFold : .none
        builder.timelinePolicy = renderedTimelinePolicy
        builder.timelineEntries = store.timelineEntries
        let evidence = builder.feedEvidence(style == .assistant
                                            ? TasksStore.shared.timelineEntries(for: u7Conversation) : [])
        var seen = model.childIndex.seen
        builder.childPlaces = ChildSessions.places(kids, seen: &seen)
        model.childIndex.seen = seen
        builder.childSessions = Dictionary(kids.map { ($0.key, $0) }, uniquingKeysWith: { _, newer in newer })
        builder.historyComplete = store.loadedOnce && !store.hasMore
        let presentation: ChatLines.Presentation = backgroundActivity && !readOnlyTranscript ? .backgroundActivity : .timeline
        let projection = builder.projection(Self.debugTrim(blocks), live: key.live, streaming: key.streaming,
                                            presentation: presentation, activityPolicy: splitPolicy)
        let feed = projection.feed(allFeed, for: presentation, evidence: evidence)
        var lines = backgroundActivity && !readOnlyTranscript ? projection.activity : projection.timeline
        if plainMainChat {
            // Questions, replies and work needing the owner. Finished patrols and briefings stay in Background activity;
            // a live supervision round, plans, tasks, live cards and errors remain in the main timeline (#17129).
            lines = lines.filter { line in
                switch line.content {
                case .supervision(_, _, let live, _): live
                case .feed(let item): ![FeedItem.Kind.brief, .today, .inboxSuggestion].contains(item.kind)
                default: true
                }
            }
        }
        lines = ModelChanges.mark(lines)
        lines = ModelChanges.markReplyModels(lines, asked: askedModel, replyModelAgent: replyModelAgent,
                                             activeModelFallback: activeModelFallback, stale: !liveModelState,
                                             reportedModels: reportedModels)
        #if os(iOS)
        // An Agent's long finished answers as several rows: one row many screens tall stuttered whenever it was on
        // screen (#4970). Persona's own conversation keeps its boxed answers whole.
        if style == .dev { lines = ChatLines.splitAnswers(lines) }
        #endif
        #if canImport(PersonaAgentSwitch)
        if style == .dev, viewing == nil, !backgroundActivity, branchView == nil {
            if let s = session, !engineHistoryKey.isEmpty {
                let currentState: HistorySourceState = store.historyNotFound ? .unavailable
                    : (store.isLoadingOlder || !store.loadedOnce) ? .loading : .ready(hasMore: store.hasMore)
                let splitOnIOS: Bool
                #if os(iOS)
                splitOnIOS = true
                #else
                splitOnIOS = false
                #endif
                let stitched = engineHistory.stitchedLines(
                    session: s,
                    currentItems: Array(visibleItems),
                    currentState: currentState,
                    liveLines: lines,
                    builder: builder,
                    liveID: key.live,
                    streaming: key.streaming,
                    splitAnswers: splitOnIOS
                )
                lines = stitched.lines
                scratch.nextEngineWindow = stitched.nextWindow
            } else {
                scratch.nextEngineWindow = nil
                lines = EngineHandoffExtract.insertDividers(lines, sourceSessionID: shownKey.sessionID)
            }
        } else {
            scratch.nextEngineWindow = nil
        }
        #endif
        // The permission mode changes the hub recorded (#10297), each at the end of the exchange it happened in; while
        // older history is still to load, one from before the first loaded item waits for it.
        if !key.modes.isEmpty {
            lines = ChatLines.mergeModeChanges(lines, modes, earliest: store.hasMore ? items.lazy.compactMap(\.ts).first ?? .distantFuture : nil)
        }
        if style == .assistant { // docs/assistant/unified-entry.md: the hub's items, quick results, a line for each day
            if backgroundActivity && !readOnlyTranscript {
                lines = ChatLines.quickResults(ChatLines.mergeActivityFeed(lines, feed, earliest: feedEarliest))
            } else {
                // Dispatch links have no instruction list. Keep Persona's hand-offs as their own folded lines instead
                // of hiding them as though a full task card still rendered them (#3711).
                lines = builder.assistantTimeline(lines, feed: feed, earliest: feedEarliest,
                                                  compactBackgroundSources: key.compactBackgroundSources,
                                                  evidence: evidence, streaming: key.streaming, u7: u7Context)
            }
        }
        lines = ChatLines.sourceRuns(lines, compactBackgroundSources: key.compactBackgroundSources)
        // The card in the header says the closeout (#3612): the reply that carried the raw block shows without it.
        if key.closeout { lines = ChatLines.hidingCloseout(lines) }
        if key.minimalReplies, frozen == nil, !historyActive, !scratch.lines.isEmpty,
           scratch.linesKey?.transcript.session == key.transcript.session, scratch.linesKey?.minimalReplies == true,
           let answer = lines.last(where: { if case .row(let r) = $0.content { r.isAnswer } else { false } }),
           !scratch.lines.reversed().contains(where: { $0.id == answer.id }) {
            scratch.revealingReply = (answer.id, .now.addingTimeInterval(Theme.Motion.revealTime))
        }
        scratch.lines = lines
        if !lines.isEmpty, scratch.presentationActive { // #40918
            SDKOperations.chatLinesReady(shownKey, tailWindow?.estimatedLines(drawnLines: lines.count) ?? lines.count)
        }
        scratch.processParents = phoneProcess ? Dictionary(lines.compactMap { line in
            line.processParentID.map { (line.id, $0) }
        }, uniquingKeysWith: { first, _ in first }) : [:]
        scratch.reading.commit(lines, scope: scope, style: style, visible: scratch.readingLines)
        scratch.planRowIDs = Dictionary(lines.compactMap { line in line.plan.map { ($0.callID, line.id) } },
                                        uniquingKeysWith: { _, newer in newer })
        scratch.liveReplyBefore = key.processLayout == nil ? nil : lines.last(where: { $0.liveReplyBefore })?.id
        scratch.cardReplyPlaces = CardReplyPlacement.places(in: lines)
        // Only the newest blocks: their key is not kept, so the next pass builds them all.
        scratch.linesKey = tailWindow == nil ? key : nil
        scratch.tailWindow = tailWindow
        if tailWindow != nil { hydrateTailLater() }
        #if DEBUG
        ChatScratch.debugLinesCacheObserver?(shownKey, false, lines.count)
        #endif
        ChatTrace.shared.note(shownKey, ChatTrace.screen(lines, live: key.minimalReplies ? 0 : store.liveText.count,
                                                         streaming: key.streaming, running: key.live != nil,
                                                         frozen: frozen != nil, withheld: items.count - cut))
        return lines
    }

    /// The list shows only the newest blocks of a chat just opened (`ChatTailFirst`) and they are on screen: the rest
    /// of the chat is built on the next pass. Only the transcript's part of the page reads `linesHydration`.
    func hydrateTail() {
        guard scratch.showsTail else { return }
        linesHydration.round &+= 1
    }

    /// The rest of the chat even if its first rows never report being drawn (the page went to the background first).
    func hydrateTailLater() {
        let scratch = scratch, hydration = linesHydration
        Task { @MainActor in
            try? await Task.sleep(for: ChatTailFirst.fallbackDelay)
            if scratch.showsTail { hydration.round &+= 1 }
        }
    }

    /// This chat's mode changes (`loadModeChanges`); frozen (the user reading back), only those up to `until`, the time
    /// of the last item shown: what came after waits with the rest.
    func shownModes(until: Date?) -> [APIClient.ModeChange] {
        guard style == .dev, let m = modeChanges, m.key == shownKey else { return [] }
        guard let until else { return m.changes }
        return m.changes.filter { $0.at <= until }
    }

    /// The main conversation and the leader conversations fold their background rounds while the hub's switch is on
    /// (docs/apple/ios.md "Background rounds", #6595).
    var foldsBackground: Bool {
        guard style == .assistant, model.backgroundFolded(for: shownKey.group), !shownKey.sessionID.isEmpty else { return false }
        if let main = model.assistantMain?.sessionID, !main.isEmpty, shownKey.sessionID == main { return true }
        return ChatLines.foldsBackground(assistant: true, conversation: shownKey.sessionID,
                                         main: model.assistantMain?.sessionID, on: true,
                                         leaders: Set(model.assistantLeaders))
    }

    /// Server-side timeline policy for the current conversation (independent of local branch-history viewing so
    /// opening/closing an edited message's historical branch never triggers a transcript reload).
    var hubTimelinePolicy: UIPlacementTimelinePolicy? {
        guard !backgroundActivity, style == .assistant else { return nil }
        return model.timelineFoldPolicy(for: shownKey)
    }

    nonisolated static func timelineReloadFingerprint(
        assistant: Bool,
        backgroundActivity: Bool,
        viewingBranchHistory: Bool,
        policy: UIPlacementTimelinePolicy?
    ) -> String {
        guard assistant, !backgroundActivity else { return "" }
        return UIPlacementTimelinePolicy.reloadFingerprint(policy: policy,
                                                           viewingBranchHistory: viewingBranchHistory)
    }

    nonisolated static func timelineRenderedPolicy(
        assistant: Bool,
        backgroundActivity: Bool,
        viewingBranchHistory: Bool,
        policy: UIPlacementTimelinePolicy?
    ) -> UIPlacementTimelinePolicy? {
        guard assistant, !backgroundActivity else { return nil }
        return UIPlacementTimelinePolicy.renderedPolicy(policy: policy, viewingBranchHistory: viewingBranchHistory)
    }

    var latestReplyNeedsAttention: Bool {
        ChatLines.needsReplyAttention(session)
    }

    var foldRoutineRelayReplies: Bool {
        style == .assistant && shownKey == model.assistantMain && model.assistantConfig?.foldRoutineRelayReplies == true
    }

    var detachBackground: Bool {
        style == .assistant && shownKey == model.assistantMain && model.assistantConfig?.mainBackgroundToNotifications == true
    }

    /// A later turn must not make a frozen historical question look like a live one.
    var shownRoundActive: Bool { frozen.map { $0.live != nil } ?? status.isActive }

    /// Completed Agent exchanges show the Changed Files card (never Assistant conversations or subagent views), only while
    /// Settings › Agent › "Changed files after each reply" is on: the hub's switch, off by default and on a hub without it
    /// (#23287). Off, the card is neither built nor counted.
    var showsTurnChanges: Bool {
        style == .dev && session?.assistant == false && viewing == nil && model.link(key.group)?.agentsDisplay.turnChangesOn == true
    }

    var messageProcessLayout: MessageProcessLayout? {
        #if os(iOS)
        guard let projection = model.link(shownKey.group)?.messageProcessProjection else { return nil }
        let layout = MessageProcessLayout(projection, on: HubLink.placementScope)
        return layout == Self.nativeMessageProcessLayout ? nil : layout
        #else
        return nil
        #endif
    }

    static let nativeMessageProcessLayout = MessageProcessLayout(nil, on: .iPhone)

    /// Whether the Changed Files card can open branch review for this session (unobserved live lookup for action closures).
    var canReviewTurnChangesNow: Bool {
        #if os(iOS)
        showsTurnChanges && model.features(key.group).contains("git_review") && !(model.latest(key)?.cwd ?? "").isEmpty
        #else
        false
        #endif
    }

    /// Whether the Changed Files card can open branch review for this session.
    var canReviewTurnChanges: Bool {
        #if os(iOS)
        showsTurnChanges && model.features(key.group).contains("git_review") && !(session?.cwd ?? "").isEmpty
        #else
        false
        #endif
    }

    private var renderedTimelinePolicy: UIPlacementTimelinePolicy? {
        Self.timelineRenderedPolicy(assistant: style == .assistant,
                                    backgroundActivity: backgroundActivity,
                                    viewingBranchHistory: editBranches.viewingHistory,
                                    policy: hubTimelinePolicy)
    }

    private var phoneProcessActive: Bool {
        #if os(iOS)
        let history = editBranches.viewingHistory || editBranches.activeEdit?.optimisticCutItemID != nil
        return ChatLines.usesPhoneProcess(style: style, reading: layout.reading, shellChat: shellChat,
                                          backgroundActivity: backgroundActivity, viewingChild: viewing != nil,
                                          inSpace: session?.inSpace == true, history: history)
        #else
        return false
        #endif
    }

    /// What builds the lines from the blocks, with what is open now.
    var lineBuilder: ChatLines {
        let listedWorkflowCalls = workflowCalls
        let tasks = store.tasks
        var builder = ChatLines(openWork: openWork, openAll: Self.debugOpenAll, openRuns: openRuns,
                  openAllRuns: Self.debugOpenRuns, botmuxMode: botmuxMode, botmuxSession: isBotmuxSession,
                  chipRuns: StyleSpec.current.components == .beautiful,
                  foldsIntoRun: { call in
                      Self.foldsIntoRun(call, listedWorkflowCalls: listedWorkflowCalls, tasks: tasks)
                  }, includeTurnChanges: showsTurnChanges,
                  turnChangesCwd: showsTurnChanges ? session?.cwd : nil,
                  foldSupervision: style == .assistant, foldBackground: foldsBackground,
                  main: shownKey.sessionID == model.assistantMain?.sessionID,
                  foldRoutineRelayReplies: foldRoutineRelayReplies, detachBackground: detachBackground,
                  latestReplyNeedsAttention: latestReplyNeedsAttention,
                  openSupervision: openSupervision, openAllSupervision: Self.debugOpenSupervision, active: shownRoundActive,
                  minimalReplies: minimalReplies, backgroundFoldStates: store.backgroundFoldStates)
        builder.phoneProcess = phoneProcessActive
        return builder
    }

    /// Live pending approval/decision/plan ids for fail-visible active cards and open plans (O(1) indexed plan lookup).
    var pendingBackgroundFold: BackgroundFoldPending {
        var pending = BackgroundFoldPending()
        for interaction in model.interactions(for: shownKey) {
            pending.interactionIDs.insert(interaction.id)
            if let id = interaction.toolUseID, !id.isEmpty { pending.toolUseIDs.insert(id) }
        }
        pending.planIDs = TasksStore.shared.openPlanIDs(for: shownKey.sessionID)
        return pending
    }

    /// Loads every unloaded server background fold member when its group opens.
    func loadBackgroundFolds(in members: [BackgroundFoldMember]) {
        for member in members {
            guard case .serverFold(let fold) = member, store.backgroundFoldStates[fold.id] == nil else { continue }
            let key = shownKey
            Task { _ = await model.expandBackgroundFold(key, fold) }
        }
    }

    /// Opens or closes a background fold group and starts loading its server fold members the first time it opens.
    /// The group's anchor may change when a late card joins at the head, so clear every key of this group and then
    /// write only the current header key when the requested state differs from the policy default.
    func toggleBackgroundGroup(_ id: String, members: [BackgroundFoldMember]) {
        let opening = !isGroupOpen(id, members: members)
        Haptics.tap()
        let keys = ChatLines.groupDisclosureKeys(id: id, members: members)
        let defaultOpen = ChatLines.disclosureDefaultOpen(openAll: Self.debugOpenSupervision,
                                                          timelinePolicy: renderedTimelinePolicy,
                                                          phoneProcess: phoneProcessActive)
        toggleInPlace(pin, id, animation: Theme.Motion.state, closing: !opening) {
            openSupervision.subtract(keys)
            if opening != defaultOpen { openSupervision.insert(id) }
        }
        if opening { loadBackgroundFolds(in: members) }
    }
    func isGroupOpen(_ id: String, members: [BackgroundFoldMember]) -> Bool {
        ChatLines.groupDisclosureOpen(id: id, members: members, open: openSupervision,
                                      openAll: Self.debugOpenSupervision,
                                      timelinePolicy: renderedTimelinePolicy,
                                      phoneProcess: phoneProcessActive)
    }
    func isOpen(_ work: String) -> Bool { lineBuilder.isOpen(work, live: false) }
    func isOpen(_ work: String, live: Bool) -> Bool { lineBuilder.isOpen(work, live: live) }
    /// Opens or folds a work line from wherever it is (including a jump to a step).
    func flipWork(_ id: String) {
        if openWork.contains(id) { openWork.remove(id) } else { openWork.insert(id) }
    }

    func isSupervisionOpen(_ id: String) -> Bool {
        ChatLines.disclosureOpen(id, open: openSupervision, openAll: Self.debugOpenSupervision,
                                 timelinePolicy: renderedTimelinePolicy, phoneProcess: phoneProcessActive)
    }

    /// Jumping inside a record opens its enclosing work disclosure too. No automatic opening on receipt.
    func revealRecord(_ id: String) {
        if let owner = ChatLines.processOwner(of: id, in: scratch.lines), !isOpen(owner) { flipWork(owner) }
        if !isSupervisionOpen(id) { flipSupervision(id) }
    }

    func flipSupervision(_ id: String) {
        if openSupervision.contains(id) { openSupervision.remove(id) } else { openSupervision.insert(id) }
    }

    func isRunOpen(_ id: String) -> Bool { openRuns.contains(id) != Self.debugOpenRuns }
    func runID(holding call: String, group: String, items: [WorkItem]) -> String? {
        lineBuilder.runID(holding: call, group: group, items: items)
    }
    static func foldsIntoRun(_ call: ToolCall, listedWorkflowCalls: Set<String>, tasks: TaskIndex) -> Bool {
        if call.id.hasPrefix(ChildSessions.callPrefix) { return false } // a child session's card stays its own step
        if SubagentCard.isAgent(call) { return false } // its card is a line of its own
        guard let id = call.use.toolUseID else { return true }
        if WorkflowCallCard.staysOut(call, listed: listedWorkflowCalls) { return false } // its run's card (#3436)
        return !tasks.started.contains(id) && tasks.notes[id] == nil
    }

    /// Listed Workflow calls keep their own cards inside opened work summaries, outside chip runs.
    var workflowCalls: Set<String> { Set((session?.workflows ?? []).compactMap(\.toolUseID)) }

    static func foldAPIErrors(_ lines: [ChatLine]) -> [ChatLine] { ChatLines.foldAPIErrors(lines) }

    /// How many leading elements satisfy `pred` (true for a prefix, then false): a binary search.
    static func prefixCount(_ items: [Item], _ pred: (Item) -> Bool) -> Int {
        var lo = 0, hi = items.count
        while lo < hi {
            let mid = (lo + hi) / 2
            if pred(items[mid]) { lo = mid + 1 } else { hi = mid }
        }
        return lo
    }



    /// Whether the conversation on screen is a Persona Assistant conversation, whichever page opened it. The page's
    /// style alone is not the answer: a leader, supervisor or task conversation opened from the Agents page
    /// (`style == .dev`) is still a Persona conversation (`session.assistant`), so it keeps the pick and the remedy
    /// there too.
    var isAssistantConversation: Bool {
        AssistantModelChoice.isAssistantConversation(pageIsAssistant: style == .assistant,
                                                     isMain: key == model.assistantMain,
                                                     sessionAssistant: session?.assistant == true)
    }
    /// Every Persona conversation can keep its own model pick; its remedy and composer open this same sheet.
    var assistantModelPickAvailable: Bool {
        session?.unlisted != true && AssistantModelChoice.pickerAvailable(assistant: isAssistantConversation,
                                             keepsPick: model.keepsConversationModelPick(key.group))
    }
    var openAssistantModel: (() -> Void)? {
        guard assistantModelPickAvailable else { return nil }
        return { showAssistantModel = true }
    }

    /// Every Persona conversation's model-route remedy opens its own picker. The new turn-error code gates this remedy;
    /// the older saved-pick feature gates only the way back, not the choice of a working model.
    var openConversationModel: (() -> Void)? {
        guard isAssistantConversation, session?.unlisted != true else { return nil }
        return { showAssistantModel = true }
    }

    var conversationDefaultRule: AssistantModelChoice.DefaultRule {
        AssistantModelChoice.defaultRule(isMain: key == model.assistantMain,
                                         supervisor: model.isBackgroundSupervisor(key.sessionID),
                                         leader: model.assistantLeaders.contains(key.sessionID), origin: session?.origin)
    }

    /// Persona's last turn ended on a model set-up error the hub named (`turn_error_code`, docs/assistant/onboarding.md 4.4):
    /// the fix to show instead of Claude Code's 「Not logged in」 as an answer. Persona's conversations only, as the web;
    /// the page that opened the conversation does not decide this.
    func turnFix(raw: String? = nil, status: Int? = nil) -> TurnErrorFix? {
        guard isAssistantConversation, session?.unlisted != true else { return nil }
        if let fix = TurnErrorFix(code: session?.turnErrorCode, launcher: session?.launcher) { return fix }
        // A hub that did not code the turn still gets the web's narrow tool-search fallback; any coded kind wins.
        guard session?.turnErrorCode == nil, let raw else { return nil }
        return TurnErrorFix.toolSearch(raw: raw, status: status)
    }

    /// The Model Not Connected card for the line, when it is the turn's error: the last line, an answer or an API error.
    func turnErrorCard(_ line: ChatLine, lastLineID: String?, raw: String?, status: Int? = nil) -> ReadinessCard? {
        // The last line first: the fix reads the whole text (a memo keyed by all of it) for every reply drawn.
        guard lastLineID == line.id, let fix = turnFix(raw: raw, status: status) else { return nil }
        let retry = fix.action == "retry" && !self.status.isActive && session?.canSend == true
        let canDrop = fix.action == "pick_model" && model.keepsConversationModelPick(key.group) && session?.modelPick != nil
        let followsDefault = AssistantModelChoice.followsDefault(isMain: key == model.assistantMain,
                                                                  supervisor: model.isBackgroundSupervisor(key.sessionID),
                                                                  leader: model.assistantLeaders.contains(key.sessionID), origin: session?.origin)
        return ReadinessCard(title: fix.title, detail: fix.detail, tone: .danger,
                             actionTitle: fix.action == "retry" ? (retry ? String(localized: "Retry") : nil) : String(localized: "Fix it"),
                             action: fix.action == "retry" && !retry ? nil : {
                                 switch fix.action {
                                 case "retry":
                                     guard let current = model.latest(key), !current.status.isActive, current.canSend else { return }
                                     model.sendNow(key, text: "继续") // i18n-ignore
                                 case "edit_provider": readinessRoute = .provider(session?.launcher)
                                 case "pick_model": openConversationModel?()
                                 case "connect_model":
                                     let launcher = session?.launcher?.trimmingCharacters(in: .whitespacesAndNewlines)
                                     if let launcher, !launcher.isEmpty {
                                         readinessRoute = .provider(launcher)
                                     } else {
                                         readinessRoute = .providerWizard
                                     }
                                 default: readinessRoute = .providerWizard
                                 }
                             },
                             altTitle: canDrop ? String(localized: followsDefault ? "Follow default" : "Undo pick") : nil,
                             alt: canDrop ? { Task { await model.dropConversationModel(key) } } : nil,
                             details: [raw].compactMap { $0 })
    }

    @ViewBuilder func lineView(_ line: ChatLine, lastLineID: String?) -> some View {
        switch line.content {
        case .supervision(let id, _, let live, let source):
            if let activity = line.supervisionActivity {
                SupervisionActivityCard(activity: activity, parent: shownKey, pinKey: id,
                                        expanded: isSupervisionOpen(id)) {
                    toggleInPlace(pin, id, animation: Theme.Motion.state, closing: isSupervisionOpen(id)) { flipSupervision(id) }
                }
            } else {
                SupervisionRecordLine(live: live, open: isSupervisionOpen(id), source: source, summary: line.backgroundSummary) {
                    Haptics.tap()
                    toggleInPlace(pin, id, animation: Theme.Motion.state, closing: isSupervisionOpen(id)) { flipSupervision(id) }
                }
                .chatPinned(id)
            }
        case .backgroundGroup(let id, let members, let live, let summary):
            BackgroundFoldGroupRow(summary: summary.title, live: live, open: isGroupOpen(id, members: members)) {
                toggleBackgroundGroup(id, members: members)
            } onOpen: {
                loadBackgroundFolds(in: members)
            }
            .chatPinned(id)
        case .backgroundFold(let item):
            let members: [BackgroundFoldMember] = [.serverFold(item)]
            BackgroundFoldGroupRow(summary: BackgroundFoldSummary.make(members: members, live: false).title,
                                   live: false, open: isGroupOpen(line.id, members: members), identifier: "background-fold") {
                toggleBackgroundGroup(line.id, members: members)
            } onOpen: {
                loadBackgroundFolds(in: members)
            }
            .chatPinned(line.id)
        case .backgroundFoldStatus(_, let fold, let notice):
            BackgroundFoldStatusRow(notice: notice) {
                let key = shownKey
                Task { _ = await model.expandBackgroundFold(key, fold) }
            } expand: {
                guard case .more(let nextFrom) = notice else { return }
                let key = shownKey
                Task { _ = await model.expandBackgroundFold(key, fold, continueFrom: nextFrom) }
            }
        case .supervisionInput(let item):
            SupervisionInputLine(item: item)
        case .collaboration(let collaboration):
            CollaborationRoleLine(collaboration: collaboration, parent: shownKey, pinKey: line.id)
        case .row(let r):
            if let activity = line.supervisionActivity {
                SupervisionActivityMessage(activity: activity, parent: shownKey, pinKey: "source-" + line.id)
            } else if r.errorCandidate != nil, let card = turnErrorCard(line, lastLineID: lastLineID, raw: r.errorCandidate?.text) {
                card
            } else if minimalReplies, r.isAnswer {
                rowView(r, isLatest: false, live: true, replyModel: line.replyModel, showsPageShortcuts: line.pageOwnerID == nil)
                    .unfolding(Unfolding(revealing: scratch.revealingReply?.id == line.id
                                         && (scratch.revealingReply?.until ?? .distantPast) > .now))
            } else {
                #if os(iOS)
                if horizontalSizeClass == .regular, r.isAnswer, let answerID = r.answerItem?.id {
                    VStack(alignment: .leading, spacing: 0) {
                        rowView(r, isLatest: false, live: true, showsSource: line.showsSource, hidesPrompt: line.hidesPrompt,
                                compactSourceLabel: line.compactSourceLabel, replyModel: line.replyModel,
                                showsPageShortcuts: line.pageOwnerID == nil)
                        turnSourcesStrip(answerID)
                            .padding(.top, Theme.Space.xs)
                    }
                } else {
                    rowView(r, isLatest: false, live: true, showsSource: line.showsSource, hidesPrompt: line.hidesPrompt,
                            compactSourceLabel: line.compactSourceLabel, replyModel: line.replyModel,
                            showsPageShortcuts: line.pageOwnerID == nil)
                }
                #else
                rowView(r, isLatest: false, live: true, showsSource: line.showsSource, hidesPrompt: line.hidesPrompt,
                        compactSourceLabel: line.compactSourceLabel, replyModel: line.replyModel,
                        showsPageShortcuts: line.pageOwnerID == nil)
                #endif
            }
        case .answerPart(let item, let part, let index, let count):
            VStack(alignment: .leading, spacing: 0) {
                AssistantTextPart(item: item, part: part, index: index, count: count).equatable()
                    .chatMark(index == 0 ? "chat.answer." + item.id : "chat.answer.\(item.id).\(index)")
                if index == count - 1 {
                    #if os(iOS)
                    if horizontalSizeClass == .regular {
                        turnSourcesStrip(item.id)
                    }
                    #endif
                    if let replyModel = line.replyModel { ReplyModelLabel(model: replyModel, itemID: item.id).equatable() }
                    ReplyUsageFooter(item: item)
                }
            }
        case .feed(let item): FeedLine(item: item, group: shownKey.group)
        case .quick(let result): QuickResultCard(result: result)
        case .placeMap(let result): PlaceMapCard(result: result)
        case .day(let date): DayLine(date: date)
        case .modeChange(_, let change): ModeChangeLine(change: change, session: session)
        case .modelChange(_, let from, let to):
            if let names = line.modelNames { ModelChangeDivider(names: names, rawFrom: from, rawTo: to, reason: line.refusalReason) }
        #if canImport(PersonaAgentSwitch)
        case .engineSwitch(_, let handoff, let item, let sourceSessionID):
            EngineSwitchDividerView(
                handoff: handoff,
                item: item,
                sourceKey: SessionKey(group: shownKey.group, machineID: shownKey.machineID, sessionID: sourceSessionID),
                manager: session?.manager ?? model.assistantItemManagers[shownKey] ?? model.namedMachine(shownKey.machineRef)?.manager,
                allowsActions: session.map { !$0.hasSource || $0.canSend } == true
            ).equatable()
        case .engineHistoryNotice(_, let kind):
            EngineHistoryNoticeRow(kind: kind) {
                if case .failed(let sid, _, _) = kind {
                    Task { await engineHistory.retry(sessionID: sid, machineRef: shownKey.machineRef, api: model.api(shownKey.group)) }
                }
            }
        #endif
        case .apiError(let item, let info, let count):
            if let card = turnErrorCard(line, lastLineID: lastLineID, raw: info.raw, status: info.status) {
                card
            } else {
            // Retry only when the error is the last thing, the agent is not working (someone may have retried already) and
            // trying again can help (not a login or a bad request). An exhausted model recovery chain that can send
            // qualifies too (#7824): Retry runs the request again, on the configured model once it is back, even after a
            // refusal the error text alone calls final.
            // Not when the fallback model is missing (#4489): Continue would go to the same model.
            // The exhausted chain's words go on the last error only; an earlier error in the chat is not what they explain.
            APIErrorCard(info: info, count: count, at: item.ts,
                         recovery: ModelFallbackText.exhaustedRecovery(session).flatMap { r in lastLineID == line.id ? r : nil },
                         retry: ModelFallbackText.offersRetry(transient: info.transient, session: session)
                             && !status.isActive && lastLineID == line.id
                             && model.session(key)?.turnErrorCode != ModelFallbackText.unavailableCode
                             ? { model.sendNow(key, text: "继续") } : nil) // i18n-ignore
            }
        case .userImages(_, let items):
            // Close to the bubble below it, like the photos on a message being sent (the list's spacing is 14).
            SentPhotos(images: items.compactMap(\.image)).padding(.bottom, -Theme.Space.s)
        case .work(let id, let items, let live, let start, let end):
            VStack(alignment: .leading, spacing: 0) {
                WorkLine(items: items, live: live, start: start, end: end, open: isOpen(id, live: live), agents: live ? agentsWorking : nil,
                         compaction: live ? model.liveCompaction(key) : nil,
                         retryLabel: live ? assistantRetryLabel : nil,
                         accepting: live && items.isEmpty && sendPhase == .processing && !status.isActive,
                         minimal: minimalReplies, hasRecords: !line.processRecords.isEmpty,
                         openTerminal: live && style == .dev && session?.canTerminal == true ? { openTerminal() } : nil) {
                    toggleWork(id, fromHeader: true)
                }
                .equatable()
                if !live, let replyModel = line.replyModel {
                    ReplyModelLabel(model: replyModel, itemID: nil).equatable()
                }
            }
            .modifier(WorkHeadReport(id: id, moved: workHeadMoved))
        case .workStep(let group, let item, let first):
            Group {
                if let collaboration = line.collaborationTrace {
                    CollaborationTraceRow(collaboration: collaboration, parent: shownKey, first: first)
                } else {
                    WorkStepView(item: item, first: first, plan: line.plan).equatable()
                }
            }
            .unfolding(stepUnfolding(group))
        case .agentOut(_, let call):
            // A card of its own (no rail on the timeline: the line above is shut).
            Group {
                if WorkflowCallCard.isWorkflow(call) { WorkflowCallCard(call: call) } else { SubagentCard(call: call) }
            }
            .background { if !WorkCardSlice.timeline { WorkCardSlice(top: true, bottom: true) } }
        case .agents(let group, let calls, let first, let alone):
            SubagentGrid(calls: calls, first: first, alone: alone)
                .unfolding(alone ? Unfolding() : stepUnfolding(group))
        case .toolRun(let id, let calls, let open, let first):
            ToolRunRow(calls: calls, open: open, first: first) { toggleRun(id) }
                .equatable()
                .unfolding(stepUnfolding(id.components(separatedBy: "/run-")[0])) // a run's id is "<work line>/run-<first call>"
                .modifier(WorkHeadReport(id: id, moved: workHeadMoved))
        case .workEnd(let group, let count, let files):
            if StyleSpec.current.components == .beautiful && !(count == 0 && line.processParentID != nil) {
                // The foot of the open work line's card: the files it changed, then Collapse.
                WorkEndView(count: count, files: files, pinKey: "work-end-" + group) { toggleWork(group, fromHeader: false) }
                    .equatable()
                    .unfolding(stepUnfolding(group))
            } else {
                // The foot of the open work line's card.
                Button { toggleWork(group, fromHeader: false) } label: {
                    HStack(spacing: Theme.Space.sm) {
                        ThemedIcon(Theme.Icon.collapse).font(Theme.Font.labelStrong)
                        if count == 0 && line.processParentID != nil {
                            Text("Collapse steps").lineLimit(1)
                        } else {
                            Text("Collapse \(count) steps [Chat View 608bfc]").lineLimit(1).fixedSize()
                        }
                    }
                    .font(Theme.Font.caption)
                    .foregroundStyle(.secondary)
                    .padding(.leading, WorkCardSlice.contentLeading(typeSize))
                    .padding(.trailing, WorkCardSlice.inset)
                    .padding(.vertical, Theme.Space.m)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background { WorkCardSlice(top: false, bottom: true) }
                    .overlay(alignment: .top) { WorkCardSlice.separator }
                    .contentShape(.rect)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Collapse steps")
                .accessibilityIdentifier("work-fold-bottom")
                .unfolding(stepUnfolding(group))
            }
        case .recaps(_, let items):
            RecapCard(items: items).chatPinned("recap-" + line.id) // where the open recap folds to (`dismissRecap`)
        case .viewed(_, let images):
            ViewedImagesRow(images: images).equatable()
        case .turnChanges(let id, let changes):
            TurnChangesCard(pinKey: id, changes: changes, canReview: canReviewTurnChanges).equatable()
        case .toolViews(_, let views):
            ToolViewAttachmentsRow(views: views, link: $link).equatable()
        }
    }

    #if os(iOS)
    nonisolated struct EarlierFeedRead: Hashable, Sendable {
        var showing: Bool
        var generation: Int
        var retry: Int
    }

    nonisolated struct DirectionMessageLink: Identifiable, Sendable {
        let id: String
        let rows: [ChatRow]
    }

    func linkedDirectionMessage(_ link: DirectionMessageLink) -> some View {
        NavigationStack {
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: Theme.Space.l) {
                        ForEach(link.rows, id: \.id) { row in
                            rowView(row, isLatest: false, live: false).id(row.id)
                        }
                    }
                    .padding(Theme.Space.page)
                }
                .task {
                    await Task.yield()
                    proxy.scrollTo(link.id, anchor: .center)
                }
            }
            .navigationTitle("Linked Message")
            .toolbar { SheetClose { directionLink = nil } }
        }
        .accessibilityIdentifier("direction.history.link")
    }
    #endif



    #if DEBUG
    /// The made-up picture `-showComposerPhoto` attaches: a blue square with a white bar, easy to tell in a screenshot.
    static let debugPhoto: UIImage = UIGraphicsImageRenderer(size: CGSize(width: 240, height: 240)).image { c in
        UIColor.systemBlue.setFill()
        c.fill(CGRect(x: 0, y: 0, width: 240, height: 240))
        UIColor.white.setFill()
        c.fill(CGRect(x: 40, y: 104, width: 160, height: 32))
    }

    /// The list's distance from its newest end by its scroll view, for `probe.chat-rows` (-1: none).
    var listGap: Int {
        return pin.measuredNewestGap.map { Int($0.rounded()) } ?? -1
    }

    /// `probe.chat-rows` (`-probes YES`): what the list has and shows, sampled ten times a second (which lines are on
    /// screen is the list's, written as it scrolls and not observed): the chat must not go blank or move by itself.
    var rowsProbe: some View {
        TimelineView(.periodic(from: .now, by: 0.1)) { _ in
            let order = scratch.lines.map(\.id)
            let index = Dictionary(order.enumerated().map { ($1, $0) }, uniquingKeysWith: { a, _ in a })
            let visible = scratch.visibleLines.filter { index[$0] != nil }.sorted { index[$0]! < index[$1]! }
            let lastShown = order.last.map { scratch.drawnLines.contains($0) } ?? false
            // A work line's header by its own report, the one the pin holds it by: the pin moves the list from inside
            // that report, and the line's own geometry callback missed the move. A header kept in place while a reply
            // streamed under it read as moving 56 pt and back, on screenshots identical to the pixel (#1046).
            Color.clear.frame(width: Theme.Size.line, height: Theme.Size.line)
                .screenProbe("chat-rows", page: style == .assistant ? "assistant" : "agents",
                             ChatRowsShown(items: store.items.count, lines: order.count, visible: visible.count, drawn: scratch.drawnLines.count,
                                           top: visible.first, topY: visible.first.flatMap { scratch.workHeadY[$0] ?? scratch.lineY[$0] }.map { Int($0.rounded()) },
                                           newest: scratch.atNewest, follows: follow.follows,
                                           offset: Int(scratch.scrollY.rounded()), content: Int(scratch.contentHeight.rounded()),
                                           frozen: frozen != nil, ids: order.suffix(4).map { String($0.suffix(16)) },
                                           x: Int(scratch.offsetX.rounded()),
                                           near: follow.near, mode: "\(follow.mode)", arrow: arrowShows, gap: Int(scratch.newestGap.rounded()),
                                           dragging: scratch.userDragging, held: pin.holding, blank: scratch.blankLandings,
                                           glideTaps: scratch.glideTaps, jumpMs: scratch.jumpMs, slips: scratch.jumpSlips,
                                           listGap: listGap, lastShown: lastShown, storedRow: position.viewID(type: String.self) != nil,
                                           newestY: scratch.newestLineSpan.flatMap { $0.id == order.last ? Int($0.minY.rounded()) : nil },
                                           startMends: scratch.startMends,
                                           missingRowMends: scratch.missingRowMends))
        }
    }

    #if DEBUG
    /// `probe.unfold` (`-unfoldTrace YES`): what each open and fold cost (`UnfoldTrace`). Drawn instead of
    /// `probe.chat-rows`, whose ten updates a second were frames of their own in what it measures.
    var unfoldProbe: some View {
        Color.clear.frame(width: Theme.Size.line, height: Theme.Size.line)
            .screenProbe("unfold", page: style == .assistant ? "assistant" : "agents", UnfoldTrace.shared.results)
            .onAppear {
                UnfoldTrace.shared.idle(after: 6)
                UnfoldTrace.shared.newestGap = { [weak pin] in pin?.measuredNewestGap }
                UnfoldTrace.shared.riseTop = { [weak pin] in pin?.riseTop }
            }
    }
    #endif

    /// `-showScrollState YES`: where the list is, for UI tests (`ChatFollowTests`). XCUITest's frames of rows in the
    /// flipped list are wrong; the list itself knows which lines are on screen.
    static let scrollProbe = UserDefaults.standard.bool(forKey: "showScrollState") || scrollProbeVisible
    /// `-showScrollState visible`: the same, readable in a screenshot.
    static let scrollProbeVisible = UserDefaults.standard.string(forKey: "showScrollState") == "visible"

    var scrollState: some View {
        TimelineView(.periodic(from: .now, by: 0.5)) { _ in
            let lines = scratch.lines
            let newest = lines.last?.id ?? ""
            let shown = Set(scratch.visibleLines)
            let lastShown = lines.lastIndex { shown.contains($0.id) }.map { lines.count - 1 - $0 } ?? -1
            let detail = if ChatBaseline.lifecycle {
                "top=\(scratch.reading.top ?? "-") checkpoint=\(scratch.checkpointLine ?? "-") restored=\(scratch.restoredLine ?? "-") "
                    + "restoredVisible=\(scratch.restoredLine.map(scratch.drawnLines.contains) == true ? 1 : 0) projections=\(scratch.checkpointProjections) "
                    + "inactive=\(scratch.inactiveTransitions) latest=\(scratch.latestCheckpoints) saved=\(scratch.savedCheckpoints) assistant=\(style == .assistant ? 1 : 0) "
                    + "key=\(key.machineID)/\(key.sessionID)"
            } else {
                (streamScrollFixture?.handoff.summary.label ?? "") + "key=\(key.machineID)/\(key.sessionID)"
            }
            Text(verbatim: "bottom=\(follow.near ? 1 : 0) follows=\(follow.follows ? 1 : 0) mode=\(follow.mode) frozen=\(frozen == nil ? 0 : 1) arrow=\(arrowShows ? 1 : 0) newestShown=\(shown.contains(newest) ? 1 : 0) behind=\(lastShown) items=\(store.items.count) withheld=\(store.items.count - (frozen.map { f in Self.prefixCount(store.items) { ($0.seq, $0.part) <= (f.seq, f.part) } } ?? store.items.count)) \(detail)")
                .font(Theme.Font.label).opacity(Self.scrollProbeVisible ? 1 : 0.01).allowsHitTesting(false)
                .accessibilityIdentifier("chat.scrollState")
        }
    }
    #endif

    /// Keep the newest-edge control out of both the view and accessibility trees when it is absent (#3027).
    @ViewBuilder var arrowLayer: some View {
        ZStack { jumpArrow }
            .animation(scratch.presentationActive && !(layout.reading && Theme.Motion.reduced) ? Theme.Motion.state : nil,
                       value: arrowShows)
    }

    @ViewBuilder var jumpArrow: some View {
        if arrowShows {
            Button(action: jumpToEnd) {
                ThemedIcon(Theme.Icon.down).font(Theme.Font.bodyStrong).scaledFrame(width: Theme.Size.avatar, height: Theme.Size.avatar)
            }
            .accessibilityLabel("Jump to Latest")
            .themedButton()
            .clipShape(.circle)
            #if os(iOS)
            // The finger is taken by a UIKit view over the button, on touch-down: on a phone, a tap on the button
            // while the list still glided did nothing (`JumpArrowTouch`, #3027).
            .overlay { JumpArrowTouch(action: jumpToEnd) }
            #endif
            .padding(Theme.Space.l)
            .transition(layout.reading ? .opacity : .scale.combined(with: .opacity))
        }
    }

    #if os(iOS)
    /// Keep clear feedback above the composer in the footer's measured height, away from the floating top bar.
    @ViewBuilder var directionClearFooter: some View {
        if style == .assistant, viewing == nil, model.assistantLeaders.contains(key.sessionID),
           let action = model.existingChat(key)?.directionClear {
            DirectionClearStatus(action: action)
                .padding(.horizontal, Theme.Space.page)
        }
        if earlierFeedFailed && store.showingEarlierHistory {
            Button("Retry Earlier Cards") { earlierFeedRequest += 1 }
                .background(floatsComposer ? Theme.pageBackground : .clear)
                .tapTargetHeight()
        }
    }
    #endif

    @ViewBuilder func footerSourceReason(_ s: Session, _ reason: String) -> some View {
        #if os(iOS)
        ViewThatFits(in: .horizontal) {
            HStack(alignment: .center, spacing: Theme.Space.s) {
                Text(reason).foregroundStyle(.secondary).lineLimit(2)
                    .background(floatsComposer ? Theme.pageBackground : .clear)
                    .frame(maxWidth: .infinity, alignment: .leading)
                CodexTakeoverControl(session: s, coordinator: takeoverCoordinator) { adopted in
                    model.adopt(adopted)
                    switchTo(adopted.key)
                }
            }
            VStack(alignment: .leading, spacing: Theme.Space.xs) {
                Text(reason).foregroundStyle(.secondary)
                    .background(floatsComposer ? Theme.pageBackground : .clear)
                CodexTakeoverControl(session: s, coordinator: takeoverCoordinator) { adopted in
                    model.adopt(adopted)
                    switchTo(adopted.key)
                }
            }
        }
        .font(Theme.Font.caption).frame(maxWidth: .infinity, alignment: .leading)
        #else
        Text(reason).font(Theme.Font.caption).foregroundStyle(.secondary).frame(maxWidth: .infinity, alignment: .leading)
        #endif
    }



    @StoredValue("closedRecaps") var closedRecapsData = Data()

    var hidesWorkStepsInLayout: Bool {
        scratch.linesKey?.processLayout?.shows(.workSteps) == false
    }

    #if os(iOS)
    @ViewBuilder var earlierHistoryFooter: some View {
        if style == .assistant, viewing == nil, store.clearFloorSeq != nil,
           !store.hasMore, !store.showingEarlierHistory {
            if store.isLoadingOlder {
                ProgressView().frame(maxWidth: .infinity).flippedBack()
            } else {
                Button("Show Earlier History") { earlierHistoryRequest += 1 }
                    .tapTargetHeight()
                    .frame(maxWidth: .infinity)
                    .flippedBack()
                    .accessibilityIdentifier("direction.history.earlier")
            }
        }
    }
    #endif


    /// Switches the chat to a subagent (nil: back to the main agent); its transcript streams like a session's.
    func view(_ agent: Subagent?) {
        guard agent?.id != viewing?.id else { return }
        invalidateScrollWork()
        entry = nil
        Haptics.tap()
        if viewing != nil { model.unsubscribe(shownKey, by: owner) }
        withAnimation(Theme.Motion.standard) { viewing = agent }
        menu.shows(key, viewing: agent, readOnly: backgroundActivity)
        if agent != nil { model.subscribe(shownKey, by: owner) }
        setFollow { $0.follow() }
        frozen = nil
        scrollToEnd()
    }



    private var overflowLayout: SecondaryLayout<HeaderOverflowPlacement> { SecondaryLayout(model.link(key.group)) }
    private var headerActionLayout: SecondaryLayout<HeaderActionPlacement> { SecondaryLayout(model.link(key.group)) }
    private var chromeLayout: SecondaryLayout<ConversationChromePlacement> { SecondaryLayout(model.link(key.group)) }

    /// ⋯ and its menu, in the open header and in the folded slim bar (#7962): one menu, so an item added to
    /// `moreMenuItems` shows in both. `label` is how each draws the button (the open one in glass, the slim bar's bare).
    func moreMenu<Look: View>(@ViewBuilder label: () -> Look) -> some View {
        #if os(iOS)
        Menu(content: { moreMenuItems }, label: label)
            .labelOnlyMenu()
            .accessibilityLabel("More")
            .accessibilityIdentifier("chat.more")
        #else
        Menu(content: { moreMenuItems }, label: label)
            .labelOnlyMenu()
            .accessibilityLabel("More")
            .accessibilityIdentifier("chat.more")
        #endif
    }

    @ViewBuilder var moreMenuItems: some View {
        // Manual mark as read (#7356): opening the chat left it Unread; this is how it stops being
        if model.manualRead(in: key.group), session?.unlisted != true, session?.state == .unread {
            Button { model.markSeen(key) } label: { Label("Mark as Read", systemImage: Theme.Icon.success).lineLimit(1) }
                .accessibilityIdentifier("chat-mark-read")
        }
        if isBotmuxSession, overflowLayout.isVisible(.botmuxDisplayMode) { BotmuxModePicker(mode: $botmuxMode) }
        #if os(iOS)
        if horizontalSizeClass == .regular {
            if headerShellPlacements.effectiveHeaderVisibility(.find) != .hidden {
                Button { duoExtras.showInChatSearch = true } label: {
                    Label(String(localized: "Find in Chat"), systemImage: Theme.Icon.search)
                }
                .accessibilityIdentifier("chat-find-action")
            }
            if ContextUsage(session) != nil,
               headerShellPlacements.effectiveHeaderVisibility(.contextDetails) != .hidden {
                Button { duoExtras.showContextInspector = true } label: {
                    Label(String(localized: "Context Details [Context Inspector]"), systemImage: Theme.Icon.context)
                }
                .accessibilityIdentifier("chat-context-inspector-action")
            }
            if Self.showsWideWidthToggle(isRegular: horizontalSizeClass == .regular, isPhone: UIDevice.current.userInterfaceIdiom == .phone) {
                Button {
                    withAnimation(Theme.Motion.standard) { wideWidth.toggle() }
                } label: {
                    Label(wideWidth ? String(localized: "Standard Width") : String(localized: "Wide Width"),
                          systemImage: Theme.Icon.expand)
                }
                .accessibilityIdentifier("chat-width-toggle")
            }
        }
        if style == .dev, let host { hostedMenuItems(host) }
        if style == .dev, let session {
            if headerVisibility(.overview) == .more, model.connection.shown == .online {
                Button { overviewUI.openOverview() } label: {
                    Label("Session overview [Session Overview]", systemImage: Theme.Icon.info)
                }
                .accessibilityIdentifier("chat-overview-action")
            }
            // Not the header's to observe: the facts read the machines, links and pins (#10231).
            AgentActionMenuReader(session: session, currentPane: pane, hosted: host != nil, showsSpace: openSpace != nil,
                                  showsLinkedTodo: host?.showsLinkedTodo ?? true,
                                  sides: sides, usesHeaderPlacements: true, handlers: agentMenuHandlers).stackSegment()
            if !session.assistant, !session.unlisted, model.features(session.group).contains(CrossModelReviewWire.sessionReviewFeature) {
                SessionReviewMenu(session: session, interactions: model.interactions(for: key), reviewModel: sessionReview).stackSegment()
            }
        } else if session?.canAttach == true {
            Button { Task { await model.attach(key) } } label: { Label("Attach Live", systemImage: Theme.Icon.link).lineLimit(1) }
        }
        if style == .assistant {
            if status.isActive, session?.canInterrupt == true {
                Button { Task { await model.interrupt(key) } } label: { Label("Interrupt [Composer Buttons f9d193]", systemImage: Theme.Icon.interrupt) }
            }
            if headerActionLayout.isVisible(.screen) {
                ModuleViews(place: .chatMenu, context: .init(recent: computerActivity?.machine, from: key))
            }
            if let s = session {
                Button { UIPasteboard.general.string = s.cwd } label: { Label("Copy Directory", systemImage: Theme.Icon.folder) }
                if s.status.isLive && s.canClose {
                    Button(role: .destructive) { closing = s } label: { Label("Stop and Close Agent…", systemImage: Theme.Icon.end).lineLimit(1) }
                }
                if s.canDelete {
                    Button(role: .destructive) { deleting = s } label: { Label("Delete Chat…", systemImage: Theme.Icon.delete).lineLimit(1) }
                }
                if model.canDeleteAssistantConversation(s) {
                    Button(role: .destructive) {
                        deletingAssistant.requestConfirmation(for: s, canDelete: true)
                    } label: {
                        Label(ConversationDeleteText.menuTitle, systemImage: Theme.Icon.delete).lineLimit(1)
                    }
                    .accessibilityIdentifier("chat-assistant-delete-conversation")
                }
            }
        }
        #else
        legacyMoreMenuItems
        #endif
    }

    #if !os(iOS)
    @ViewBuilder var legacyMoreMenuItems: some View {
            if style == .dev, let host { hostedMenuItems(host) }
            if let s = session, let todo = s.todo,
                TodosLogic.isOnTodosHub(sessionGroup: s.key.group, hubGroup: model.hub?.group) {
                Button {
                    showTodoDetail = true
                } label: {
                    Label(todo.title, systemImage: Theme.Icon.todo)
                }
            }
            if style == .dev {
                if session?.canTerminal == true {
                    Button { openTerminal() } label: { Label("Terminal", systemImage: Theme.Icon.terminal).lineLimit(1) }
                }
                #if os(iOS)
                // Its computer is read only for a session that isn't running: a live chat never watches the machines (P5).
                if let s = session, s.status == .offline || s.status == .unknown { resumeMenuItem(s) }
                #endif
                if pane != .chat {
                    Button { withAnimation(Theme.Motion.standard) { pane = .chat } } label: { Label("Back to Chat", systemImage: SessionPane.chat.symbol) }
                }
                ForEach(panes.filter { $0 == .files || $0 == .git }) { p in
                    Button { withAnimation(Theme.Motion.standard) { pane = p } } label: {
                        Label(paneBadges[p].map { String(localized: "\(p.title) (\($0))") } ?? p.title, systemImage: p.symbol)
                    }
                }
                #if os(iOS)
                if let open = openReview {
                    Button { open(nil) } label: { Label("Review Changes", systemImage: Theme.Icon.reviewChanges).lineLimit(1) }
                }
                #endif
                if let session, !session.assistant, !session.unlisted, model.features(session.group).contains(CrossModelReviewWire.sessionReviewFeature) {
                    SessionReviewMenu(session: session, interactions: model.interactions(for: key), reviewModel: sessionReview)
                }
                if canPreview {
                    Button { previewing = true } label: { Label("Preview", systemImage: Theme.Icon.servedPage).lineLimit(1) }
                        .accessibilityIdentifier("chat-preview")
                }
                if !model.isDemo, let s = session, !s.assistant, !s.unlisted {
                    Button { sharingAgentSession = true } label: { Label("Share", systemImage: Theme.Icon.share).lineLimit(1) }
                        .accessibilityIdentifier("agent-share")
                }
                // The header's status line shows only running subagents: finished, folded and cross-machine ones live in
                // Session Overview's Subagents section (a hosted sheet still keeps its own strip).
                let subagentTotal = session.map { ChildSessions.totalSubagentCount($0, heldChildren: model.childRows(key)) } ?? 0
                if host == nil, subagentTotal > 0 {
                    Button { overviewUI.openOverview(focus: .subagents) } label: {
                        Label(String(localized: "Subagents (\(subagentTotal)) [Session Overview]"), systemImage: Theme.Icon.subagent).lineLimit(1)
                    }
                }
                // Its side sessions (#7944), as the header's chip opens them.
                let sides = self.sides
                if !sides.isEmpty {
                    Button { sideUI.showList = true } label: {
                        Label(SideSessionsSheet.menuTitle(sides.count), systemImage: Theme.Icon.sideSessions).lineLimit(1)
                    }
                    .accessibilityIdentifier("side-sessions-menu")
                }
            }
            if session?.canAttach == true {
                Button { Task { await model.attach(key) } } label: { Label("Attach Live", systemImage: Theme.Icon.link).lineLimit(1) }
            }
            if status.isActive, session?.canInterrupt == true {
                Button { Task { await model.interrupt(key) } } label: { Label("Interrupt [Composer Buttons f9d193]", systemImage: Theme.Icon.interrupt) }
            }
            // By `capabilities.rename` where the node says (a runtime's session, #6294), else a terminal's.
            if style == .dev, let s = session, s.canRename {
                Button { renaming = s } label: { Label("Rename… [Assistant Sidebar ec4cd0]", systemImage: Theme.Icon.edit) }
            }
            if style == .dev, session?.unlisted != true {
                Button { model.toggleMute(key) } label: {
                    Label(model.isMuted(key) ? String(localized: "Unmute [Chat View 3834f9]") : String(localized: "Mute"), systemImage: model.isMuted(key) ? Theme.Icon.unmute : Theme.Icon.mute)
                }
            }
            if headerActionLayout.isVisible(.screen) {
                ModuleViews(place: .chatMenu, context: .init(machine: session?.assistant == true ? nil : key.machineRef,
                                                             recent: computerActivity?.machine, from: key))
            }
            Divider()
            if let s = session {
                if s.canTerminal {
                    Button { UIPasteboard.general.string = "\(s.resumeCommand) \(s.sourceThreadID ?? s.sessionID)" } label: {
                        Label("Copy Resume Command", systemImage: Theme.Icon.copy).lineLimit(1)
                    }
                }
                Button { UIPasteboard.general.string = s.cwd } label: { Label("Copy Directory", systemImage: Theme.Icon.folder) }
                if host == nil, let space = s.spaceKey, let openSpace {
                    Button { openSpace(space) } label: { Label("All Agents in Space", systemImage: Theme.Icon.space) }
                }
                if s.status.isLive && s.canClose { // `capabilities.close` where the node says (#6294), else a terminal's
                    Button(role: .destructive) { closing = s } label: {
                        Label("Stop and Close Agent…", systemImage: Theme.Icon.end).lineLimit(1)
                    }
                }
                if s.canDelete {
                    Button(role: .destructive) { deleting = s } label: {
                        Label("Delete Chat…", systemImage: Theme.Icon.delete).lineLimit(1)
                    }
                }
                if s.assistant, model.canDeleteAssistantConversation(s) {
                    Button(role: .destructive) {
                        deletingAssistant.requestConfirmation(for: s, canDelete: true)
                    } label: {
                        Label(ConversationDeleteText.menuTitle, systemImage: Theme.Icon.delete).lineLimit(1)
                    }
                    .accessibilityIdentifier("chat-assistant-delete-conversation")
                }
            }
    }

    #endif

    @inline(never) func applyChatModeConfirmAlert(_ base: AnyView) -> AnyView {
        base
            // Here, not on the header: a pick from the composer's model menu asks too, and the folded header leaves the tree.
            .alert(modeConfirm.map(modeConfirmTitle) ?? "", isPresented: Binding(get: { modeConfirm != nil }, set: { if !$0 { modeConfirm = nil } }),
                   presenting: modeConfirm) { c in
                Button(modeConfirmAction(c), role: .destructive) { applyMode(c.mode) }
                Button("Cancel", role: .cancel) {}
            } message: { c in
                Text(modeConfirmMessage(c))
            }
            .stackSegment()
    }

    @inline(never) func applyChatMessageMoreDialog(_ base: AnyView) -> AnyView {
        base
        .accessibleConfirmationDialog("This Reply", isPresented: Binding(get: { menu.more != nil }, set: { if !$0 { menu.more = nil } })) {
            if let id = menu.more {
                // A new conversation with what was said up to here (#2137). Opened once the dialog is gone: a navigation
                // made while it is still going away is dropped, and the chat stayed on the original.
                Button("Branch to New Chat") {
                    Task {
                        try? await Task.sleep(for: .milliseconds(400))
                        menu.fork?(id)
                    }
                }
            }
        }
        .stackSegment()
    }

    #if os(iOS)
    /// Minimalist top-left floating Liquid Glass capsule for compact single-screen Agent chats:
    /// 1) Back / Sidebar button,
    /// 2) Offline-only connection status icon button (when `link != .online`, taps open Connection Details),
    /// 3) Optional soft-tinted Files button when the session has workspace files,
    /// 4) `•••` More menu mounting full `moreMenuItems`.
    func agentCompactFloatingTopBar() -> some View {
        let link = model.connection.shown
        let showBack = !hidesBack && !railOpensSidebar
        let hasFiles = panes.contains(.files)
        return ChatSideSessionsHost(parent: key, on: host == nil, ui: sideUI) {
            CompactFloatingTopCapsule {
                if showBack {
                    Button(action: back) {
                        CompactFloatingTopIconLabel(
                            symbol: backSymbol,
                            font: Theme.Font.secondaryStrong
                        )
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(backLabel)
                    .modifier(SidebarButtonID(active: backShowsList))
                    .overlay(alignment: .topTrailing) {
                        if backShowsList { CompactFloatingWaitingDot() }
                    }
                }
                CompactFloatingOfflineStatus(
                    connection: link,
                    id: "chat-top-connection"
                ) {
                    showLink = true
                }
                if hasFiles {
                    CompactFloatingTintedCircleButton(
                        symbol: Theme.Icon.folder,
                        label: SessionPane.files.title,
                        id: "chat-top-files",
                        tint: Theme.Hue.blue
                    ) {
                        withAnimation(Theme.Motion.standard) { pane = .files }
                    }
                }
                moreMenu {
                    CompactFloatingTopIconLabel(symbol: Theme.Icon.more)
                }
                .connectionDetails($showLink)
            }
            .padding(.leading, Theme.Space.m)
            .padding(.top, AssistantTopBar.topInset)
        }
    }

    #endif

    var compactTitleControl: some View {
        Button { Haptics.tap(); showChrome() } label: {
            HStack(spacing: Theme.Space.sm) {
                // Out of reach: the slim bar says so too (the open header's subtitle explains on a tap).
                if model.connection.shown != .online {
                    ProgressView().controlSize(.mini)
                    Text(ConnectionLabel.text(model.connection.shown, hubRestarting: model.hubUpdate?.restarting == true)).lineLimit(1)
                } else {
                    if let s = session {
                        if !s.assistant { AgentMark(s, side: Theme.Size.markXS) } // its agent before its state (#6390)
                        StatusDot(state: s.state, size: 7, waiting: s.waitsInBackground)
                    }
                    Text(compactTitle).lineLimit(1).truncationMode(.tail)
                }
            }
            .animation(Theme.Motion.standard, value: model.connection.shown)
            .font(Theme.Font.captionStrong)
            .padding(.horizontal, Theme.Space.m)
            .scaledFrame(height: Theme.Size.wellXS)
            .background(Theme.Fill.chip, in: .capsule)
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(model.connection.shown != .online ? String(localized: "\(ConnectionLabel.text(model.connection.shown, hubRestarting: model.hubUpdate?.restarting == true)), show title and tags")
                            : String(localized: "\(compactTitle), show title and tags"))
        .accessibilityIdentifier("chat.compactTitle")
        .titleSaysLink() // the slim bar says Connecting… too: the shell's floating pill does not say it again
    }

    /// The chrome folded away: back, the session's name as the open header says it — tap it for everything again,
    /// where it runs included — and the open header's ⋯.
    var compactChrome: some View {
        HStack(spacing: Theme.Space.flush) {
            Button { back() } label: {
                ThemedIcon(backSymbol).font(Theme.Font.secondaryStrong).dynamicTypeSize(...DynamicTypeSize.xxLarge)
                    .scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.tapTarget)
                    .contentShape(.rect) // hit like the ⋯ (#9699)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(backLabel)
            .modifier(SidebarButtonID(active: backShowsList))
            .noBackWhen(hidesBack)
            Spacer(minLength: 0)
            titleMenu(compactTitleControl)
            Spacer(minLength: 0)
            // The open header's ⋯ and its menu (#7962, the user's call; #3719 had left this spot empty). As wide as ‹,
            // so the capsule stays in the middle and no narrower; the open ⋯'s square to hit. Drawn bare like ‹: the
            // bar is 40 pt, no room for the open header's 44 pt glass. The goal, the loop and background work and the
            // mode are in the open header, a tap away.
            #if os(iOS)
            pinnedAgentShortcut(compact: true)
            #endif
            moreMenu {
                ThemedIcon(Theme.Icon.more).font(Theme.Font.secondaryStrong).dynamicTypeSize(...DynamicTypeSize.xxLarge)
                    .scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.tapTarget)
                    .contentShape(.rect)
            }
        }
        .modifier(StatusBarRowMargins(least: Theme.Space.xs))
        .modifier(SlimBarHeight())
    }

    /// A goal, a loop or background work: a small mark each in a hosted header's one row (#3255).
    var hostedMarks: some View {
            HStack(spacing: Theme.Space.flush) {
                if let goal = session?.goal, chromeLayout.isVisible(.goalBar) {
                    Button { Haptics.tap(); showGoal = true } label: {
                        ThemedIcon(Theme.Icon.goal)
                            .font(Theme.Font.labelHeavy)
                            .foregroundStyle(goal.tint)
                            .scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.wellM)
                            .contentShape(.rect)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("Goal, \(goal.statusLabel): \(goal.headline). Tap to view.")
                    .sheet(isPresented: $showGoal) { GoalSheet(goal: goal) }
                }
                if session?.loop != nil || !(session?.background ?? []).isEmpty {
                    Button { Haptics.tap(); overviewUI.openOverview(focus: .background) } label: { activityMark }
                        .buttonStyle(.plain)
                        .scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.wellM)
                        .accessibilityLabel("Loop and background tasks, tap to view")
                }
            }
    }

    #if os(iOS)
    /// The title keeps its native position and Share lives in the More menu. One additional pin fits beside them.
    var pinnedAgentAction: ConversationHeaderPlacement? {
        guard style == .dev, let session, let placements = conversationPlacements else { return nil }
        return placements.entries.lazy.filter { $0.visibility == .pinned }
            .compactMap { ConversationHeaderPlacement(rawValue: $0.id.rawValue) }.first { action in
                switch action {
                case .files: self.panes.contains(.files) && self.pane != .files
                case .rename: session.canRename
                case .terminal: session.canTerminal
                case .overview, .newChat, .share, .knowledge, .find, .contextDetails, .runHistory: false
                }
            }
    }

    @ViewBuilder func pinnedAgentShortcut(compact: Bool) -> some View {
        if let action = pinnedAgentAction {
            switch action {
            case .files, .rename, .terminal:
                let title: LocalizedStringKey = switch action {
                case .files: "Files"
                case .rename: "Rename Agent"
                case .terminal: "Terminal"
                default: ""
                }
                let symbol: String = switch action {
                case .files: SessionPane.files.symbol
                case .rename: Theme.Icon.edit
                case .terminal: Theme.Icon.terminal
                default: ""
                }
                Button {
                    Haptics.tap()
                    switch action {
                    case .files: withAnimation(Theme.Motion.standard) { pane = .files }
                    case .rename: if let session, session.canRename { renaming = session }
                    case .terminal: if session?.canTerminal == true { openTerminal() }
                    default: break
                    }
                } label: {
                    ThemedIcon(symbol)
                        .font(compact ? Theme.Font.secondaryStrong : Theme.Font.heading)
                        .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                        .scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.tapTarget)
                        .contentShape(.rect)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(Text(title))
                .accessibilityIdentifier("chat-pinned-\(action.rawValue)")
            case .overview, .newChat, .share, .knowledge, .find, .contextDetails, .runHistory:
                EmptyView()
            }
        }
    }

    @ViewBuilder func pinnedAgentCapsuleShortcut() -> some View {
        if let action = pinnedAgentAction {
            switch action {
            case .files, .rename, .terminal:
                let title: String = switch action {
                case .files: String(localized: "Files")
                case .rename: String(localized: "Rename Agent")
                case .terminal: String(localized: "Terminal")
                default: ""
                }
                let symbol: String = switch action {
                case .files: SessionPane.files.symbol
                case .rename: Theme.Icon.edit
                case .terminal: Theme.Icon.terminal
                default: ""
                }
                ConversationTopBarCircleButton(
                    symbol: symbol,
                    label: title,
                    id: "chat-pinned-\(action.rawValue)"
                ) {
                    Haptics.tap()
                    switch action {
                    case .files: withAnimation(Theme.Motion.standard) { pane = .files }
                    case .rename: if let session, session.canRename { renaming = session }
                    case .terminal: if session?.canTerminal == true { openTerminal() }
                    default: break
                    }
                }
            case .overview, .newChat, .share, .knowledge, .find, .contextDetails, .runHistory:
                EmptyView()
            }
        }
    }

    /// Unified two-line Agent title control inside `ConversationCapsuleTopBar` (`devChrome` and `sideHeader`).
    func agentCapsuleCenter() -> some View {
        titleMenu(agentCapsuleTitleControl())
    }

    @ViewBuilder func agentCapsuleTitleControl() -> some View {
        let link = model.connection.shown
        if style == .dev, let host, host.agents.count > 1 {
            Menu {
                Section("Switch Agent") {
                    ForEach(host.agents) { s in
                        let agentTitle = s.displayTitle(preferTab: model.prefersHerdrTabName(for: s))
                        Button { if s.key != key { host.select(s.key) } } label: {
                            if s.key == key {
                                Label(agentTitle, systemImage: Theme.Icon.success)
                            } else {
                                Text("\(agentTitle) · \(s.state.label)")
                            }
                        }
                    }
                }
                if link != .online {
                    Button { showLink = true } label: { Label("Connection Details", systemImage: Theme.Icon.info) }
                } else if showsTitleOverview {
                    Button { overviewUI.openOverview() } label: { Label("Session overview [Session Overview]", systemImage: Theme.Icon.info) }
                }
            } label: {
                agentCapsuleTitleLabel(chevron: true)
            }
            .labelOnlyMenu()
            .tint(Color.primary)
            .accessibilityLabel("\(shownTitle), \(host.agents.count) agents, tap to switch")
            .accessibilityIdentifier("chat.title")
            #if DEBUG
            .modifier(UITestSessionProof(session: key.path))
            #endif
            .connectionDetails($showLink)
        } else if showsTitleOverview || link != .online {
            Button {
                Haptics.tap()
                if link != .online { showLink = true } else { overviewUI.openOverview() }
            } label: {
                agentCapsuleTitleLabel(chevron: false)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(link != .online ? String(localized: "\(shownTitle), \(ConnectionLabel.text(link, hubRestarting: model.hubUpdate?.restarting == true)), view connection details") : String(localized: "\(shownTitle), view session info"))
            .accessibilityIdentifier("chat.title")
            #if DEBUG
            .modifier(UITestSessionProof(session: key.path))
            #endif
            .connectionDetails($showLink)
        } else {
            agentCapsuleTitleLabel(chevron: false)
                .accessibilityIdentifier("chat.title")
                #if DEBUG
                .modifier(UITestSessionProof(session: key.path))
                #endif
                .connectionDetails($showLink)
        }
    }

    func agentCapsuleTitleLabel(chevron: Bool) -> some View {
        let link = model.connection.shown
        return ChatAgentCapsuleTitleLabel(shownTitle: shownTitle, chevron: chevron, connection: link) {
            if style == .assistant || session?.assistant == true {
                ConversationTopicsInlineBadge(key: key)
            }
        } subtitle: {
            if link != .online {
                ConnectionLabel(phase: link, compact: true).transition(.opacity)
            } else if style == .dev, let s = session {
                devCapsuleSubtitle(s).transition(.opacity)
            } else if !subtitle.isEmpty {
                Text(subtitle)
                    .font(Theme.Font.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .transition(.opacity)
            }
        }
    }

    func agentCapsuleSidebarButton() -> some View {
        let showBack = !hidesBack && !railOpensSidebar && split?.drawer != true
        return Group {
            if showBack {
                if backShowsList {
                    ConversationTopBarCircleButton(
                        symbol: backSymbol,
                        label: backLabel,
                        size: Theme.Size.wellL,
                        font: Theme.Font.bodyStrong,
                        circleStyle: .glass,
                        action: back
                    )
                    .modifier(SidebarButtonID(active: true))
                    .overlay(alignment: .topTrailing) { SidebarWaitingBadge() }
                }
            }
        }
    }

    func agentCapsuleLeading(includeBack: Bool, compact: Bool) -> some View {
        let showBack = includeBack && !hidesBack && !railOpensSidebar
        return HStack(spacing: Theme.Space.xs) {
            if showBack {
                if backShowsList && split?.drawer == true {
                    AgentCapsuleDrawerFace(key: key, action: back)
                } else if !backShowsList {
                    ConversationTopBarCircleButton(
                        symbol: backSymbol,
                        label: backLabel,
                        size: Theme.Size.wellL,
                        font: Theme.Font.bodyStrong,
                        action: back
                    )
                }
            }
            if includeBack, pane == .chat, let expand = host?.expand {
                ConversationTopBarCircleButton(
                    symbol: Theme.Icon.enlarge,
                    label: String(localized: "Full Screen"),
                    id: "task-detail.fullscreen"
                ) { expand(key) }
            }
            if let s = session, !s.assistant, (!compact || !showBack) {
                CodingAgentAvatar(session: s, side: Theme.Size.well, ringColor: Theme.pageBackground, decorative: true)
            }
        }
    }

    func agentCapsuleTrailing(isCompact: Bool, includePinned: Bool) -> some View {
        HStack(spacing: isCompact ? Theme.Space.xs : Theme.Space.s) {
            if host != nil { hostedMarks }
            if includePinned && pane == .chat { pinnedAgentCapsuleShortcut() }
            if !isCompact && host == nil && pane == .chat && showsTitleOverview && model.connection.shown == .online {
                ConversationTopBarCircleButton(
                    symbol: Theme.Icon.info,
                    label: String(localized: "Session Info"),
                    id: "chat-top-info"
                ) {
                    Haptics.tap()
                    overviewUI.openOverview()
                }
            }
            moreMenu {
                ConversationTopBarCircleLabel(symbol: Theme.Icon.more)
            }
        }
    }
    #endif

    @ViewBuilder func headerRowOne() -> some View {
        #if os(iOS)
        let isCompact = horizontalSizeClass == .compact || pane != .chat
        let standaloneSidebar = showsStandaloneSidebarButton
        ConversationCapsuleTopBar(compact: isCompact) {
            agentCapsuleSidebarButton()
        } leading: {
            agentCapsuleLeading(includeBack: !standaloneSidebar, compact: isCompact)
        } center: {
            agentCapsuleCenter()
        } trailing: {
            agentCapsuleTrailing(isCompact: isCompact, includePinned: true)
        }
        .modifier(StatusBarRowMargins(least: Theme.Space.m))
        // A hosting sheet's grabber is over the row (#3255): it starts below it.
        .padding(.top, host?.closes == true ? Theme.Space.m : AssistantTopBar.topInset)
        .padding(.bottom, Theme.Space.xs)
        #else
        // One container for the row's glass (back, ⋯): drawn together instead of as separate glasses.
        GlassGroup(spacing: Theme.Space.s) {
            HStack(spacing: Theme.Space.s) {
                headerBack
                if pane == .chat, let expand = host?.expand { hostedExpandButton(expand) }
                Spacer(minLength: 0)
                titleButton
                Spacer(minLength: 0)
                // Hosted, the goal and a /loop or background work are small marks here, as in the folded bar:
                // the header stays one row (#3255).
                if host != nil { hostedMarks }
                // Files (a swipe to the left now quotes a message, #1058), the terminal (it comes up from the
                // bottom, TerminalCover) and Git are in ···: one button there (#1205).
                moreMenu {
                    ThemedIcon(Theme.Icon.more).font(Theme.Font.heading).dynamicTypeSize(...DynamicTypeSize.xxLarge).scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.tapTarget)
                        .contentShape(.circle)
                }
                .surface(interactive: true, in: .circle)
            }
        }
        .padding(.horizontal, Theme.Space.l)
        // A hosting sheet's grabber is over the row (#3255): it starts below it.
        .padding(.top, host?.closes == true ? Theme.Space.m : Theme.Space.xxs)
        .padding(.bottom, Theme.Space.sm)
        #endif
    }


    /// The Agents header: back, title (with the state), the terminal and ⋯; under them, when there are any, the other
    /// agents of the space (a menu) and a /loop or background work. It folds into a slim bar as the list scrolls.
    var devChrome: some View {
        ChatSideSessionsHost(parent: key, on: host == nil, ui: sideUI) {
            ChromeHeader(chrome: chrome, allowPhoneStatusBarMark: host == nil, touched: { scratch.lastActivity = .now }) {
                VStack(spacing: 0) {
                    // The bar: its two rows. In a screenshot the banner stands there instead (`ChromeBar`, #9508); the rows
                    // under it stay in screenshots as on screen (#21246).
                    VStack(spacing: 0) {
                        headerRowOne().modifier(StatusBarRowHeight())
                        // Row two, only when there is something for it. Hosted (a task's sheet, #3255) it is one agent's page:
                        // no strip of the space's tabs, and its activity is a mark in row one.
                        let hasActivity = host == nil && (session?.loop != nil || !(session?.background ?? []).isEmpty)
                        let tabs = host == nil && session?.spaceKey != nil
                        let mode = headerModeSession
                        let sides = self.sides
                        if tabs || hasActivity || mode != nil || !sides.isEmpty {
                            headerContextRow(tabs: tabs, activity: hasActivity, mode: mode, sides: sides)
                        }
                    }
                    .modifier(ChromeBar(chrome: chrome) { scratch.lastActivity = .now })
                    // The goal it works toward (docs/integrations/agent-goal.md): a tap shows all of it.
                    if host == nil, let goal = session?.goal, chromeLayout.isVisible(.goalBar) { headerGoal(goal) }
                    if hasWorkflows { headerWorkflows() }
                    // What the agent said of its own work as it stopped (#3612): above the transcript, never inside it.
                    if shownCloseout != nil { headerCloseout() }
                    // The ports it listens on (its dev servers, docs/operations/ports.md): a tap opens the page.
                    if let ports = session?.ports, !ports.isEmpty { headerPorts(ports) }
                    if pane == .chat { headerStatus() }
                }
            } compact: {
                compactChrome.modifier(ChromeBar(chrome: chrome) { scratch.lastActivity = .now })
            }
        }
    }


    /// The header's actions as system toolbar items, for the side column: back on top (a custom one, so it leaves files /
    /// Git for the chat first), then the panes, the terminal and ⋯. Each has a title as well as a symbol: the column
    /// shows the symbol, the overflow menu both. A root picked in the sidebar, with the sidebar folded, has the sidebar's
    /// button there instead (#8603, #11636): the system's Show Sidebar is removed on the roots' column, since iOS drew it
    /// in the bar's title row, which the chat removes, and did not draw it again on a root after a pop.
    @ToolbarContentBuilder var sideBarItems: some ToolbarContent {
        if !hidesBack && !systemBack && !railOpensSidebar && !showsStandaloneSidebarButton {
            ToolbarItem(placement: .topBarLeading) {
                // A hosting sheet's ✕ Close, its pushed page's ‹ Back, the panes' ‹ Back (#2625): as the header's would be;
                // a root's Show Sidebar (`backSymbol`, `backLabel`).
                Button { back() } label: { Label(backLabel, systemImage: backSymbol) }
                    .modifier(SidebarButtonID(active: backShowsList))
            }
        }
        ToolbarItemGroup(placement: .topBarTrailing) {
            ForEach(sideButtons) { p in
                switch p {
                case .chat:
                    Button { withAnimation(Theme.Motion.standard) { pane = .chat } } label: { Label("Chat", systemImage: SessionPane.chat.symbol) }
                case .terminal:
                    Button { Haptics.tap(); openTerminal() } label: { Label("Terminal", systemImage: SessionPane.terminal.symbol).lineLimit(1) }
                default:
                    Button { Haptics.tap(); withAnimation(Theme.Motion.standard) { pane = p } } label: {
                        Label(paneBadges[p].map { String(localized: "\(p.title) (\($0))") } ?? p.title, systemImage: p.symbol)
                    }
                }
            }
            #if os(iOS)
            if pinnedAgentAction == .rename { pinnedAgentShortcut(compact: true) }
            #endif
            Menu { moreMenuItems } label: { Label("More", systemImage: Theme.Icon.more) }
        }
    }

    /// The side column's buttons between Back and ⋯, in order (back to the chat from a pane, the terminal, Git, Files),
    /// as many of them as stand clear of the Duo's tab bar under them (#9837, `TabSwitchLayout.pageButtons`): the leading
    /// ones; ⋯ has every one of them (`moreMenuItems`), so what has no room is still a tap away there.
    var sideButtons: [SessionPane] {
        var all: [SessionPane] = pane != .chat ? [.chat] : []
        #if os(iOS)
        let terminalOnBar = (headerVisibility(.terminal) ?? .pinned) == .pinned
        let filesOnBar = ((pane == .git ? workspaceLayout.choice(.workspaceBrowser) : nil)
                          ?? headerVisibility(.files) ?? .pinned) == .pinned
        let gitOnBar = workspaceLayout.shows(.workspaceGit)
        #else
        let terminalOnBar = true
        let filesOnBar = true
        let gitOnBar = true
        #endif
        if session?.canTerminal == true, terminalOnBar { all.append(.terminal) }
        all += panes.filter { (($0 == .git && gitOnBar) || ($0 == .files && filesOnBar)) && $0 != pane }
        let back = !hidesBack && !railOpensSidebar
        return Array(all.prefix(TabSwitchLayout.pageButtons(all.count, back: back, room: sideColumn?.room)))
    }


    var sideHeader: some View {
        ChatSideSessionsHost(parent: key, on: host == nil, ui: sideUI) {
            VStack(spacing: Theme.Space.xs) {
                if !composerTyping { sideHeaderRows }
            }
            .padding(.horizontal, Theme.Space.m)
            .padding(.top, sideHeaderTopInset + AssistantTopBar.topInset)
            .padding(.bottom, Theme.Space.xs)
            .frame(maxWidth: .infinity)
            .background(alignment: .top) {
                #if os(iOS)
                DuoColumnTopFog(
                    surfaceColor: Theme.pageBackground,
                    solid: composerTyping ? Theme.Space.xs : nil,
                    fade: composerTyping ? Theme.Space.l : Theme.Space.xl,
                    opaqueSolid: !composerTyping,
                    extendsHorizontally: duoExpandedSideEdge != nil
                )
                #else
                // The page's fog from the very top, so messages scrolling up do not show through the title.
                DuoColumnTopFog(surfaceColor: Theme.pageBackground, solid: nil, fade: Theme.Space.l, opaqueSolid: true)
                #endif
            }
            .animation(Theme.Motion.layout, value: composerTyping)
            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { sideHeaderHeight = $0 }
        }
    }

    @ViewBuilder var sideHeaderRows: some View {
        #if os(iOS)
        sideHeaderCapsule()
        #else
        titleButton
        #endif
        let hasActivity = session?.loop != nil || !(session?.background ?? []).isEmpty
        let tabs = host == nil && session?.spaceKey != nil
        let mode = headerModeSession
        let sides = self.sides
        if tabs || hasActivity || mode != nil || !sides.isEmpty { contextRow(tabs: tabs, activity: hasActivity, mode: mode, sides: sides) }
        if let goal = session?.goal, chromeLayout.isVisible(.goalBar) { GoalBar(goal: goal) }
        workflowBar
        closeoutCard
        if let ports = session?.ports, !ports.isEmpty { SessionPortChips(machine: key.machineRef, ports: ports) }
        if pane == .chat {
            if host == nil {
                statusLine
            } else {
                hostedAgentStrip
            }
        }
    }

    /// The header's second row: the space's other agents on the left, taking the width there is, and this agent's /loop
    /// and background work as one pill held at the trailing end (there too without tabs), so neither moves when the
    /// other comes or goes. Its side sessions' chip leads the trailing group while it has any (#7944).
    func contextRow(tabs: Bool, activity: Bool, mode: Session?, sides: SideSessions = SideSessions()) -> some View {
        HStack(spacing: Theme.Space.m) {
            if tabs {
                SiblingTabs(current: key, select: switchTo, closed: closedAgent).frame(maxWidth: .infinity, alignment: .leading)
            } else {
                Spacer(minLength: 0)
            }
            // This agent's own: its /loop and background work, then its permission mode at the very end (under ⋯, #3719),
            // which stays put as the work comes and goes.
            if activity || mode != nil || !sides.isEmpty {
                HStack(spacing: Theme.Space.s) {
                    if !sides.isEmpty { SideSessionsChip(sides: sides) { sideUI.showList = true } }
                    if activity {
                        ActivityChips(loop: session?.loop, background: session?.background ?? []) { overviewUI.openOverview(focus: .background) }
                    }
                    if let mode { HeaderModeButton(session: mode, changing: modeChanging, allowSwitch: headerModeAllowSwitch, pick: requestMode).equatable() }
                }
            }
        }
    }


    /// The open header's ‹. Inside the row's glass container `noBackWhen` does not hide it: the container draws the
    /// button's glass and symbol itself, so a disabled ‹ that did nothing showed on every chat that is a split's first
    /// page: on the Mac (#1337), and on iPad / iPhone Duo open beside the list. The hidden one is an empty spot of its
    /// size, which keeps the title centered.
    @ViewBuilder var headerBack: some View {
        if hidesBack || railOpensSidebar {
            Color.clear.dynamicTypeSize(...DynamicTypeSize.xxLarge).scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.tapTarget)
        } else if backShowsList && split?.drawer == true {
            // The Sidebar layout on a phone (#6332): the chat is the drawer's pick, not a page to go back from. The
            // persona's face opens the drawer, as on the conversation, with how many Agents need the user.
            #if os(iOS)
            ShellPersonaButton(id: "sidebar-drawer-button") { back() }
                .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                .overlay(alignment: .topTrailing) { SidebarWaitingBadge() }
            #else
            headerBackButton
            #endif
        } else if backShowsList {
            // A root picked in the list, with the list closed (#8603): the sidebar's button (`backSymbol`) with how many
            // Agents need the user, as on the main conversation.
            headerBackButton
                .modifier(SidebarButtonID(active: true))
                .overlay(alignment: .topTrailing) { SidebarWaitingBadge() }
        } else {
            headerBackButton
        }
    }

    var headerBackButton: some View {
        Button { back() } label: {
            ThemedIcon(backSymbol).font(Theme.Font.heading).dynamicTypeSize(...DynamicTypeSize.xxLarge).scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.tapTarget)
                .contentShape(.circle)
        }
        .buttonStyle(.plain)
        .surface(interactive: true, in: .circle)
        .accessibilityLabel(backLabel)
    }

    /// A hosting sheet's Full Screen beside its ✕ (#3743): the agent's full page instead of the sheet.
    func hostedExpandButton(_ expand: @escaping (SessionKey) -> Void) -> some View {
        Button { expand(key) } label: {
            ThemedIcon(Theme.Icon.enlarge).font(Theme.Font.heading).dynamicTypeSize(...DynamicTypeSize.xxLarge)
                .scaledFrame(width: Theme.Size.tapTarget, height: Theme.Size.tapTarget)
                .contentShape(.circle)
        }
        .buttonStyle(.plain)
        .surface(interactive: true, in: .circle)
        .accessibilityLabel("Full Screen")
        .accessibilityIdentifier("task-detail.fullscreen")
    }


    @ViewBuilder var sessionTitleControl: some View {
        // Hosted for several agents (a task's): the title's ⌄ switches between them, and has the session's info too.
        // The switch stays while the hub is out of reach (its line then says so, and the menu explains the link).
        if style == .dev, let host, host.agents.count > 1 {
            Menu {
                Section("Switch Agent") {
                    ForEach(host.agents) { s in
                        let agentTitle = s.displayTitle(preferTab: model.prefersHerdrTabName(for: s))
                        Button { if s.key != key { host.select(s.key) } } label: {
                            if s.key == key {
                                Label(agentTitle, systemImage: Theme.Icon.success)
                            } else {
                                Text("\(agentTitle) · \(s.state.label)")
                            }
                        }
                    }
                }
                if model.connection.shown != .online {
                    Button { showLink = true } label: { Label("Connection Details", systemImage: Theme.Icon.info) }
                } else if showsTitleOverview {
                    Button { overviewUI.openOverview() } label: { Label("Session overview [Session Overview]", systemImage: Theme.Icon.info) }
                }
            } label: {
                titleLabel(chevron: true)
            }
            .labelOnlyMenu()
            .tint(Color.primary) // a title, not a button: the menu's accent tint would color it blue
            .accessibilityLabel("\(shownTitle), \(host.agents.count) agents, tap to switch")
            .accessibilityIdentifier("chat.title")
            #if DEBUG
            .modifier(UITestSessionProof(session: key.path))
            #endif
            .connectionDetails($showLink)
        } else {
            infoTitleButton
        }
    }

    /// The title over its second line; `chevron` adds the ⌄ of a title that switches agents.
    func titleLabel(chevron: Bool) -> some View {
        let link = model.connection.shown
        let devSession = style == .dev ? session.flatMap { $0.assistant ? nil : $0 } : nil
        return HStack(spacing: Theme.Space.s) {
            if let s = devSession {
                CodingAgentAvatar(session: s, side: Theme.Size.iconS, ringColor: Theme.pageBackground, decorative: true)
            }
            VStack(alignment: devSession != nil ? .leading : .center, spacing: Theme.Space.xxs) {
                HStack(spacing: Theme.Space.xs) {
                    Text(shownTitle).font(Theme.Font.heading).lineLimit(1).truncationMode(.tail)
                    if style == .assistant || session?.assistant == true {
                        ConversationTopicsInlineBadge(key: key)
                    }
                    if chevron {
                        ThemedIcon(Theme.Icon.expand).font(Theme.Font.labelStrong).foregroundStyle(.secondary)
                    }
                }
                ZStack {
                    if link != .online {
                        ConnectionLabel(phase: link, compact: true).transition(.opacity)
                    } else {
                        HStack(spacing: Theme.Space.xs) {
                            if style == .dev, let s = session { devSubtitle(s) } else { Text(subtitle).lineLimit(1) }
                        }
                        .font(Theme.Font.label)
                        .foregroundStyle(.secondary)
                        .transition(.opacity)
                    }
                }
                .animation(Theme.Motion.standard, value: link)
            }
        }
        // All the room between the round buttons on an iPhone; a readable cap on a wide page.
        .scaledFrame(maxWidth: Theme.Size.headerTitle)
        .contentShape(.rect)
        .titleSaysLink() // the shell's floating pill does not say Connecting… again under this title
    }

    var infoTitleButton: some View {
        let link = model.connection.shown
        return Group {
            if showsTitleOverview || link != .online {
                Button {
                    Haptics.tap()
                    if link != .online { showLink = true } else { overviewUI.openOverview() }
                } label: {
                    titleLabel(chevron: false)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(link != .online ? String(localized: "\(shownTitle), \(ConnectionLabel.text(link, hubRestarting: model.hubUpdate?.restarting == true)), view connection details") : String(localized: "\(shownTitle), view session info"))
            } else {
                titleLabel(chevron: false)
            }
        }
        .accessibilityIdentifier("chat.title")
        #if DEBUG
        .modifier(UITestSessionProof(session: key.path))
        #endif
        .connectionDetails($showLink)
    }

    /// A hosting page's part of ⋯ (#3255): what it is about (the session's own title when the page's differs, the
    /// page's note), its own actions, and the agent in the Agents page, where its space's other agents are.
    @ViewBuilder func hostedMenuItems(_ host: HostedChat) -> some View {
        let own = session?.displayTitle(preferTab: preferHerdrTabName) ?? ""
        let header = [own != title ? own : nil, host.note].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
        if header.isEmpty {
            hostedMenuActions(host)
        } else {
            Section(header) { hostedMenuActions(host) }
        }
        Divider()
    }

    @ViewBuilder func hostedMenuActions(_ host: HostedChat) -> some View {
        host.menu
        Button { host.openInAgents(key) } label: {
            Label("Open in Agents", systemImage: Theme.Icon.agents).lineLimit(1)
        }
    }

    // The header's rows, each made in a function of its own (#24562): unoptimized, the header's builders reserved the
    // stack for every row at once (over 250 KB), the session page's deepest path (`MainPagesStackTests`). What shows,
    // and in which order, is unchanged.

    var showsTitleOverview: Bool {
        #if os(iOS)
        return style != .dev || (headerVisibility(.overview) ?? .pinned) == .pinned
        #else
        return true
        #endif
    }

    #if os(iOS)
    var headerShellPlacements: AppleShellPlacements {
        model.link(key.group)?.headerShellPlacements ?? AppleShellPlacements(scope: HubLink.placementScope)
    }
    var conversationPlacements: UIPlacementProjection? { headerShellPlacements.header }
    var workspaceLayout: SecondaryLayout<FileWorkspacePlacement> { SecondaryLayout(model.link(key.group)) }

    @ViewBuilder func workspaceShortcuts() -> some View {
        let showFiles = !sideBars && pane == .git && panes.contains(.files) && workspaceLayout.choice(.workspaceBrowser) == .pinned
        let showGit = !sideBars && pane != .git && panes.contains(.git) && workspaceLayout.choice(.workspaceGit) == .pinned
        let review = pane == .files && workspaceLayout.choice(.workspaceReview) == .pinned ? openReview : nil
        if showFiles || showGit || review != nil {
            HStack(spacing: Theme.Space.s) {
                if showFiles { workspaceTab(.files) }
                if showGit { workspaceTab(.git) }
                if let review {
                    Button { review(nil) } label: { Label("Review Changes", systemImage: Theme.Icon.reviewChanges) }
                }
            }
            .labelStyle(.iconOnly)
            .padding(.bottom, Theme.Space.s)
        }
    }

    func workspaceTab(_ target: SessionPane) -> some View {
        Button { withAnimation(Theme.Motion.standard) { pane = target } } label: {
            Label(target.title, systemImage: target.symbol)
        }
        .themedButton()
    }

    func headerVisibility(_ action: ConversationHeaderPlacement) -> UIPlacementVisibility? {
        headerShellPlacements.headerVisibility(action)
    }
    #endif

    struct ModeConfirm: Equatable {
        var mode: String
        var kind: SessionModes.Confirmation
    }

    #if os(iOS)
    /// ⋯'s Resume in Terminal, as `Session.terminalResume(on:)` says: there for a stopped Agent, disabled with why where
    /// its computer has no terminal engine, gone otherwise (running, starting, an assistant's, a desktop app's).
    @ViewBuilder func resumeMenuItem(_ s: Session) -> some View {
        let machine = model.machine(s.machineRef)
        switch s.terminalResume(on: machine) {
        case .available:
            Button { resumeInTerminal() } label: { Label("Resume in Terminal", systemImage: Theme.Icon.resume).lineLimit(1) }
                .accessibilityIdentifier("chat-resume-terminal")
        case .noEngine:
            // The reason under the name, written as the mode menu's disabled Allow Everything: two `Text`s and the image
            // (a menu drops a `Label`'s second `Text`, and keeps a `Label`'s icon tinted while the row dims).
            Button {} label: {
                Text("Resume in Terminal")
                Text("No terminal engine on \(machine?.name ?? s.machineID)", comment: "Why Resume in Terminal is off: the computer enables no terminal engine")
                Theme.Icon.image(Theme.Icon.resume)
            }
            .disabled(true)
            .accessibilityIdentifier("chat-resume-terminal")
        case .hidden:
            EmptyView()
        }
    }
    #endif



    /// Quote puts the message over the box as a quote that goes with the next message (#986); Edit replaces the draft
    /// with your old message.
    func bindMenu() {
        menu.shows(key, viewing: viewing, readOnly: backgroundActivity)
        menu.quote = { [model, key] text, id, isUser, part in
            let from = isUser ? String(localized: "Me") : (model.session(key)?.agentLabel ?? "Claude")
            let quote = ContextRef.quote(text, from: from, msg: id, part: part)
            guard let quotes = ContextRef.adding(quote, to: model.composerContexts[key] ?? []) else { return }
            withAnimation(Theme.Motion.reduced ? nil : Theme.Motion.state) { model.composerContexts[key] = quotes }
            model.composerFocus = key // ready to type the reply, as in Telegram
        }
        let putIntoComposer: (String) -> Void = { [model, key] in model.putIntoComposer(key, $0) }
        menu.edit = putIntoComposer
        menu.viewingHistory = { [editBranches, model, key] in editBranches.viewingHistory || model.latest(key)?.unlisted == true }
        let eligibility: (Item, [Item], ChatStore) -> RewindEditEligibility = { [model, key] item, items, chatStore in
            // Sending now (or rewinding) is Working; a message waiting in this phone's outbox is Queued (#22457, the web's rule).
            let localSending = chatStore.pending.contains { $0.state == .sending } || model.rewinding.contains(key)
            let localQueued = chatStore.pending.contains { $0.state == .waiting }
            return RewindEditEligibility.evaluate(
                session: model.session(key),
                item: item,
                items: items,
                viewerRole: "full",
                localSending: localSending,
                localQueued: localQueued
            )
        }
        let eligibilityForItem: (String) -> RewindEditEligibility? = { [model, key] itemID in
            let chatStore = model.chat(key)
            let items = chatStore.items
            guard let item = items.first(where: { $0.id == itemID }) else { return nil }
            return eligibility(item, items, chatStore)
        }
        menu.editEligibility = eligibilityForItem
        #if os(iOS)
        menu.shortcutEligibility = { [model, key] item in
            let chatStore = model.chat(key)
            let items = chatStore.items
            // ChatStore keeps transcript items in sequence order. Search directly for this line.
            var low = items.startIndex
            var high = items.endIndex
            while low < high {
                let middle = low + (high - low) / 2
                if items[middle].seq < item.seq { low = middle + 1 }
                else { high = middle }
            }
            let line = items[low...].prefix { $0.seq == item.seq }
            guard let current = line.first(where: { $0.id == item.id }) else { return nil }
            return eligibility(current, Array(line), chatStore)
        }
        #endif
        menu.editByID = { [model, key, editBranches] itemID, fallbackText in
            let chatStore = model.chat(key)
            let items = chatStore.itemsWithBranchGroups
            guard let session = model.session(key), let item = items.first(where: { $0.id == itemID }),
                  let eligibility = eligibilityForItem(itemID) else {
                putIntoComposer(fallbackText)
                return
            }
            if eligibility.actionLabel == .editAsNew {
                putIntoComposer(fallbackText)
                return
            }
            guard eligibility.actionLabel == .edit else { return }
            guard eligibility.canEditInPlace else {
                let reason = eligibility.blockReason?.localizedLabel ?? String(localized: "Not supported [Rewind Edit]")
                Haptics.attention()
                model.toast = Toast(String(localized: "Can't edit right now (\(reason))."))
                return
            }
            if item.fullSize != nil, let api = model.api(key.group) {
                Task { @MainActor in
                    let full = try? await api.fullItem(key, id: item.id).text
                    let latestItems = model.chat(key).itemsWithBranchGroups
                    editBranches.beginEdit(key: key, item: item, items: latestItems, session: session,
                                           store: model.chat(key), eligibility: eligibility, fullText: full)
                }
            } else {
                editBranches.beginEdit(key: key, item: item, items: items, session: session,
                                       store: chatStore, eligibility: eligibility)
            }
        }
        menu.fork = { [model, key] itemID in
            Task {
                guard let new = await model.fork(key, at: itemID), model.session(key)?.assistant != true else { return }
                switchTo(new) // the Agents chat changes agents in place
            }
        }
        menu.canFork = { [model, key] in model.session(key)?.canFork == true }
        menu.rewind = { [model, key] itemID, text, restore in
            Task { await model.rewind(key, items: model.chat(key).items, at: itemID, text: text, restore: restore) }
        }
        menu.rewindBlock = { [model, key] in
            model.rewinding.contains(key) ? String(localized: "Rewinding") : Rewind.block(model.session(key))
        }
        menu.rewindItemBlock = { [model, key] itemID in
            if model.rewinding.contains(key) { return String(localized: "Rewinding") }
            guard let eligibility = eligibilityForItem(itemID) else { return Rewind.block(model.session(key)) }
            return eligibility.canRewind ? "" : (eligibility.blockReason?.localizedLabel ?? Rewind.block(model.session(key)))
        }
        menu.rewindOffer = { [model, key] in Rewind.offer(model.session(key)) }
        menu.rewindsToPoint = { [model, key] itemID, item in
            guard let session = model.session(key), session.capabilities?.rewindAnyPoint == true else { return nil }
            guard itemID.contains("#"), !itemID.hasPrefix("line"), !model.rewinding.contains(key),
                  let item = item ?? model.chat(key).items.first(where: { $0.id == itemID }) else { return false }
            return RewindPoint.evaluate(session: session, item: item, entry: [item]).canRewind
        }
        menu.session = { [model, key] in model.session(key) }
        menu.items = { [model, key] in model.chat(key).items }
        menu.source = { [model, key] in
            let s = model.session(key)
            return [s?.spaceName, s?.slotLabel].compactMap { $0 }.joined(separator: " › ")
        }
        #if os(iOS)
        // Forward (#3807): the pressed message as a forward, to the picker.
        menu.forward = { [model, key, weak menu = menu] bar in
            guard let menu else { return }
            var draft = Self.forwardDraft(bar, key: key, model: model, menu: menu)
            draft.selects = true
            let placement = model.link(key.group)?.messageShellPlacements.messages
            if placement?.deviceVisibility(of: MessageFooterPlacement.shareImage.id) != nil { draft.share = nil }
            menu.forwarding = draft
        }
        // Select Messages (#9468): the long-press bar's row starts selecting with the pressed message picked; a reply's
        // questions are its turn's messages from the user's side (Include Questions).
        menu.select = { [pick] id in
            let target = Self.pickTargetID(for: id, in: currentLines()) ?? id
            Keyboard.dismiss()
            withAnimation(Theme.Motion.standard) { pick.start(target) }
        }
        menu.selectable = { id in Self.pickTargetID(for: id, in: currentLines()) != nil }
        pick.readQuestions = { [model, key] in PickQuestions.map(model.chat(key).blocks) }
        #endif
    }

}

#if os(iOS)
/// Compact persona face drawer trigger inside an Agent chat's capsule top bar; delegates to `ShellPersonaButton`.
private struct AgentCapsuleDrawerFace: View {
    let key: SessionKey
    let action: () -> Void

    var body: some View {
        ShellPersonaButton.capsule(
            id: "sidebar-drawer-button",
            key: key,
            machineID: key.machineID,
            action: action
        )
        .overlay(alignment: .topTrailing) { SidebarWaitingBadge() }
    }
}
#endif
