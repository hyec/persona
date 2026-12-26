import Foundation
import SwiftUI
import Testing
import UIKit
@testable import Persona

@MainActor
struct UserBubbleGutterLayoutTests {
    @Test func layoutFramesKeepBubbleWidthAndHeightInvariantWithOrWithoutMark() {
        let width: CGFloat = 358
        let shortBubble = CGSize(width: 96, height: 44)
        let tallBubble = CGSize(width: width - 48, height: 140)
        let mark = CGSize(width: 44, height: 44)

        let shortWithout = UserBubbleGutterLayout.layoutFrames(containerWidth: width, bubbleSize: shortBubble, markSize: nil)
        let shortWith = UserBubbleGutterLayout.layoutFrames(containerWidth: width, bubbleSize: shortBubble, markSize: mark)
        #expect(shortWithout.bubbleFrame == shortWith.bubbleFrame)
        #expect(shortWithout.markFrame == nil)
        #expect(shortWith.markFrame?.maxX == shortWith.bubbleFrame.minX)

        let tallWithout = UserBubbleGutterLayout.layoutFrames(containerWidth: width, bubbleSize: tallBubble, markSize: nil)
        let tallWith = UserBubbleGutterLayout.layoutFrames(containerWidth: width, bubbleSize: tallBubble, markSize: mark)
        #expect(tallWithout.bubbleFrame == tallWith.bubbleFrame)
        #expect(tallWith.markFrame?.maxX == tallWith.bubbleFrame.minX)
        #expect((tallWith.markFrame?.midY ?? 0) > tallBubble.height / 2)
    }

    @Test func hostingUserBubbleGutterLayoutPreservesRowHeightAcrossMarkPresence() {
        struct Harness: View {
            var showMark: Bool
            var body: some View {
                UserBubbleGutterLayout {
                    Text("Multi-line user prompt that wraps identically whether or not an outer mark sits beside it.")
                        .font(Theme.Font.body)
                        .padding(.horizontal, Theme.Space.l)
                        .padding(.vertical, Theme.Space.m)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if showMark {
                        ThemedIcon(Theme.Icon.errorFilled)
                            .padding(.trailing, Theme.Space.s)
                            .frame(minWidth: Theme.Size.tapTarget, minHeight: Theme.Size.tapTarget, alignment: .trailing)
                    }
                }
            }
        }

        func height(showMark: Bool) -> CGFloat {
            let host = UIHostingController(rootView: Harness(showMark: showMark))
            host.view.bounds = CGRect(x: 0, y: 0, width: 320, height: 600)
            host.view.layoutIfNeeded()
            return host.sizeThatFits(in: CGSize(width: 320, height: UIView.layoutFittingExpandedSize.height)).height
        }

        #expect(height(showMark: false) == height(showMark: true))
    }

    @Test func aFailedMessageKeepsItsReasonUnderIt() {
        func reason(_ state: PendingMessage.State, _ why: String?, edit: String? = nil) -> String? {
            var msg = PendingMessage(text: "hi", images: [], state: state)
            msg.failure = why
            msg.editGroupID = edit
            return PendingBubble.shownReason(msg)
        }
        #expect(reason(.failed, "The computer is offline\n") == "The computer is offline")
        #expect(reason(.failed, nil) == nil && reason(.failed, " ") == nil)
        for state in [PendingMessage.State.sending, .sent, .waiting] { #expect(reason(state, "an earlier try") == nil) }
        #expect(reason(.failed, "why", edit: "e1") == nil, "an edit's own line has it")
    }

    @Test func delayedSendingClockHidesEarlyAndOnProcessingReceipt() {
        #expect(!PendingBubble.shouldShowSendingClock(state: .sending, sendPhase: .sending, elapsedMS: 0))
        #expect(!PendingBubble.shouldShowSendingClock(state: .sending, sendPhase: .sending, elapsedMS: 499))
        #expect(PendingBubble.shouldShowSendingClock(state: .sending, sendPhase: .sending, elapsedMS: 500))
        #expect(PendingBubble.shouldShowSendingClock(state: .sending, sendPhase: nil, elapsedMS: 500))
        #expect(!PendingBubble.shouldShowSendingClock(state: .sending, sendPhase: .processing, elapsedMS: 500))
        #expect(!PendingBubble.shouldShowSendingClock(state: .sent, sendPhase: .processing, elapsedMS: 1000))
        #expect(!PendingBubble.shouldShowSendingClock(state: .waiting, sendPhase: nil, elapsedMS: 0))
        #expect(!PendingBubble.shouldShowSendingClock(state: .failed, sendPhase: nil, elapsedMS: 0))
    }

    @Test func sendPhaseIsScopedToMatchingPendingMessageID() {
        let activeID = UUID()
        let otherID = UUID()
        let activePhase = PendingBubble.scopedSendPhase(for: activeID, feedbackID: activeID, phase: .processing)
        let unrelatedPhase = PendingBubble.scopedSendPhase(for: otherID, feedbackID: activeID, phase: .processing)

        #expect(activePhase == .processing)
        #expect(unrelatedPhase == nil)
        #expect(!PendingBubble.shouldShowSendingClock(state: .sending, sendPhase: activePhase, elapsedMS: 500))
        #expect(PendingBubble.shouldShowSendingClock(state: .sending, sendPhase: unrelatedPhase, elapsedMS: 500))
    }
}
