package persona.feature.agents

import persona.core.contracts.generated.TodoBoardProjection

/**
 * Resolves the shown assistant's [TodoBoardProjection] from a board response's top-level `board` and
 * `boardsByManager` map. Mirrors Web `useTodoRead` (`web/src/lib/todo-owner-needs.ts`): when `boards_by_manager`
 * is present, selects `boardsByManager[shownManagerId]` without falling back to the multi-manager merged `board`.
 *
 * The legacy Board pane was removed (#34278, PR-2); this resolution still feeds the List's By due date grouping.
 */
internal fun resolveTodoBoardProjection(
    board: TodoBoardProjection?,
    boardsByManager: Map<String, TodoBoardProjection>?,
    shownManagerId: String?,
): TodoBoardProjection? {
    if (!boardsByManager.isNullOrEmpty()) {
        val key = shownManagerId?.trim().orEmpty()
        return if (key.isNotEmpty()) boardsByManager[key] else null
    }
    return board
}
