package persona.feature.agents

import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import java.time.Instant
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.serialization.json.JsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import persona.core.contracts.FeedItem
import persona.core.contracts.FeedResponse
import persona.core.contracts.ServerEvent
import persona.core.contracts.TaskPlan
import persona.core.contracts.Todo
import persona.core.contracts.TodoAsk
import persona.core.contracts.TodoDecisionBatchItem
import persona.core.contracts.TodoDecisionBatchResponse
import persona.core.contracts.TodoDecisionBatchResult
import persona.core.contracts.TodoDue
import persona.core.contracts.api.ConnectionState
import persona.core.contracts.api.HubConnection
import persona.core.contracts.api.TasksApi
import persona.core.contracts.generated.TodoDecisionOption
import persona.core.designsystem.PersonaTheme
import persona.core.domain.tasks.TasksStore

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = "en-w400dp-h900dp-xhdpi")
class DecisionQueueUiTest {
    @get:Rule val rule = createComposeRule()

    private val now = Instant.parse("2026-12-03T10:00:00Z")

    private class StubConnection : HubConnection {
        override val state = MutableStateFlow(ConnectionState.WaitingForNetwork)
        override val events = MutableSharedFlow<ServerEvent>()
        override fun reconnect() = Unit
        override fun send(message: JsonObject) = true
    }

    private class FakeTasksApi(initial: List<Todo>) : TasksApi {
        var rows = initial.toMutableList()
        val submittedBatches = mutableListOf<List<TodoDecisionBatchItem>>()

        override suspend fun todos(): List<Todo> = rows.toList()

        override suspend fun patchTodo(id: String, title: String?, notes: String?, done: Boolean?): Todo {
            val idx = rows.indexOfFirst { it.id == id }
            val current = rows[idx]
            val updated = current.copy(
                title = title ?: current.title,
                notes = notes ?: current.notes,
                doneAt = when (done) {
                    true -> "2026-12-03T10:01:00Z"
                    false -> null
                    null -> current.doneAt
                },
                doneBy = when (done) {
                    true -> "user"
                    false -> null
                    null -> current.doneBy
                },
            )
            rows[idx] = updated
            return updated
        }

        override suspend fun setTodoDue(id: String, due: TodoDue): Todo {
            val idx = rows.indexOfFirst { it.id == id }
            val updated = rows[idx].withDue(due)
            rows[idx] = updated
            return updated
        }

        override suspend fun clearTodoDue(id: String): Todo {
            val idx = rows.indexOfFirst { it.id == id }
            val updated = rows[idx].withoutDue()
            rows[idx] = updated
            return updated
        }

        override suspend fun setTodoPriority(id: String, priority: String): Todo {
            val idx = rows.indexOfFirst { it.id == id }
            val updated = rows[idx].copy(priority = priority.ifEmpty { null })
            rows[idx] = updated
            return updated
        }

        override suspend fun deleteTodo(id: String) {
            rows.removeAll { it.id == id }
        }

        override suspend fun submitTodoDecisionsBatch(items: List<TodoDecisionBatchItem>): TodoDecisionBatchResponse {
            submittedBatches += items
            val results = items.map { entry ->
                val idx = rows.indexOfFirst { it.id == entry.todoId }
                if (idx >= 0) {
                    rows[idx] = rows[idx].copy(ask = null)
                }
                TodoDecisionBatchResult(todoId = entry.todoId, ok = true)
            }
            return TodoDecisionBatchResponse(results = results, succeeded = results.size, failed = 0)
        }

        override suspend fun feed(conversation: String, since: String?): FeedResponse = FeedResponse()
        override suspend fun startPlan(id: String, remember: Boolean): TaskPlan = error("unused")
        override suspend fun dismissPlan(id: String): TaskPlan = error("unused")
        override suspend fun retryTask(todoId: String): Todo = error("unused")
        override suspend fun removeTask(todoId: String) = Unit
        override suspend fun route(conversation: String, todoId: String, text: String): FeedItem = error("unused")
        override suspend fun today(conversation: String): FeedItem = error("unused")
        override suspend fun mainConversation(): String? = null
        override suspend fun inboxReply(itemId: String, text: String, card: String?) = Unit
    }

    private fun storeWith(api: FakeTasksApi): TasksStore {
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Unconfined)
        return TasksStore(api, StubConnection(), scope).also { it.reloadTodos() }
    }

    @Test
    fun decisionQueueFocusFlowSkipDecideAndGracefulEmptyState() {
        val ask1 = TodoAsk(
            outcome = "decide",
            verdict = "Choose region",
            question = "Deploy to US West or Tokyo?",
            recommend = "US West",
            askedAt = "2026-12-03T08:00:00Z",
            options = listOf(
                TodoDecisionOption(label = "US West", leadsTo = "Lower latency"),
                TodoDecisionOption(label = "Tokyo"),
            ),
        )
        val ask2 = TodoAsk(
            outcome = "decide",
            verdict = "Approve release",
            question = "Publish release v1.6 now?",
            whyOwner = "irreversible",
            askedAt = "2026-12-03T08:10:00Z",
            options = listOf(
                TodoDecisionOption(label = "Publish"),
                TodoDecisionOption(label = "Hold"),
            ),
        )
        val api = FakeTasksApi(
            listOf(
                Todo("d1", title = "Select cluster region", ask = ask1, createdAt = "2026-12-03T08:00:00Z"),
                Todo("d2", title = "Cut release v1.6", ask = ask2, createdAt = "2026-12-03T08:10:00Z"),
            ),
        )
        val store = storeWith(api)

        rule.setContent {
            PersonaTheme(reduceMotion = true) {
                val todos by store.todos.collectAsState()
                TodosScreen(todos = todos, sessions = emptyList(), tasks = store, onBack = {}, onOpenTodo = {}, now = now)
            }
        }
        rule.waitForIdle()

        // Entry trigger banner shows 2 pending decisions.
        rule.onNodeWithTag("todos-decision-queue-open").assertIsDisplayed()
        rule.onNodeWithTag("todos-decision-queue-open").performClick()
        rule.waitForIdle()

        // Focus mode starts at 1 / 2 with nothing pre-selected (Decide button disabled).
        rule.onNodeWithTag("decision-queue-focus-progress").assertIsDisplayed()
        rule.onNodeWithText("1 / 2").assertIsDisplayed()
        rule.onNodeWithTag("decision-queue-decide").assertIsNotEnabled()

        // Skip moves d1 behind d2.
        rule.onNodeWithTag("decision-queue-skip").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("decision-queue-focus-card-d2").assertIsDisplayed()

        // Irreversible item d2 requires two-step confirmation.
        rule.onNodeWithTag("decision-queue-option-d2-Publish").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("decision-queue-decide").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("decision-queue-confirm-banner").assertIsDisplayed()
        assertTrue(api.submittedBatches.isEmpty())

        // Second tap submits d2 and auto-advances to d1 (1 / 1).
        rule.onNodeWithTag("decision-queue-decide").performClick()
        rule.waitForIdle()
        assertEquals(1, api.submittedBatches.size)
        rule.onNodeWithTag("decision-queue-focus-card-d1").assertIsDisplayed()
        rule.onNodeWithText("1 / 1").assertIsDisplayed()

        // Custom note on d1 and decide -> graceful completed empty state.
        rule.onNode(hasSetTextAction() and hasAnyAncestor(hasTestTag("decision-queue-focus-reply"))).performScrollTo().performTextInput("Use US West after backup")
        rule.waitForIdle()
        rule.onNodeWithTag("decision-queue-decide").performScrollTo().performClick()
        rule.waitForIdle()
        assertEquals(2, api.submittedBatches.size)
        rule.onNodeWithTag("decision-queue-empty").assertIsDisplayed()
        rule.onNodeWithText("All decisions handled").assertIsDisplayed()
    }

    @Test
    fun decisionQueueBatchModeSubmitsExplicitOptionAndSharedReply() {
        val ask1 = TodoAsk(
            outcome = "decide",
            verdict = "Pick rollout window",
            question = "Roll out tonight or tomorrow?",
            askedAt = "2026-12-03T08:00:00Z",
            options = listOf(TodoDecisionOption(label = "Tonight"), TodoDecisionOption(label = "Tomorrow")),
        )
        val ask2 = TodoAsk(
            outcome = "decide",
            verdict = "Approve follow-up",
            question = "Notify stakeholders now?",
            askedAt = "2026-12-03T08:05:00Z",
            options = listOf(TodoDecisionOption(label = "Notify"), TodoDecisionOption(label = "Wait")),
        )
        val api = FakeTasksApi(
            listOf(
                Todo("b1", title = "Rollout schedule", ask = ask1, createdAt = "2026-12-03T08:00:00Z"),
                Todo("b2", title = "Stakeholder update", ask = ask2, createdAt = "2026-12-03T08:05:00Z"),
            ),
        )
        val store = storeWith(api)

        rule.setContent {
            PersonaTheme(reduceMotion = true) {
                val todos by store.todos.collectAsState()
                TodosScreen(todos = todos, sessions = emptyList(), tasks = store, onBack = {}, onOpenTodo = {}, now = now)
            }
        }
        rule.waitForIdle()

        rule.onNodeWithTag("todos-decision-queue-open").performClick()
        rule.waitForIdle()

        // Switch from Focus to Batch mode.
        rule.onNode(hasText("Batch", substring = true) and hasAnyAncestor(hasTestTag("decision-queue-mode-switch"))).performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("decision-queue-ready-count").assertIsDisplayed()

        // Mode A: explicit option on b1; Mode B: check b2 + type shared reply.
        rule.onNodeWithTag("decision-queue-option-b1-Tonight").performScrollTo().performClick()
        rule.onNodeWithTag("decision-queue-check-b2").performScrollTo().performClick()
        rule.onNode(hasSetTextAction() and hasAnyAncestor(hasTestTag("decision-queue-shared-reply")))
            .performScrollTo()
            .performTextInput("Hold until tomorrow morning")
        rule.waitForIdle()

        rule.onNodeWithTag("decision-queue-submit").performScrollTo().performClick()
        rule.waitForIdle()

        assertEquals(1, api.submittedBatches.size)
        val sent = api.submittedBatches.single()
        assertEquals(2, sent.size)
        assertEquals("b1", sent[0].todoId)
        assertEquals("Tonight", sent[0].option)
        assertEquals("b2", sent[1].todoId)
        assertEquals("Hold until tomorrow morning", sent[1].reply)
        rule.onNodeWithTag("decision-queue-empty").assertIsDisplayed()
    }
}
