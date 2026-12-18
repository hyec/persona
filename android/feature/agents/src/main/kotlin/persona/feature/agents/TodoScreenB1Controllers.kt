package persona.feature.agents

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import persona.core.contracts.DirectionTree
import persona.core.contracts.Todo
import persona.core.domain.tasks.PendingDecisionItem
import persona.core.domain.tasks.TasksStore
import persona.core.domain.tasks.pendingDecisionItems

/**
 * Bundled controllers held outside [TodosScreen] to keep its compose budget slim.
 *
 * The legacy bulk multi-select machinery was removed with the Board view (#34278, PR-2); only the Decision Queue
 * controller remains.
 */
internal data class TodoScreenB1Controllers(
    val decisionQueue: DecisionQueueState,
    val pendingDecisions: List<PendingDecisionItem>,
)

@Composable
internal fun rememberTodoScreenB1Controllers(
    tasks: TasksStore?,
    todos: List<Todo>,
    directions: DirectionTree?,
): TodoScreenB1Controllers {
    val decisionQueue = remember(tasks) { DecisionQueueState(tasks) }
    val directionTitles = remember(directions) {
        directions?.directions.orEmpty()
            .filter { !it.secretary && it.name.isNotBlank() }
            .flatMap { dir -> dir.tasks.map { task -> task.id to dir.name } }
            .toMap()
    }
    val pendingDecisions = remember(todos, directionTitles) {
        pendingDecisionItems(todos) { todoId -> directionTitles[todoId] }
    }
    return TodoScreenB1Controllers(
        decisionQueue = decisionQueue,
        pendingDecisions = pendingDecisions,
    )
}
