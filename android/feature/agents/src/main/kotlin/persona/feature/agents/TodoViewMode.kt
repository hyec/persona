package persona.feature.agents

import android.content.Context
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import persona.core.designsystem.JSegment
import persona.core.designsystem.JSegmented

/**
 * The legacy [TodosScreen] page's surviving view after the unreachable calendar subtree (#34278, PR-1) and the
 * legacy Board view (#34278, PR-2) were removed. Only List remains; the enum and prefs stay for the shell's
 * compatibility until the shell itself is deleted (PR-4).
 */
internal enum class TodosView { List }

/**
 * Persists the surviving List choice for the dead legacy shell. It keeps reading the legacy `"todos_calendar"`
 * prefs file / `"view"` key so an existing stored choice and the UI tests' prefs reset keep working; stale
 * `"calendar"` / `"board"` values (and any unknown value) fall back to [TodosView.List].
 */
internal class TodoViewPrefs(context: Context) {
    private val prefs = context.applicationContext
        .getSharedPreferences(TodoViewPrefsName, Context.MODE_PRIVATE)

    var view: TodosView
        get() = when (prefs.getString(VIEW_KEY, null)) {
            // The retired "board" / "calendar" values and anything unknown resolve to the only surviving view.
            else -> TodosView.List
        }
        set(_) = prefs.edit().putString(VIEW_KEY, VIEW_LIST).apply()

    private companion object {
        const val TodoViewPrefsName = "todos_calendar"
        const val VIEW_KEY = "view"
        const val VIEW_LIST = "list"
    }
}

/** Reactive holder over [TodoViewPrefs]. */
internal class TodoViewState(private val prefs: TodoViewPrefs) {
    var view by mutableStateOf(prefs.view)
        private set

    fun selectView(next: TodosView) {
        view = next
        prefs.view = next
    }
}

@Composable
internal fun rememberTodoViewState(context: Context): TodoViewState =
    remember(context) { TodoViewState(TodoViewPrefs(context)) }

/**
 * The legacy shell's view bar. Board was retired in PR-2, so the switch carries only the List segment; the
 * list filter / sort / grouping controls are still hosted here. The `todos-view` tag is preserved for the
 * shell's remaining tests.
 */
@Composable
internal fun TodoViewBar(
    view: TodosView,
    onView: (TodosView) -> Unit,
    modifier: Modifier = Modifier,
    listControls: (@Composable () -> Unit)? = null,
) {
    Row(modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        JSegmented(
            listOf(
                JSegment(stringResource(R.string.agents_todos_view_list)),
            ),
            selected = view.ordinal,
            onSelect = { onView(TodosView.entries[it]) },
            modifier = Modifier.testTag("todos-view"),
        )
        Spacer(Modifier.weight(1f))
        listControls?.invoke()
    }
}
