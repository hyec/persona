package persona.feature.assistant

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.After
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import persona.core.contracts.Session
import persona.core.contracts.SessionKey
import persona.core.designsystem.LocalHomeDrawer
import persona.core.designsystem.PersonaTheme

/**
 * Pinned section fold in the sidebar, aligned with the Directions/Recent folds and the web
 * `SidebarDirectionsSection(foldKey = "pinned-conversations")`: persisted preference, edge-triggered hold while a
 * pinned conversation is open, immediate manual collapse, and the folded status tally in both narrow and wide forms.
 */
@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "zh-w400dp-h1200dp-xhdpi")
class SidebarPinnedFoldUiTest {
    @get:Rule val rule = createComposeRule()

    private val context get() = ApplicationProvider.getApplicationContext<android.content.Context>()

    private val main = Session(machineId = "hub", sessionId = "main", title = "主对话", status = "idle")
    private val pinnedUnread = Session(
        machineId = "hub", sessionId = "p1", title = "周报草稿", status = "done", state = "unread",
    )
    private val pinnedIdle = Session(
        machineId = "hub", sessionId = "p2", title = "团建计划", status = "idle",
    )
    private val groups = ConversationGroups(
        main = main,
        pinned = listOf(pinnedUnread, pinnedIdle),
    )

    @Before fun clearFolds() {
        context.getSharedPreferences(SidebarFoldStore.PREFS_NAME, android.content.Context.MODE_PRIVATE)
            .edit().clear().commit()
    }

    @After fun dropFolds() = clearFolds()

    private fun render(
        active: MutableState<SessionKey?>,
        fullWindowSearch: Boolean = false,
        arranger: ConversationArranger? = null,
        groupsState: MutableState<ConversationGroups>? = null,
        queryState: MutableState<String>? = null,
        shadedPlaceState: MutableState<String?>? = null,
    ) {
        rule.setContent {
            val arrangeScope = rememberCoroutineScope()
            val activeArranger = arranger
            val currentGroups = groupsState?.value ?: groups
            val currentQuery = queryState?.value ?: ""
            PersonaTheme(darkTheme = false, reduceMotion = true) {
                CompositionLocalProvider(LocalHomeDrawer provides true) {
                    if (activeArranger != null) {
                        LaunchedEffect(activeArranger) { activeArranger.start(null) }
                    }
                    Box(
                        Modifier
                            .width(if (fullWindowSearch) 900.dp else 380.dp)
                            .height(1200.dp)
                            .background(PersonaTheme.palette.background),
                    ) {
                        AssistantDrawer(
                            currentQuery, { queryState?.value = it }, currentGroups, active = active.value, hasMain = true,
                            onEnd = null, onMain = {}, onOpen = {}, onInfo = {}, onNew = {}, onSettings = {},
                            onInbox = {}, inboxCount = 0, showTodos = false,
                            fullWindowSearch = fullWindowSearch,
                            arranger = activeArranger,
                            arrangeScope = arrangeScope,
                            shadedPlace = shadedPlaceState?.value,
                        )
                    }
                }
            }
        }
    }

    private fun activeState(key: SessionKey? = null) = mutableStateOf(key)

    @Test fun narrowDrawerCollapsesPersistsAndShowsTallyThenReopens() {
        render(activeState(main.key))

        rule.onNodeWithText("周报草稿").assertExists()
        rule.onNodeWithText("团建计划").assertExists()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertDoesNotExist()

        rule.onNodeWithTag("sidebar-pinned-heading").performClick()
        rule.waitForIdle()

        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithText("团建计划").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)

        rule.onNodeWithTag("sidebar-pinned-heading").performClick()
        rule.waitForIdle()

        rule.onNodeWithText("周报草稿").assertExists()
        rule.onNodeWithText("团建计划").assertExists()
        rule.onAllNodesWithTag("sidebar-pinned-folded-tally").assertCountEquals(0)
        assertFalse(SidebarFoldStore(context).pinnedFolded)
    }

    @Test fun persistedFoldSurvivesANewStoreLikeAColdStart() {
        SidebarFoldStore(context).setPinnedFolded(true)
        render(activeState(main.key))

        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithText("团建计划").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()
    }

    @Test fun activePinnedConversationTemporarilyRevealsWithoutWritingPreference() {
        SidebarFoldStore(context).setPinnedFolded(true)
        val active = activeState(SessionKey("hub", "p1"))
        render(active)

        // Opening a pinned chat reveals the section visually even though it starts folded.
        rule.onNodeWithText("周报草稿").assertExists()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertDoesNotExist()
        assertTrue("The temporary hold must not overwrite the stored preference", SidebarFoldStore(context).pinnedFolded)

        // Navigating to main restores the persisted folded state.
        rule.runOnIdle { active.value = main.key }
        rule.waitForIdle()
        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()

        // Coming back to a pinned conversation reveals it again.
        rule.runOnIdle { active.value = SessionKey("hub", "p2") }
        rule.waitForIdle()
        rule.onNodeWithText("团建计划").assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)
    }

    @Test fun tappingHeadingWhileInsideAPinnedChatCollapsesImmediatelyAndPersists() {
        val active = activeState(SessionKey("hub", "p1"))
        render(active)

        rule.onNodeWithText("周报草稿").assertExists()
        rule.onNodeWithTag("sidebar-pinned-heading").performClick()
        rule.waitForIdle()

        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)

        // Tapping again reopens and saves the open choice.
        rule.onNodeWithTag("sidebar-pinned-heading").performClick()
        rule.waitForIdle()
        rule.onNodeWithText("周报草稿").assertExists()
        assertFalse(SidebarFoldStore(context).pinnedFolded)
    }

    @Test fun wideWindowHeaderFoldsAndShowsTally() {
        render(activeState(main.key), fullWindowSearch = true)

        rule.onNodeWithText("周报草稿").assertExists()
        rule.onNodeWithTag("sidebar-pinned-heading").performClick()
        rule.waitForIdle()

        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally", useUnmergedTree = true).assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)

        rule.onNodeWithTag("sidebar-pinned-heading").performClick()
        rule.waitForIdle()
        rule.onNodeWithText("周报草稿").assertExists()
        assertFalse(SidebarFoldStore(context).pinnedFolded)
    }

    @Test fun arrangeModeKeepsPinnedExpandedWithoutAToggleEvenWhenStoredFolded() {
        SidebarFoldStore(context).setPinnedFolded(true)
        val arranger = ConversationArranger(prepare = { {} }, write = { it })
        render(activeState(main.key), arranger = arranger)
        rule.waitForIdle()
        rule.onNodeWithTag("conversation-arrange-done").assertExists()

        // Arrange mode force-opens the section and never offers the fold control.
        rule.onNodeWithText("周报草稿").assertExists()
        rule.onNodeWithText("团建计划").assertExists()
        rule.onNode(hasText("置顶") and hasClickAction()).assertDoesNotExist()
        rule.onAllNodesWithTag("sidebar-pinned-folded-tally").assertCountEquals(0)
    }

    @Test fun inlineSearchRevealsFoldedPinnedMatchesWithoutWritingPreference() {
        SidebarFoldStore(context).setPinnedFolded(true)
        val query = mutableStateOf("")
        val active = activeState(main.key)
        render(active, queryState = query)

        // Starts folded with the tally.
        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()

        // Local inline search (found == null) force-opens the section so the matching pinned row stays visible.
        rule.runOnIdle { query.value = "周报" }
        rule.waitForIdle()
        rule.onNodeWithText("周报草稿").assertExists()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertDoesNotExist()
        assertTrue("Search must not overwrite the stored fold preference", SidebarFoldStore(context).pinnedFolded)

        // Clearing the query restores the persisted folded state immediately.
        rule.runOnIdle { query.value = "" }
        rule.waitForIdle()
        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)
    }

    @Test fun switchingToSameSessionIdOnAnotherMachineEdgeReopensAfterManualCollapse() {
        val onMachineA = Session(machineId = "machine-a", sessionId = "shared", title = "甲的会话", status = "idle")
        val onMachineB = Session(machineId = "machine-b", sessionId = "shared", title = "乙的会话", status = "idle")
        val crossMachineGroups = ConversationGroups(main = main, pinned = listOf(onMachineA, onMachineB))
        val groupsState = mutableStateOf(crossMachineGroups)
        val active = activeState(onMachineA.key)
        SidebarFoldStore(context).setPinnedFolded(true)
        render(active, groupsState = groupsState)

        // Opening the pinned chat reveals the section despite the persisted fold.
        rule.onNodeWithText("甲的会话").assertExists()

        // Manual collapse while inside A persists the folded choice.
        rule.onNodeWithTag("sidebar-pinned-heading").performClick()
        rule.waitForIdle()
        rule.onNodeWithText("甲的会话").assertDoesNotExist()
        assertTrue(SidebarFoldStore(context).pinnedFolded)

        // Same opaque sessionId on another machine is a different global key: the edge trigger reopens the section.
        rule.runOnIdle { active.value = onMachineB.key }
        rule.waitForIdle()
        rule.onNodeWithText("乙的会话").assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)
    }

    @Test fun leavingArrangeModeRestoresPersistedPinnedFold() {
        SidebarFoldStore(context).setPinnedFolded(true)
        val arranger = ConversationArranger(prepare = { {} }, write = { it })
        render(activeState(main.key), arranger = arranger)
        rule.waitForIdle()
        rule.onNodeWithTag("conversation-arrange-done").assertExists()
        rule.onNodeWithTag("sidebar-pinned-heading").assertDoesNotExist()

        rule.onNodeWithTag("conversation-arrange-done").performClick()
        rule.waitForIdle()

        // Back in the normal list, the persisted preference wins again.
        rule.onNodeWithTag("sidebar-pinned-heading").assertExists()
        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithText("团建计划").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)
    }

    @Test fun removingActivePinnedConversationResetsHoldAndKeepsPreference() {
        SidebarFoldStore(context).setPinnedFolded(true)
        val remainingUnread = Session(
            machineId = "hub", sessionId = "p2", title = "团建计划", status = "done", state = "unread",
        )
        val groupsState = mutableStateOf(groups)
        val active = activeState(pinnedUnread.key)
        render(active, groupsState = groupsState)

        // The active pinned conversation temporarily reveals the folded section.
        rule.onNodeWithText("周报草稿").assertExists()

        // Unpin p1 (the active conversation) and return to Main: the hold clears and the section folds again.
        rule.runOnIdle {
            groupsState.value = groups.copy(
                pinned = listOf(remainingUnread),
                pinnedIds = setOf(remainingUnread.sessionId),
            )
            active.value = main.key
        }
        rule.waitForIdle()
        rule.onNodeWithText("周报草稿").assertDoesNotExist()
        rule.onNodeWithText("团建计划").assertDoesNotExist()
        rule.onNodeWithTag("sidebar-pinned-folded-tally").assertExists()
        assertTrue(SidebarFoldStore(context).pinnedFolded)
    }
}
