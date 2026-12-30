import Foundation
import Observation

/// Opening a long Agent chat draws its newest blocks first. The first projection of a chat page builds the lines of
/// only its newest `drawnBlocks` blocks; the rest is built once those rows are on screen (`ChatView.hydrateTail`), on
/// the next pass. Building every line of a long transcript (hundreds of lines, each folded, split and marked) before
/// the first frame held the main thread for the whole switch to the chat, and the list's newest end is all that frame
/// shows: the flipped list puts older rows past its far end, so the rows on screen do not move when the rest arrives.
nonisolated enum ChatTailFirst {
    /// The newest blocks drawn first. A block is a turn (a message, its work and its answer) or a row of its own: this
    /// fills several screens.
    static let drawnBlocks = 20
    /// A transcript of up to this many blocks is built whole at once.
    static let wholeUpTo = 48
    /// When the rest is built if the first rows never report being drawn (the page went to the background first).
    static let fallbackDelay: Duration = .milliseconds(250)

    /// The newest blocks drawn of how many.
    nonisolated struct Window: Equatable, Sendable {
        var total: Int
        var drawn: Int

        /// The whole transcript's lines estimated from those of its newest blocks, for the size telemetry reports of the
        /// chat opened (`lines_bucket`), which the lines drawn first would understate.
        func estimatedLines(drawnLines: Int) -> Int {
            guard drawn > 0, total > drawn else { return drawnLines }
            return max(drawnLines, Int((Double(drawnLines) * Double(total) / Double(drawn)).rounded()))
        }
    }

    /// What the first projection of a page knows about the chat. Only a plain Agent chat opened at its newest end
    /// draws its newest blocks first: never one that lands elsewhere (a saved place, a message, a card, its latest
    /// answer), holds history still or shows a branch, a subagent, a read-only transcript or its background activity,
    /// stitches earlier engines' transcripts in, places child sessions or unsent messages among its lines, nor
    /// Persona's own conversation, whose cards are placed by time across all of it.
    nonisolated struct Conditions: Equatable, Sendable {
        var agentChat = true
        var landing = false
        var plainTranscript = true
        var aside = false
        var earlierEngines = false
        var childSessions = false
        var unsent = false

        var eligible: Bool {
            agentChat && !landing && plainTranscript && !aside && !earlierEngines && !childSessions && !unsent
        }
    }

    /// The newest blocks to draw first, or nil to build them all: only for the first projection of a page.
    static func window(blocks: Int, firstProjection: Bool, conditions: Conditions) -> Window? {
        guard firstProjection, conditions.eligible, blocks > wholeUpTo else { return nil }
        return Window(total: blocks, drawn: drawnBlocks)
    }

    /// Changed to build the rest of the chat: the transcript's list reads it, so only that part of the page is
    /// evaluated again.
    @MainActor @Observable final class Hydration {
        var round = 0
    }
}
