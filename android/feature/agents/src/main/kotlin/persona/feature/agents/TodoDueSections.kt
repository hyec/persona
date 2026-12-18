package persona.feature.agents

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import java.time.Instant
import kotlinx.coroutines.launch
import persona.core.contracts.Interaction
import persona.core.contracts.Machine
import persona.core.contracts.Session
import persona.core.contracts.SessionKey
import persona.core.contracts.Todo
import persona.core.contracts.generated.TodoBoardDue
import persona.core.contracts.generated.TodoBoardDueKey
import persona.core.contracts.generated.TodoListSection
import persona.core.contracts.generated.TodoReason
import persona.core.designsystem.JCard
import persona.core.designsystem.JIcon
import persona.core.designsystem.JSectionHeader
import persona.core.designsystem.JStatusDot
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Status
import persona.core.designsystem.Tokens
import persona.core.designsystem.Tone
import persona.core.designsystem.icons.PersonaIcons
import persona.core.domain.tasks.TasksStore
import persona.core.domain.tasks.TodoProjectedRow
import persona.core.domain.tasks.TodoViewProjection
import persona.core.domain.tasks.Triage
import persona.core.domain.tasks.TriageResult
import persona.core.domain.tasks.TriageSection
import persona.core.domain.tasks.consumeBoardDue
import persona.core.domain.tasks.runDueBoundaryRefresh
import persona.core.domain.tasks.seenCanFile

internal fun dueFoldKey(key: TodoBoardDueKey): String = "due:${key.raw}"

internal fun TodoBoardDueKey.dueSectionTestTag(): String = "todos-due-${raw}"

@Composable
internal fun TodoBoardDueKey.dueSectionLabel(): String = when (this) {
    TodoBoardDueKey.Overdue -> stringResource(R.string.agents_todos_due_overdue)
    TodoBoardDueKey.DueToday -> stringResource(R.string.agents_todos_due_today)
    TodoBoardDueKey.Later, is TodoBoardDueKey.Unknown -> stringResource(R.string.agents_todos_due_later)
}

/**
 * Refreshes the to-do list just after `board.due.next_boundary` while the By due date grouping is visible and
 * resumed, and re-reads on `ON_RESUME` after pause/sleep so buckets roll over across midnight or due times without
 * manual refresh (#23786). Inactive when [active] is false or [tasks] is null.
 */
@Composable
internal fun TodoDueBoundaryRefreshEffect(
    active: Boolean,
    boundary: String?,
    tasks: TasksStore?,
) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val scope = rememberCoroutineScope()
    LaunchedEffect(active, boundary, tasks, lifecycle) {
        if (!active || tasks == null || boundary.isNullOrBlank()) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            runDueBoundaryRefresh(boundary = boundary) {
                tasks.reloadTodos()
            }
        }
    }
    DisposableEffect(active, tasks, lifecycle) {
        if (!active || tasks == null) return@DisposableEffect onDispose {}
        var paused = false
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_PAUSE -> paused = true
                Lifecycle.Event.ON_RESUME -> {
                    if (paused) {
                        paused = false
                        scope.launch { tasks.reloadTodos() }
                    }
                }
                else -> Unit
            }
        }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
}

internal data class TodoDueNeedsYouEntry(
    val todo: Todo,
    val subtitle: String?,
    val isDanger: Boolean,
)

internal fun dueNeedsYouSubtitle(todo: Todo): Pair<String?, Boolean> {
    val startError = todo.startError?.trim()?.takeIf(String::isNotEmpty)
    if (startError != null) return startError to true
    val verdict = todo.ask?.verdict?.trim()?.takeIf(String::isNotEmpty)
    if (verdict != null) return verdict to false
    val headline = todo.ask?.headline?.trim()?.takeIf(String::isNotEmpty)
    if (headline != null) return headline to false
    val notes = todo.notes.lineSequence().firstOrNull { it.isNotBlank() }?.trim()
    return notes to false
}

/**
 * Keeps `Needs you` visible at the top under By due date (DESIGN_SYSTEM structure rule) without reordering or
 * removing items from the hub's Overdue / Today / Later buckets below.
 */
internal fun LazyListScope.todoDueNeedsYouSection(
    items: List<TodoDueNeedsYouEntry>,
    onOpenTodo: (String) -> Unit,
) {
    if (items.isEmpty()) return
    item(key = "due-needs-you-header") {
        JSectionHeader(
            title = stringResource(R.string.agents_todos_section_waiting),
            modifier = Modifier.testTag("todos-due-needs-you"),
            count = items.size,
            status = Status.NeedsYou,
            countTone = Status.NeedsYou,
        )
    }
    items(items, key = { "due-needs-you-row:${it.todo.id}" }) { entry ->
        JCard(
            modifier = Modifier
                .fillMaxWidth()
                .testTag("todos-due-needs-you-row-${entry.todo.id}"),
            onClick = { onOpenTodo(entry.todo.id) },
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(Tokens.Space.m),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
            ) {
                JStatusDot(if (entry.isDanger) Status.Error else Status.NeedsYou)
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(Tokens.Space.xxs),
                ) {
                    Text(
                        text = entry.todo.title,
                        style = PersonaTheme.type.headline,
                        color = PersonaTheme.palette.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    entry.subtitle?.let { line ->
                        Text(
                            text = line,
                            style = PersonaTheme.type.caption,
                            color = if (entry.isDanger) PersonaTheme.palette.danger.text else PersonaTheme.palette.needsYou.text,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                JIcon(PersonaIcons.disclosure, null, size = Tokens.Space.l, tint = PersonaTheme.palette.ink3)
            }
        }
    }
}

/**
 * Emits the hub's Overdue / Today / Later due buckets for server-projected `todo_view` rows in exact hub order
 * (no client bucketing, sorting, or merging). Returns the ids emitted across the due buckets.
 */
internal fun LazyListScope.todoViewDueSections(
    due: TodoBoardDue,
    projection: TodoViewProjection,
    narrowed: Boolean,
    forceOpenSections: Boolean,
    toggled: List<String>,
    onToggleSection: (String) -> Unit,
    sessionLookup: (SessionKey) -> Session?,
    machines: Map<String, Machine>,
    cards: Map<SessionKey, Interaction>,
    pendingCards: Map<SessionKey, List<Interaction>>,
    activeParentIds: Set<String>,
    now: Instant,
    seenOn: Boolean,
    onOpenTodo: (String) -> Unit,
    onDone: (Todo, Boolean) -> Unit,
    onSwipeDone: (Todo, Boolean) -> Unit,
    onRestore: (String) -> Unit,
    onSeen: (Todo, Long, Boolean) -> Unit,
    todosById: Map<String, Todo> = emptyMap(),
): Set<String> {
    val sections = consumeBoardDue(due, projection.unmergedRowsById(), narrowed = narrowed)
    val drawn = HashSet<String>()
    for (section in sections) {
        val foldKey = dueFoldKey(section.key)
        val folded = !forceOpenSections && (foldKey in toggled)
        val isOverdue = section.key == TodoBoardDueKey.Overdue
        val sectionIds = section.items.map { it.todo.id }
        drawn.addAll(sectionIds)
        item(key = "due-section:${section.key.raw}") {
            val title = section.key.dueSectionLabel()
            JSectionHeader(
                title = title,
                modifier = Modifier.testTag(section.key.dueSectionTestTag()),
                count = section.count,
                countTone = if (isOverdue) null else Status.Idle,
                tone = if (isOverdue) Tone.Danger else null,
                onClick = { onToggleSection(foldKey) },
                open = !folded,
                action = {
                    JIcon(
                        if (folded) PersonaIcons.expand else PersonaIcons.collapse,
                        null,
                        size = Tokens.Space.l,
                        tint = PersonaTheme.palette.ink3,
                    )
                },
            )
        }
        if (folded) continue
        items(section.items, key = { "due-row:${section.key.raw}/${it.todo.id}" }) { row ->
            TodoViewRow(
                row = row,
                related = 0,
                relatedOpen = false,
                onToggleRelated = {},
                sessionLookup = sessionLookup,
                machines = machines,
                cards = cards,
                pendingCards = pendingCards,
                hasActiveSubtasks = row.todo.id in activeParentIds,
                now = now,
                onOpen = { onOpenTodo(row.todo.id) },
                onDone = onDone,
                onSwipeDone = onSwipeDone,
                onRestore = { onRestore(row.todo.id) },
                onSeen = if (seenOn && row.section == TodoListSection.JustFinished && !row.seen && row.todo.seenCanFile) {
                    { onSeen(row.todo, row.last, row.byView) }
                } else null,
                todosById = todosById,
            )
        }
    }
    return drawn
}

/**
 * Emits the hub's Overdue / Today / Later due buckets for legacy-triaged rows in exact hub order
 * (no client bucketing, sorting, or merging). Returns the ids emitted across the due buckets.
 */
internal fun LazyListScope.todoLegacyDueSections(
    due: TodoBoardDue,
    triaged: TriageResult,
    narrowed: Boolean,
    forceOpenSections: Boolean,
    toggled: List<String>,
    onToggleSection: (String) -> Unit,
    sessionLookup: (SessionKey) -> Session?,
    machines: Map<String, Machine>,
    cards: Map<SessionKey, Interaction>,
    pendingCards: Map<SessionKey, List<Interaction>>,
    activeParentIds: Set<String>,
    now: Instant,
    seenOn: Boolean,
    onOpenTodo: (String) -> Unit,
    onDone: (Todo, Boolean) -> Unit,
    onSwipeDone: (Todo, Boolean) -> Unit,
    onRestore: (String) -> Unit,
    onSeen: (Todo, Long) -> Unit,
    todosById: Map<String, Todo> = emptyMap(),
): Set<String> {
    val placed: Map<String, Pair<Todo, Triage>> = triaged.sections.values.flatten()
        .flatMap { group -> group.members.map { member -> member.id to (member to group.triage.getValue(member.id)) } }
        .toMap()
    val sections = consumeBoardDue(due, placed, narrowed = narrowed)
    val drawn = HashSet<String>()
    for (section in sections) {
        val foldKey = dueFoldKey(section.key)
        val folded = !forceOpenSections && (foldKey in toggled)
        val isOverdue = section.key == TodoBoardDueKey.Overdue
        val sectionIds = section.items.map { it.first.id }
        drawn.addAll(sectionIds)
        item(key = "due-section:${section.key.raw}") {
            val title = section.key.dueSectionLabel()
            JSectionHeader(
                title = title,
                modifier = Modifier.testTag(section.key.dueSectionTestTag()),
                count = section.count,
                countTone = if (isOverdue) null else Status.Idle,
                tone = if (isOverdue) Tone.Danger else null,
                onClick = { onToggleSection(foldKey) },
                open = !folded,
                action = {
                    JIcon(
                        if (folded) PersonaIcons.expand else PersonaIcons.collapse,
                        null,
                        size = Tokens.Space.l,
                        tint = PersonaTheme.palette.ink3,
                    )
                },
            )
        }
        if (folded) continue
        items(section.items, key = { "due-row:${section.key.raw}/${it.first.id}" }) { (todo, triage) ->
            TodoTriageRow(
                todo = todo,
                triage = triage,
                related = 0,
                relatedOpen = false,
                onToggleRelated = {},
                sessionLookup = sessionLookup,
                machines = machines,
                cards = cards,
                pendingCards = pendingCards,
                hasActiveSubtasks = todo.id in activeParentIds,
                now = now,
                onOpen = { onOpenTodo(todo.id) },
                onDone = onDone,
                onSwipeDone = onSwipeDone,
                onRestore = { onRestore(todo.id) },
                onSeen = if (seenOn && triage.section == TriageSection.JustDone && todo.seenCanFile) ({
                    onSeen(todo, triage.last)
                }) else null,
                todosById = todosById,
            )
        }
    }
    return drawn
}

internal fun projectedNeedsYouEntries(rows: List<TodoProjectedRow>): List<TodoDueNeedsYouEntry> =
    rows.flatMap { row ->
        row.members.map { todo ->
            val (subtitle, danger) = dueNeedsYouSubtitle(todo)
            val isDanger = danger || row.view?.reason == TodoReason.FailedStart
            TodoDueNeedsYouEntry(todo = todo, subtitle = subtitle, isDanger = isDanger)
        }
    }
