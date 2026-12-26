package persona.feature.chat

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.generated.UIPlacementCountRule
import persona.core.contracts.generated.UIPlacementVisibility
import persona.core.moduleapi.SecondaryAction
import persona.core.moduleapi.SecondaryPlacement
import persona.core.moduleapi.SecondaryPlacementRegion
import persona.core.moduleapi.UIPlacementFormFactor
import persona.core.moduleapi.UIPlacementReleasedRegion
import persona.core.moduleapi.UIPlacementsReleasedGen

/**
 * Verifies every Android region and scope in [UIPlacementsReleasedGen] against real unadopted Android
 * resolution functions (`snapshot = null`) and actual UI rendering sequences (#42204).
 */
class UIPlacementsReleasedParityTest {
    /**
     * Expected count_rule per Android region, verified against host rendering behavior.
     */
    private val expectedCountRule: Map<String, UIPlacementCountRule> = mapOf(
        "core/conversation.header" to UIPlacementCountRule.Overflow,
        "core/message.footer" to UIPlacementCountRule.Overflow,
        "core/message.process-blocks" to UIPlacementCountRule.None,
        "core/composer.actions" to UIPlacementCountRule.Overflow,
        "core/files.preview-toolbar" to UIPlacementCountRule.Overflow,
        "core/navigation.sidebar-conversations" to UIPlacementCountRule.Content,
        "core/inbox.list-toolbar" to UIPlacementCountRule.Truncate,
        "core/agents.directory-actions" to UIPlacementCountRule.Overflow,
        "core/agents.row-menu" to UIPlacementCountRule.Overflow,
        "core/agents.worktree-actions" to UIPlacementCountRule.Overflow,
        "core/agents.history-actions" to UIPlacementCountRule.None,
        "core/agents.workspace-board-toolbar" to UIPlacementCountRule.Overflow,
        "core/files.browser-toolbar" to UIPlacementCountRule.Overflow,
        "core/files.workspace-tabs" to UIPlacementCountRule.Overflow,
        "core/terminal.history-and-pane-actions" to UIPlacementCountRule.Overflow,
        "core/inbox.detail-toolbar" to UIPlacementCountRule.Overflow,
        "core/tasks.board-toolbar" to UIPlacementCountRule.Truncate,
        "core/tasks.detail-toolbar" to UIPlacementCountRule.Overflow,
        "core/messages.workspace-toolbar" to UIPlacementCountRule.Overflow,
        "core/todos.calendar-options" to UIPlacementCountRule.None,
        "core/published.card-actions" to UIPlacementCountRule.None,
        "core/conversation.delivery-actions" to UIPlacementCountRule.None,
        "core/web-and-document-preview.toolbar" to UIPlacementCountRule.Overflow,
    )

    /**
     * Explicit rendering order constraints from real Android Compose call sites (every list must be a
     * subsequence of the region's released entry order so applying server `resolved` preserves native UI).
     */
    private val renderedSubsequences: Map<String, List<List<String>>> = mapOf(
        // FilePreview.kt:113,154,160
        "core/files.preview-toolbar" to listOf(
            listOf("core/files.view-mode", "core/files.preview-share", "core/files.preview-reload"),
        ),
        // InboxScreen.kt:1175-1178 (Glass filter strip: sources before filters, chips before search)
        "core/inbox.list-toolbar" to listOf(
            listOf("core/inbox.source-scopes", "core/inbox.filters", "core/inbox.search"),
            listOf("core/inbox.filters", "core/inbox.collaboration-groups"),
        ),
        // AgentPlacementMore.kt:51 + AgentsScreen.kt:1411,1495-1532
        "core/agents.directory-actions" to listOf(
            listOf(
                "core/agents.directory-new-agent", "core/agents.directory-search",
                "core/agents.directory-sort", "core/agents.directory-style",
                "core/agents.directory-terminal-history",
            ),
            listOf(
                "core/agents.directory-new-agent", "core/agents.directory-search",
                "core/agents.directory-filters", "core/agents.directory-grouping",
                "core/agents.directory-sort", "core/agents.directory-style",
                "core/agents.directory-terminal-history",
            ),
            listOf("core/agents.directory-new-in-group", "core/agents.directory-group-actions"),
        ),
        // AgentsScreen.kt:1886-1931 (live session menu)
        "core/agents.row-menu" to listOf(
            listOf(
                "core/agents.row-share", "core/agents.row-pin", "core/agents.row-mute",
                "core/agents.row-link-todo", "core/agents.row-unlink-todo", "core/agents.row-attach",
                "core/agents.row-fork", "core/agents.row-rename", "core/agents.row-hand-off",
                "core/agents.row-seen", "core/agents.row-copy-resume", "core/agents.row-copy-folder",
                "core/agents.row-close", "core/agents.row-delete", "core/agents.row-archive",
            ),
        ),
        // OrcaWorktreeUi.kt:174-184
        "core/agents.worktree-actions" to listOf(
            listOf(
                "core/agents.worktree-new-child", "core/agents.worktree-rename",
                "core/agents.worktree-copy-name", "core/agents.worktree-copy-path",
                "core/agents.worktree-delete",
            ),
        ),
        // AgentArchivesScreen.kt:60
        "core/agents.history-actions" to listOf(
            listOf("core/agents.history-filter", "core/agents.history-refresh"),
        ),
        // WorkspaceBoardScreen.kt:936-955, 1091-1160 (card & column menus)
        "core/agents.workspace-board-toolbar" to listOf(
            listOf(
                "core/agents.board-rename", "core/agents.board-pin",
                "core/agents.board-reorder", "core/agents.board-move",
            ),
            listOf("core/agents.board-rename", "core/agents.board-reorder"),
        ),
        // FilesScreen.kt:343-376 (folder menu) + FilesScreen.kt:868-908 (row menu)
        "core/files.browser-toolbar" to listOf(
            listOf(
                "core/files.open-terminal-here", "core/files.download-folder-zip",
                "core/files.hidden-files", "core/files.copy-path",
            ),
            listOf(
                "core/files.open-terminal-here", "core/files.copy-path", "core/files.download",
                "core/files.browser-share", "core/files.rename", "core/files.move",
                "core/files.compress", "core/files.delete",
            ),
        ),
        // FilesScreen.kt:328
        "core/files.workspace-tabs" to listOf(
            SecondaryPlacementRegion.FileWorkspace.actions.map { it.id.raw },
        ),
        // TerminalScreen.kt:233,264
        "core/terminal.history-and-pane-actions" to listOf(
            listOf("core/terminal.settings", "core/terminal.wrap"),
            listOf("core/terminal.find", "core/terminal.line-input", "core/terminal.shortcuts"),
        ),
        // InboxEventScreen.kt:204
        "core/inbox.detail-toolbar" to listOf(
            listOf("core/inbox.detail-status", "core/inbox.hand-off"),
        ),
        // CoreTaskDetailScreen.kt:571,587,720
        "core/tasks.detail-toolbar" to listOf(
            listOf("core/tasks.done-check", "core/tasks.quiet", "core/tasks.delete"),
        ),
        // PublishedPageCard.kt:277
        "core/published.card-actions" to listOf(
            listOf("core/published.manage-data", "core/published.permanent-delete"),
        ),
        // ChatLinkHost.kt:531-559
        "core/web-and-document-preview.toolbar" to listOf(
            listOf(
                "core/web-and-document-preview.copy-link", "core/web-and-document-preview.open-app",
                "core/web-and-document-preview.open-tab", "core/web-and-document-preview.share",
            ),
        ),
        // MessageActionBar.kt:139,178 + MessageMenu.kt:422-472
        "core/message.footer" to listOf(
            listOf("core/message.copy", "core/message.translate", "core/message.quote", "core/message.fork"),
            listOf("core/message.copy", "core/message.quote", "core/message.edit"),
            listOf(
                "core/message.copy", "core/message.translate", "core/message.select-text",
                "core/message.quote", "core/message.forward", "core/message.share-image",
                "core/message.star", "core/message.use-as-context", "core/message.edit",
                "core/message.fork", "core/message.rewind-conversation", "core/message.rewind-code",
                "core/message.delete", "core/message.select-messages",
            ),
        ),
        // ComposerTools.kt:110,195
        "core/composer.actions" to listOf(
            ComposerTool.entries.map { it.id.raw },
        ),
    )

    private val skippedRegions: Map<String, String> = emptyMap()

    @Test
    fun everyGeneratedAndroidRegionMatchesUnadoptedRuntimeResolution() {
        val checked = mutableSetOf<String>()
        val secondaryById = SecondaryPlacementRegion.entries
            .filter { it != SecondaryPlacementRegion.MessageFooter }
            .associateBy { it.region.id.raw }

        for ((regionId, scopedMap) in UIPlacementsReleasedGen.regions) {
            if (regionId in skippedRegions) continue
            assertEquals("scopes for $regionId", setOf("android:compact", "android:regular"), scopedMap.keys)

            for (form in UIPlacementFormFactor.entries) {
                val gen = requireNotNull(scopedMap[form.clientScope.raw]) {
                    "missing ${form.clientScope.raw} for $regionId"
                }
                assertRegionMetadata(regionId, gen)

                when (regionId) {
                    "core/conversation.header" -> {
                        val header = ConversationHeaderPlacement(null, form)
                        val actualVis = ConversationHeaderAction.entries.associate { it.id.raw to header.choice(it) }
                        assertEquals("$regionId (${form.clientScope.raw}) visibility", actualVis, gen.entries.associate { it.id to it.visibility })
                        assertEquals(
                            "$regionId (${form.clientScope.raw}) order",
                            ConversationHeaderAction.entries.map { it.id.raw },
                            gen.entries.map { it.id },
                        )
                    }
                    "core/message.footer" -> {
                        val footer = ChatActionPlacement(null, form, MessageFooterAction.region)
                        val actualVis = MessageFooterAction.actions.associate { it.id.raw to footer.choice(it) }
                        assertEquals("$regionId (${form.clientScope.raw}) visibility", actualVis, gen.entries.associate { it.id to it.visibility })
                    }
                    "core/message.process-blocks" -> {
                        val actualVis = mapOf(MessageProcessBlock.BackgroundActivity.id.raw to MessageProcessBlock.BackgroundActivity.defaultVisibility)
                        assertEquals("$regionId (${form.clientScope.raw}) visibility", actualVis, gen.entries.associate { it.id to it.visibility })
                    }
                    "core/composer.actions" -> {
                        val composer = ChatActionPlacement(null, form, ComposerTool.region)
                        val actualVis = ComposerTool.entries.associate { it.id.raw to composer.choice(it) }
                        assertEquals("$regionId (${form.clientScope.raw}) visibility", actualVis, gen.entries.associate { it.id to it.visibility })
                        val modelEntry = gen.entries.single { it.id == ComposerTool.Model.id.raw }
                        assertEquals(ComposerModelVariant.Full.id.raw, modelEntry.variant)
                        assertNull(composer.modelVariant)
                    }
                    else -> {
                        val surface = requireNotNull(secondaryById[regionId]) {
                            "unhandled generated region $regionId (add to parity test or skippedRegions)"
                        }
                        val layout = SecondaryPlacement(null, form, surface)
                        val actualVis = surface.actions.associate { it.id.raw to layout.choice(it) }
                        assertEquals("$regionId (${form.clientScope.raw}) visibility", actualVis, gen.entries.associate { it.id to it.visibility })
                    }
                }

                // Verify generated order preserves every real Android call-site subsequence.
                val genIds = gen.entries.map { it.id }
                for (sub in renderedSubsequences[regionId].orEmpty()) {
                    val actualSub = genIds.filter { it in sub }
                    assertEquals("$regionId (${form.clientScope.raw}) rendered subsequence", sub, actualSub)
                }
            }
            checked.add(regionId)
        }

        // Assert 100% coverage of UIPlacementsReleasedGen.regions (either checked or skipped with reason).
        assertEquals(UIPlacementsReleasedGen.regions.keys, checked + skippedRegions.keys)
        assertEquals(23, checked.size)
    }

    private fun assertRegionMetadata(regionId: String, gen: UIPlacementReleasedRegion) {
        assertEquals("$regionId countRule", expectedCountRule[regionId], gen.countRule)
        assertNull("$regionId released limit must be null on Android", gen.limit)
        assertNull("$regionId released variant must be null on Android", gen.variant)
        for (entry in gen.entries) {
            assertNull("$regionId/${entry.id} slot", entry.slot)
            if (entry.id != ComposerTool.Model.id.raw) {
                assertNull("$regionId/${entry.id} variant", entry.variant)
            }
            assertTrue("$regionId/${entry.id} protected must be false on Android", !entry.protected)
        }
    }
}
