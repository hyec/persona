import Foundation
import PersonaKit
import PersonaWire
import SwiftUI
import Testing
import UIKit
@testable import Persona

/// Regressions behind slow frames while scrolling long chats and loading older history, and behind the main thread
/// being held while a chat opens: work that grew with the whole transcript on each projection, each visibility change
/// of the list or each update of the chat's header. Each test pins the cheaper path to the result of the old one.
@MainActor
struct ChatScrollSwitchPerfTests {
    private static let start = Date(timeIntervalSince1970: 1_700_000_000)

    private func item(_ seq: Int, part: Int = 0, role: String, kind: ItemKind = .text, text: String?,
                      toolUseID: String? = nil, isError: Bool? = nil) -> Item {
        Item(id: "\(seq)#\(part)", seq: seq, ts: Self.start.addingTimeInterval(TimeInterval(seq)), role: role, kind: kind,
             text: text, toolUseID: toolUseID, toolName: nil, toolInput: nil, isError: isError, image: nil)
    }

    /// A deterministic generator, so a failure names inputs that fail again.
    private struct Seeded: RandomNumberGenerator {
        var state: UInt64
        mutating func next() -> UInt64 {
            state &+= 0x9E37_79B9_7F4A_7C15
            var z = state
            z = (z ^ (z >> 30)) &* 0xBF58_476D_1CE4_E5B9
            z = (z ^ (z >> 27)) &* 0x94D0_49BB_1331_11EB
            return z ^ (z >> 31)
        }
    }

    /// Texts with white space of every kind the trimming knew, at either end or alone, and long ones.
    private static let blankCorpus: [String] = [
        "", " ", "\n", "\t \r\n", "\u{00A0}", "\u{3000}", "\u{2028}\u{2029}", "\u{0085}", "\u{200A}\u{202F}\u{205F}",
        "a", " a ", "\n\nword\n", "\u{3000}x", "e\u{0301}", "\u{200B}", "🙂", String(repeating: " ", count: 5000),
        String(repeating: " ", count: 5000) + ".", String(repeating: "long words ", count: 2000),
    ]

    // MARK: Missing-row detection reads no message whole

    @Test func visibleTextAnswersAsTrimmingDid() {
        #expect(!VisibleText.any(nil))
        for text in Self.blankCorpus {
            #expect(VisibleText.any(text) == !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty, "\(text.debugDescription)")
        }
    }

    @Test func blankRepliesStillExpectNoBoxInAgentChats() {
        let blank = ChatStackRow.line(.row(.assistant(item(1, role: "assistant", text: " \n\u{3000}"))))
        let words = ChatStackRow.line(.row(.assistant(item(2, role: "assistant", text: "\nDone.\n"))))
        let emptyInput = ChatStackRow.line(.row(.user(item(3, role: "user", text: "\t"))))
        let input = ChatStackRow.line(.row(.user(item(4, role: "user", text: " Go on "))))
        #expect(!blank.expectsVisibleBox(assistantStyle: false))
        #expect(blank.expectsVisibleBox(assistantStyle: true))
        #expect(words.expectsVisibleBox(assistantStyle: false))
        #expect(!emptyInput.expectsVisibleBox(assistantStyle: false))
        #expect(input.expectsVisibleBox(assistantStyle: false))
    }

    // MARK: The projection asks only possible API errors to be parsed

    @Test func apiErrorPrefilterAgreesWithTheParser() {
        let corpus: [String] = [
            "API Error: 529 {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\"}}",
            "  \n API Error: 429 rate limit exceeded",
            "API 错误：500 服务暂时不可用", // i18n-ignore: the hub's notice as it writes it
            "\u{3000}API 错误：timeout", // i18n-ignore: the hub's notice as it writes it
            "This conversation was compacted natively by Claude; its compaction is sealed to that account.",
            "  THIS CONVERSATION WAS COMPACTED NATIVELY BY another runtime. The compaction is sealed to that account.",
            "this conversation was compacted natively by x",
            "The answer mentions API Error: in passing.",
            "API Error", "API error: lower case", "", "   ",
            String(repeating: "A long reply about the build. ", count: 4000),
            String(repeating: "\n", count: 300) + "API Error: 500 after many blank lines",
        ] + Self.blankCorpus
        for text in corpus {
            #expect(ChatLines.apiError(text) == APIErrorInfo.parse(text), "\(text.prefix(60).debugDescription)")
            if APIErrorInfo.parse(text) != nil { #expect(ChatLines.mayBeAPIError(text)) }
        }
        #expect(ChatLines.apiError(nil) == nil)
        #expect(!ChatLines.mayBeAPIError(String(repeating: "A long reply about the build. ", count: 4000)))
    }

    // MARK: Each quiet round finds the input after it by binary search

    @Test func nextInputIndexFindsWhatALinearScanFinds() {
        var rng = Seeded(state: 7)
        let kinds: [ItemKind] = [.text, .image, .toolUse, .toolResult]
        for _ in 0..<40 {
            let count = Int.random(in: 0...60, using: &rng)
            let all = (0..<count).map { _ in
                item(Int.random(in: 0..<30, using: &rng), part: Int.random(in: 0..<3, using: &rng),
                     role: Bool.random(using: &rng) ? "user" : "assistant", kind: kinds.randomElement(using: &rng)!,
                     text: "x", toolUseID: Bool.random(using: &rng) ? nil : "call")
            }
            let index = ChatLines.NextInputIndex(all)
            for seq in -1...31 {
                for part in 0...3 {
                    let scan = all.first { ($0.seq, $0.part) > (seq, part) && $0.isUserInput }
                    #expect(index.first(after: (seq: seq, part: part))?.id == scan?.id)
                    #expect(index.first(after: (seq: seq, part: part))?.seq == scan?.seq)
                }
            }
        }
    }

    // MARK: Long answers are cut once, however many a chat holds

    private func longAnswer(_ n: Int) -> String {
        (0..<120).map { "Paragraph \($0) of answer \(n): the build ran, the tests passed and the notes are below." }
            .joined(separator: "\n\n")
    }

    @Test func longAnswersAreSplitOnceEvenPastTheOldMemoLimit() throws {
        let marker = "split-once-\(UUID().uuidString)\n\n"
        let lines = (0..<150).map { n in ChatLine.row(.assistant(item(1000 + n, role: "assistant", text: marker + longAnswer(n)))) }
        AnswerPartMemo.splitLog.withLock { $0 = AnswerPartMemo.SplitLog(prefix: marker) }
        defer { AnswerPartMemo.splitLog.withLock { $0 = nil } }

        let first = ChatLines.splitAnswers(lines)
        let afterFirst = AnswerPartMemo.splitLog.withLock { $0?.count ?? -1 }
        let second = ChatLines.splitAnswers(lines)
        let afterSecond = AnswerPartMemo.splitLog.withLock { $0?.count ?? -1 }

        #expect(AnswerPartMemo.capacity >= 1_000)
        #expect(first.count > lines.count, "the answers are long enough to be cut into parts")
        #expect(afterFirst == lines.count, "each answer is split once")
        #expect(afterSecond == afterFirst, "a second projection of the same answers splits none of them again")
        #expect(first.map(\.id) == second.map(\.id))
    }

    // MARK: Formal replies are told apart from the ends of their text

    private func formalReference(_ raw: String, fullSize: Bool) -> Bool {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if text.hasSuffix("（正在重试）") { return false } // i18n-ignore: transcript marker
        let bare = text.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: ".。!！ ")) // i18n-ignore: punctuation
        return fullSize || !["no response requested", "(no content)", "no content", "[no content]"].contains(bare)
    }

    @Test func formalWordsMatchTheTrimmingTest() {
        let corpus: [String] = [
            "No content.", "  (No Content)!! ", "[no content]", "no response requested。", "NO RESPONSE REQUESTED\n", // i18n-ignore: punctuation
            "no content" + String(repeating: ".", count: 40), String(repeating: "!", count: 30) + "No content",
            "no contents", "no content please", "ｎo content", "No content x x x x x x x x x x x x",
            "Working on it（正在重试）", "Working on it（正在重试）\n \u{3000}", "（正在重试）", // i18n-ignore: transcript marker
            "The fix is in（正在重试） and more", "Here is the summary of the change.", // i18n-ignore: transcript marker
            String(repeating: "A long finished reply. ", count: 3000),
        ] + Self.blankCorpus
        for text in corpus {
            for fullSize in [false, true] {
                #expect(Supervision.formalWords(text, fullSize: fullSize) == formalReference(text, fullSize: fullSize),
                        "\(text.prefix(60).debugDescription) fullSize=\(fullSize)")
            }
        }
    }

    // MARK: Card sources are looked for at the end of a message only

    @Test func cardSourceNeedsItsClosingTagAtTheEnd() throws {
        let marked = "Done\n<persona-action view=\"todo\" action=\"done\">{\"values\":{\"id\":\"1\"}}</persona-action>\n \t"
        let parsed = try #require(AssistantActionSource.parse(marked))
        #expect(parsed.view == "todo" && parsed.action == "done" && parsed.values == ["id": "1"] && parsed.text == "Done")
        #expect(AssistantActionSource.endsWithClosingTag(marked))
        let after = marked + "and then more words"
        #expect(!AssistantActionSource.endsWithClosingTag(after))
        #expect(AssistantActionSource.parse(after) == nil)
        #expect(!AssistantActionSource.endsWithClosingTag(String(repeating: "Just a message. ", count: 5000)))
        #expect(AssistantActionSource.parse("") == nil)
        #expect(!AssistantActionSource.endsWithClosingTag("</persona-action"))
    }

    // MARK: Receipts are decoded once per text

    @Test func receiptsReadTheSameDecodedOrLarge() {
        let json = #"{"visibility":"quiet","background":true}"#
        let result = item(9, part: 1, role: "user", kind: .toolResult, text: json, toolUseID: "call-1")
        #expect(Supervision.receipt(result)?["visibility"]?.string == "quiet")
        #expect(Supervision.receipt(result)?["background"]?.bool == true)
        let large = #"{"visibility":"loud","pad":""# + String(repeating: "x", count: 70_000) + #""}"#
        #expect(Supervision.receipt(item(10, role: "user", kind: .toolResult, text: large))?["visibility"]?.string == "loud")
        #expect(Supervision.receipt(item(11, role: "user", kind: .toolResult, text: "not json")) == nil)
        #expect(Supervision.receipt(item(12, role: "user", kind: .toolResult, text: json, isError: true)) == nil)
    }

    // MARK: Opening a long Agent chat draws its newest blocks first

    @Test func onlyAPlainLongAgentChatOpensWithItsNewestBlocks() {
        let long = ChatTailFirst.wholeUpTo + 40
        #expect(ChatTailFirst.window(blocks: long, firstProjection: true, conditions: .init())
                == ChatTailFirst.Window(total: long, drawn: ChatTailFirst.drawnBlocks))
        #expect(ChatTailFirst.window(blocks: ChatTailFirst.wholeUpTo, firstProjection: true, conditions: .init()) == nil)
        #expect(ChatTailFirst.window(blocks: long, firstProjection: false, conditions: .init()) == nil)
        let others: [ChatTailFirst.Conditions] = [
            .init(agentChat: false), .init(landing: true), .init(plainTranscript: false), .init(aside: true),
            .init(earlierEngines: true), .init(childSessions: true), .init(unsent: true),
        ]
        for conditions in others {
            #expect(ChatTailFirst.window(blocks: long, firstProjection: true, conditions: conditions) == nil, "\(conditions)")
        }
        #expect(ChatTailFirst.Window(total: 100, drawn: 20).estimatedLines(drawnLines: 60) == 300)
        #expect(ChatTailFirst.Window(total: 20, drawn: 20).estimatedLines(drawnLines: 60) == 60)
    }

    @Test func theNewestBlocksDrawTheRowsTheWholeChatEndsWith() throws {
        var items: [Item] = []
        for turn in 0..<(ChatTailFirst.wholeUpTo + 30) {
            items.append(item(turn * 2, role: "user", text: "Question \(turn)"))
            items.append(item(turn * 2 + 1, role: "assistant", text: "Answer \(turn)"))
        }
        let blocks = ChatStore.rebuild(items, settled: nil).blocks
        let window = ChatTailFirst.window(blocks: blocks.count, firstProjection: true, conditions: .init())
        let drawn = try #require(window)
        let builder = ChatLines(openWork: [])
        let whole = builder.build(blocks, live: nil)
        let newest = builder.build(Array(blocks.suffix(drawn.drawn)), live: nil)
        #expect(!newest.isEmpty && newest.count < whole.count)
        #expect(whole.suffix(newest.count).map(\.id) == newest.map(\.id), "the rows on screen first are the chat's last rows")
    }

    @Test func theChatPageBuildsTheRestOnceTheNewestRowsAreDrawn() throws {
        let dir = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .appending(path: "Persona/Views/Chat")
        let chat = try String(contentsOf: dir.appending(path: "ChatView.swift"), encoding: .utf8)
        let scroll = try String(contentsOf: dir.appending(path: "ChatTranscriptScroll.swift"), encoding: .utf8)
        #expect(chat.contains("let tailWindow = ChatTailFirst.window(blocks: blocks.count, firstProjection: !scratch.projectedOnce"))
        #expect(chat.contains("scratch.linesKey = tailWindow == nil ? key : nil"),
                "the newest blocks' key is never kept: the next pass builds the whole chat")
        #expect(scroll.contains("_ = linesHydration.round"), "the transcript's list reads the hydration it waits for")
        #expect(scroll.contains("hydrateTail() // the newest blocks are on screen"))
    }

    // MARK: The status-bar mark is measured once per look, not per header update or chat opened

    @Test func captureMarkIsMeasuredOncePerLook() {
        var env = EnvironmentValues()
        env.colorScheme = .light
        env.legibilityWeight = .bold
        env.layoutDirection = .rightToLeft
        let look = PhoneCaptureMarkLook(style: .dark, environment: env)
        var measured = 0
        let first = PhoneCaptureMarkSizes.size(for: look) { measured += 1; return CGSize(width: 120, height: 18) }
        let again = PhoneCaptureMarkSizes.size(for: look) { measured += 1; return CGSize(width: 1, height: 1) }
        #expect(first == CGSize(width: 120, height: 18) && again == first)
        #expect(measured == 1)

        env.colorScheme = .dark
        let unusable = PhoneCaptureMarkLook(style: .light, environment: env)
        var tries = 0
        _ = PhoneCaptureMarkSizes.size(for: unusable) { tries += 1; return .zero }
        let later = PhoneCaptureMarkSizes.size(for: unusable) { tries += 1; return CGSize(width: 90, height: 16) }
        #expect(tries == 2, "a size that came out empty is measured again")
        #expect(later == CGSize(width: 90, height: 16))
        #expect(PhoneCaptureMarkLook(style: .dark, environment: env) != look)
    }

    @Test func captureMarkRebuildsOnlyForANewLookAndIsNoScreenOfItsOwn() throws {
        #expect(SDKTelemetry.helperControllers.contains("PhoneCaptureMarkController"))
        let file = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .appending(path: "Persona/DesignSystem/ScreenshotBanner.swift")
        let source = try String(contentsOf: file, encoding: .utf8)
        let render = try #require(source.range(of: "    private func render() {"))
        let body = String(source[render.lowerBound...].prefix(2_000))
        let guardLook = try #require(body.range(of: "guard markLook != self.markLook else { return }"))
        let rebuild = try #require(body.range(of: "markHost.rootView = AnyView("))
        let measure = try #require(body.range(of: "PhoneCaptureMarkSizes.size(for: markLook)"))
        #expect(guardLook.lowerBound < rebuild.lowerBound && rebuild.lowerBound < measure.lowerBound,
                "the mark is rebuilt and measured only after its look changed")
        #expect(!body.contains("let fit = markHost.sizeThatFits"), "never measured on every update")
    }
}
