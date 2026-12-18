package persona.feature.agents

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import persona.core.contracts.generated.TodoBoardCounts
import persona.core.contracts.generated.TodoBoardProjection

class TodoDueProjectionTest {
    @Test
    fun resolvesNamedManagerWithoutFallingBackToMergedBoard() {
        val merged = TodoBoardProjection(counts = TodoBoardCounts(openTotal = 5))
        val defaultAssistant = TodoBoardProjection(counts = TodoBoardCounts(openTotal = 3))
        val managerA = TodoBoardProjection(counts = TodoBoardCounts(openTotal = 2))
        val boardsByManager = mapOf("assistant" to defaultAssistant, "mgr-a" to managerA)

        // Multi-manager hub: the shown assistant resolves its own scoped projection and never falls back
        // to the merged multi-manager board.
        assertEquals(3, resolveTodoBoardProjection(merged, boardsByManager, "assistant")?.counts?.openTotal)
        assertEquals(2, resolveTodoBoardProjection(merged, boardsByManager, "mgr-a")?.counts?.openTotal)
        assertNull(resolveTodoBoardProjection(merged, boardsByManager, "other"))
        assertNull(resolveTodoBoardProjection(merged, boardsByManager, null))
        assertNull(resolveTodoBoardProjection(merged, boardsByManager, "  "))
    }

    @Test
    fun singleManagerHubUsesTopLevelBoard() {
        val merged = TodoBoardProjection(counts = TodoBoardCounts(openTotal = 5))
        assertEquals(5, resolveTodoBoardProjection(merged, null, "assistant")?.counts?.openTotal)
        assertEquals(5, resolveTodoBoardProjection(merged, emptyMap(), "assistant")?.counts?.openTotal)
        assertNull(resolveTodoBoardProjection(null, null, "assistant"))
    }
}
