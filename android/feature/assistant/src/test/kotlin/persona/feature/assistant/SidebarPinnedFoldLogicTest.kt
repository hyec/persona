package persona.feature.assistant

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.Direction
import persona.core.contracts.DirectionAgent
import persona.core.contracts.DirectionCounts
import persona.core.contracts.DirectionTask
import persona.core.contracts.DirectionTree
import persona.core.contracts.ExternalDirection
import persona.core.contracts.Session
import persona.core.contracts.SessionKey
import persona.core.contracts.api.LeaderCounts

/**
 * Pure logic behind the Pinned section fold: resolving the active pinned id and the collapsed-state tally
 * (aligned with [SidebarDirectionsFoldLogicTest] and Web `SidebarDirectionsSection(foldKey = "pinned-conversations")`).
 */
class SidebarPinnedFoldLogicTest {

    private fun pinned(
        id: String,
        machineId: String = "hub",
        status: String = "idle",
        state: String? = null,
        backgroundWaiting: Boolean = false,
    ) = Session(
        machineId = machineId,
        sessionId = id,
        title = "Pinned $id",
        status = status,
        state = state,
        backgroundWaiting = backgroundWaiting,
    )

    private val main = pinned("main")
    private val groups = ConversationGroups(
        main = main,
        pinned = listOf(pinned("p1"), pinned("p2")),
    )

    @Test fun activePinnedIdReturnsGloballyUniqueKeyPathForSelectedPinnedConversation() {
        assertEquals(
            "hub/p1",
            activePinnedId(groups, SessionKey("hub", "p1"), shadedPlace = null, merged = false, shadeConversations = true),
        )
        assertEquals(
            "hub/p2",
            activePinnedId(groups, SessionKey("hub", "p2"), shadedPlace = null, merged = false, shadeConversations = true),
        )
    }

    @Test fun activePinnedIdIgnoresNonPinnedActiveConversation() {
        assertNull(activePinnedId(groups, main.key, null, false, true))
        assertNull(activePinnedId(groups, SessionKey("hub", "recent-1"), null, false, true))
        assertNull(activePinnedId(groups, null, null, false, true))
    }

    @Test fun activePinnedIdNullWhenConversationShadingOff() {
        // A place root shades its row instead of the open conversation, so the section follows the stored preference.
        assertNull(activePinnedId(groups, SessionKey("hub", "p1"), null, false, shadeConversations = false))
    }

    @Test fun activePinnedIdDistinguishesSameSessionIdAcrossMachines() {
        val onA = pinned("shared", machineId = "machine-a")
        val onB = pinned("shared", machineId = "machine-b")
        val crossMachineGroups = ConversationGroups(main = main, pinned = listOf(onA, onB))

        assertEquals(
            "machine-a/shared",
            activePinnedId(crossMachineGroups, onA.key, null, false, true),
        )
        assertEquals(
            "machine-b/shared",
            activePinnedId(crossMachineGroups, onB.key, null, false, true),
        )
    }

    @Test fun activePinnedIdMatchesOrthogonalExternalDirectionOnAgentShade() {
        val target = SessionKey("mac-1", "agent-9")
        val externalRow = Session(sessionId = "dir-1", title = "Outside direction", status = "idle", assistant = true)
        val orthogonalGroups = ConversationGroups(
            main = main,
            pinned = listOf(externalRow),
            externalDirections = mapOf("dir-1" to ExternalDirection(machineId = target.machineId, sessionId = target.sessionId)),
            leaderIds = setOf("dir-1"),
        )

        // Opening the external target's Agent shades the Agent place even though conversations are not shaded.
        assertEquals(
            "/dir-1",
            activePinnedId(
                orthogonalGroups, null, AssistantSidebarShade.agent(target),
                merged = false, shadeConversations = false,
            ),
        )
        // Merged columns do not shade an outside target the same way.
        assertNull(
            activePinnedId(
                orthogonalGroups, target, AssistantSidebarShade.agent(target),
                merged = true, shadeConversations = false,
            ),
        )
        // With no place shade, direct conversation activation matches the target key.
        assertEquals(
            "/dir-1",
            activePinnedId(orthogonalGroups, target, null, merged = false, shadeConversations = true),
        )
        // An unrelated place shade does not reveal the external row.
        assertNull(
            activePinnedId(
                orthogonalGroups, null, AssistantSidebarShade.Inbox,
                merged = false, shadeConversations = false,
            ),
        )
    }

    @Test fun needsYouWithLooseRequestsDeduplicatesTaskAgentsAndCountsLooseSessions() {
        val taskAgent = DirectionAgent("hub", "task-agent", state = "needs_you")
        val looseWaiting = DirectionAgent("hub", "loose-agent", state = "needs_you")
        val home = Direction(
            id = "home",
            counts = DirectionCounts(needsYou = 1),
            tasks = listOf(DirectionTask("t", "Task", agents = listOf(taskAgent))),
            sessions = listOf(taskAgent, looseWaiting),
        )

        // Hub count 1 + the loose session only; the task agent listed under tasks is deduplicated.
        assertEquals(2, home.needsYouWithLooseRequests())
    }

    @Test fun pinnedFoldedCountsMergeConversationHomeAndOwnStateByPriority() {
        // Task agent is deduplicated; only the loose filed session adds to the hub's needsYou count.
        val taskAgent = DirectionAgent("hub", "task-agent", state = "needs_you")
        val looseWaiting = DirectionAgent("hub", "loose-agent", state = "needs_you")
        val homeForNeedsYou = Direction(
            id = "p3",
            counts = DirectionCounts(needsYou = 1),
            tasks = listOf(DirectionTask("t", "Task", agents = listOf(taskAgent))),
            sessions = listOf(taskAgent, looseWaiting),
        )
        val homeRunning = Direction(id = "p2", running = true)
        val homeNeedsYouWinsOverOwnWorking = Direction(id = "p7", counts = DirectionCounts(needsYou = 2))

        val entries = listOf(
            // Own NeedsYou wins over everything.
            pinned("p1", status = "blocked", state = "needs_you"),
            // Idle conversation whose home is running counts as working.
            pinned("p2", status = "idle"),
            // Home needsYou (hub count + loose request) counts even when the conversation itself is idle.
            pinned("p3", status = "idle"),
            // Background waiting wins over its working state.
            pinned("p4", status = "working", state = "working", backgroundWaiting = true),
            // Own unread.
            pinned("p5", status = "done", state = "unread"),
            // Idle conversation without a home contributes nothing.
            pinned("p6", status = "idle"),
            // Home needsYou wins over the conversation's own working state.
            pinned("p7", status = "working", state = "working"),
            // External direction ignores its fabricated own state and reads LeaderCounts.
            pinned("ext1", status = "done", state = "unread"),
            // Pinned direction leader reads LeaderCounts.
            pinned("leader1", status = "idle"),
        )
        val tree = DirectionTree(
            conversations = listOf(homeRunning, homeForNeedsYou, homeNeedsYouWinsOverOwnWorking),
            conversationHomes = true,
        )
        val groups = ConversationGroups(
            main = main,
            pinned = entries,
            tree = tree,
            conversationTreeEnabled = true,
            counts = mapOf(
                "ext1" to LeaderCounts(running = true, needsYou = 0),
                "leader1" to LeaderCounts(running = false, needsYou = 1),
            ),
            externalDirections = mapOf("ext1" to ExternalDirection(sessionId = "ext1")),
            leaderIds = setOf("leader1"),
        )

        val tally = pinnedFoldedCounts(groups)
        assertEquals(4, tally.needsYou)
        assertEquals(1, tally.backgroundWaiting)
        assertEquals(2, tally.working)
        assertEquals(1, tally.unread)
        assertTrue(tally.hasAny)

        val idleOnly = ConversationGroups(
            main = main,
            pinned = listOf(pinned("idle1")),
            tree = tree,
            conversationTreeEnabled = true,
        )
        assertFalse(pinnedFoldedCounts(idleOnly).hasAny)
    }

    @Test fun pinnedFoldedCountsWithoutTreeStillUsesOwnStateAndLeaderCounts() {
        val entries = listOf(
            pinned("p1", status = "blocked", state = "needs_you"),
            pinned("p2", status = "idle"),
            pinned("p3", status = "working", state = "working", backgroundWaiting = true),
            pinned("p4", status = "done", state = "unread"),
        )
        val groups = ConversationGroups(
            main = main,
            pinned = entries,
            counts = mapOf("p2" to LeaderCounts(running = true)),
        )

        val tally = pinnedFoldedCounts(groups)
        assertEquals(1, tally.needsYou)
        assertEquals(1, tally.backgroundWaiting)
        assertEquals(1, tally.working)
        assertEquals(1, tally.unread)
    }
}
