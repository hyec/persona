package persona.feature.chat

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.UIPlacementSnapshot
import persona.core.contracts.generated.UIPlacementBinding
import persona.core.contracts.generated.UIPlacementBucket
import persona.core.contracts.generated.UIPlacementCountRule
import persona.core.contracts.generated.UIPlacementEntry
import persona.core.contracts.generated.UIPlacementEntryVariantID
import persona.core.contracts.generated.UIPlacementID
import persona.core.contracts.generated.UIPlacementLayout
import persona.core.contracts.generated.UIPlacementRecommendation
import persona.core.contracts.generated.UIPlacementRegionID
import persona.core.contracts.generated.UIPlacementResolvedBucket
import persona.core.contracts.generated.UIPlacementResolvedEntry
import persona.core.contracts.generated.UIPlacementResolvedSource
import persona.core.contracts.generated.UIPlacementRevision
import persona.core.contracts.generated.UIPlacementScope
import persona.core.contracts.generated.UIPlacementSlotID
import persona.core.contracts.generated.UIPlacementVariantID
import persona.core.contracts.generated.UIPlacementVisibility
import persona.core.domain.tasks.BackgroundActivityFold
import persona.core.moduleapi.SecondaryAction
import persona.core.moduleapi.SecondaryPlacement
import persona.core.moduleapi.SecondaryPlacementRegion
import persona.core.moduleapi.UIPlacementFormFactor
import persona.core.moduleapi.UIPlacementReleasedRegion
import persona.core.moduleapi.UIPlacementsReleasedGen
import persona.core.moduleapi.project

/**
 * Verifies that receiving server `resolved` where every entry has `source = released` (constructed from
 * [UIPlacementsReleasedGen]) produces the exact same Android visibility, ordering, menu grouping, composer model
 * variant, and background-activity legacy fallback as having no placement data (`snapshot = null`) across all 23
 * Android regions and both form factors (#42204, #42275, #42226).
 */
class UIPlacementResolvedUnadoptedParityTest {

    private fun allReleasedSnapshot(
        overrideEntries: Map<Pair<String, String>, List<UIPlacementResolvedEntry>> = emptyMap(),
    ): UIPlacementSnapshot {
        val buckets = UIPlacementsReleasedGen.regions.flatMap { (regionId, scopedMap) ->
            scopedMap.map { (scope, gen) ->
                val entries = overrideEntries[regionId to scope] ?: gen.toReleasedEntries()
                UIPlacementResolvedBucket(
                    scope = UIPlacementScope(scope),
                    regionId = UIPlacementRegionID(regionId),
                    countRule = gen.countRule,
                    limit = gen.limit,
                    variant = gen.variant?.let(::UIPlacementVariantID),
                    entries = entries,
                )
            }
        }
        return UIPlacementSnapshot(
            layout = UIPlacementLayout(revision = UIPlacementRevision("r-released")),
            recommendation = UIPlacementRecommendation(digest = "d-released"),
            resolved = buckets,
            entryPresentation = true,
            resolvedSupported = true,
        )
    }

    private fun UIPlacementReleasedRegion.toReleasedEntries(): List<UIPlacementResolvedEntry> =
        entries.map { entry ->
            UIPlacementResolvedEntry(
                id = UIPlacementID(entry.id),
                visibility = entry.visibility,
                slot = entry.slot?.let(::UIPlacementSlotID),
                variant = entry.variant?.let(::UIPlacementEntryVariantID),
                source = UIPlacementResolvedSource.Released,
            )
        }

    @Test
    fun all23RegionsAndBothFormFactorsMatchNoPlacementDataWhenEveryResolvedSourceIsReleased() {
        val snapshot = allReleasedSnapshot()
        val secondaryById = SecondaryPlacementRegion.entries
            .filter { it != SecondaryPlacementRegion.MessageFooter }
            .associateBy { it.region.id.raw }
        val checked = mutableSetOf<String>()

        for ((regionId, scopedMap) in UIPlacementsReleasedGen.regions) {
            assertEquals("expected both Android scopes for $regionId", setOf("android:compact", "android:regular"), scopedMap.keys)

            for (form in UIPlacementFormFactor.entries) {
                val scopeLabel = "$regionId (${form.clientScope.raw})"
                when (regionId) {
                    "core/conversation.header" -> {
                        val baseline = ConversationHeaderPlacement(null, form)
                        val resolved = ConversationHeaderPlacement(snapshot, form)
                        val all = ConversationHeaderAction.entries.toSet()
                        for (action in ConversationHeaderAction.entries) {
                            assertEquals("$scopeLabel choice(${action.id.raw})", baseline.choice(action), resolved.choice(action))
                            assertFalse("$scopeLabel orders(${action.id.raw})", snapshot.project(conversationHeader, form).orders(action.id))
                        }
                        for (room in listOf(4, 1)) {
                            val baselinePinned = baseline.pinned(all, room)
                            val resolvedPinned = resolved.pinned(all, room)
                            assertEquals("$scopeLabel pinned(room=$room)", baselinePinned, resolvedPinned)
                            for (action in ConversationHeaderAction.entries) {
                                assertEquals(
                                    "$scopeLabel inMore(${action.id.raw}, room=$room)",
                                    baseline.inMore(action, baselinePinned),
                                    resolved.inMore(action, resolvedPinned),
                                )
                            }
                        }
                    }

                    "core/message.footer" -> {
                        val baseline = ChatActionPlacement(null, form, MessageFooterAction.region)
                        val resolved = ChatActionPlacement(snapshot, form, MessageFooterAction.region)
                        for (action in MessageFooterAction.actions) {
                            assertEquals("$scopeLabel choice(${action.id.raw})", baseline.choice(action), resolved.choice(action))
                            assertEquals("$scopeLabel orders(${action.id.raw})", baseline.orders(action.id), resolved.orders(action.id))
                            assertFalse("$scopeLabel released must not mark ordered: ${action.id.raw}", resolved.orders(action.id))
                        }
                        // Menu grouping: RewindCode stays grouped with RewindConversation; TurnUsage stays inline.
                        assertEquals("$scopeLabel separatesCodeRewind", baseline.separatesCodeRewind(), resolved.separatesCodeRewind())
                        assertFalse("$scopeLabel separatesCodeRewind must stay false", resolved.separatesCodeRewind())
                        assertFalse("$scopeLabel TurnUsage must stay unordered", resolved.orders(MessageFooterAction.TurnUsage.id))
                        for (action in MessageAction.entries) {
                            for (fromFooter in listOf(false, true)) {
                                assertEquals(
                                    "$scopeLabel inMessageMenu($action, fromFooter=$fromFooter)",
                                    baseline.inMessageMenu(action, fromFooter),
                                    resolved.inMessageMenu(action, fromFooter),
                                )
                            }
                        }
                        val nativeOrder = MessageFooterAction.actions
                        assertEquals("$scopeLabel native order", baseline.order(nativeOrder) { it.id }, resolved.order(nativeOrder) { it.id })
                        assertEquals("$scopeLabel reversed order", baseline.order(nativeOrder.reversed()) { it.id }, resolved.order(nativeOrder.reversed()) { it.id })
                    }

                    "core/message.process-blocks" -> {
                        // Unadopted released entry must not override the user's legacy background-activity boolean.
                        assertNull("$scopeLabel backgroundActivityVisibility must stay null", snapshot.backgroundActivityVisibility(form))
                        assertTrue(
                            "$scopeLabel legacyFolded=true must stay folded",
                            BackgroundActivityFold.folds(snapshot.backgroundActivityVisibility(form), legacyFolded = true),
                        )
                        assertFalse(
                            "$scopeLabel legacyFolded=false must stay expanded",
                            BackgroundActivityFold.folds(snapshot.backgroundActivityVisibility(form), legacyFolded = false),
                        )
                    }

                    "core/composer.actions" -> {
                        val baseline = ChatActionPlacement(null, form, ComposerTool.region)
                        val resolved = ChatActionPlacement(snapshot, form, ComposerTool.region)
                        for (tool in ComposerTool.entries) {
                            assertEquals("$scopeLabel choice(${tool.id.raw})", baseline.choice(tool), resolved.choice(tool))
                            assertEquals("$scopeLabel orders(${tool.id.raw})", baseline.orders(tool.id), resolved.orders(tool.id))
                            assertFalse("$scopeLabel released must not mark ordered: ${tool.id.raw}", resolved.orders(tool.id))
                        }
                        // Composer model style: unadopted released entry keeps native responsive width (modelVariant == null).
                        assertNull("$scopeLabel baseline modelVariant", baseline.modelVariant)
                        assertEquals("$scopeLabel modelVariant must match null baseline", baseline.modelVariant, resolved.modelVariant)
                        // Menu grouping: ReferenceFile + ReferenceSession stay combined in composer overflow menu.
                        val baselineMore = baseline.order(ComposerTool.entries.filter { baseline.choice(it) == UIPlacementVisibility.More }) { it.id }
                        val resolvedMore = resolved.order(ComposerTool.entries.filter { resolved.choice(it) == UIPlacementVisibility.More }) { it.id }
                        assertEquals("$scopeLabel more tools order", baselineMore, resolvedMore)
                        assertEquals("$scopeLabel combinesReferences", baseline.combinesReferences(baselineMore), resolved.combinesReferences(resolvedMore))
                        assertTrue("$scopeLabel combinesReferences must stay true", resolved.combinesReferences(resolvedMore))
                        assertEquals(
                            "$scopeLabel referenceShortcut",
                            baseline.referenceShortcut(hasMentions = true, otherReferences = true),
                            resolved.referenceShortcut(hasMentions = true, otherReferences = true),
                        )
                        assertEquals(
                            "$scopeLabel hasOverflow",
                            baseline.hasOverflow(hasMentions = true, otherReferences = false, dictation = true, expand = true, model = true),
                            resolved.hasOverflow(hasMentions = true, otherReferences = false, dictation = true, expand = true, model = true),
                        )
                        assertEquals("$scopeLabel native order", baseline.order(ComposerTool.entries) { it.id }, resolved.order(ComposerTool.entries) { it.id })
                        assertEquals(
                            "$scopeLabel reversed order",
                            baseline.order(ComposerTool.entries.reversed()) { it.id },
                            resolved.order(ComposerTool.entries.reversed()) { it.id },
                        )
                    }

                    else -> {
                        val surface = requireNotNull(secondaryById[regionId]) {
                            "unhandled Android region in UIPlacementsReleasedGen: $regionId"
                        }
                        val baseline = SecondaryPlacement(null, form, surface)
                        val resolved = SecondaryPlacement(snapshot, form, surface)
                        for (action in surface.actions) {
                            assertEquals("$scopeLabel choice(${action.id.raw})", baseline.choice(action), resolved.choice(action))
                            assertEquals("$scopeLabel pinned(${action.id.raw})", baseline.pinned(action), resolved.pinned(action))
                            assertEquals("$scopeLabel more(${action.id.raw})", baseline.more(action), resolved.more(action))
                            assertEquals("$scopeLabel shown(${action.id.raw})", baseline.shown(action), resolved.shown(action))
                        }
                        assertEquals("$scopeLabel native order", baseline.order(surface.actions), resolved.order(surface.actions))
                        assertEquals("$scopeLabel reversed order", baseline.order(surface.actions.reversed()), resolved.order(surface.actions.reversed()))
                        val nativeMenu = surface.actions.map { it to it.name }
                        val reversedMenu = surface.actions.reversed().map { it to it.name }
                        assertEquals("$scopeLabel native menu", baseline.menu(nativeMenu), resolved.menu(nativeMenu))
                        assertEquals("$scopeLabel reversed menu", baseline.menu(reversedMenu), resolved.menu(reversedMenu))
                    }
                }
            }
            checked.add(regionId)
        }

        assertEquals(UIPlacementsReleasedGen.regions.keys, checked)
        assertEquals(23, checked.size)
    }

    @Test
    fun sessionMenuDualEntryPointsPreserveOppositeNativeOrderWhenReleasedAndUnifyOnUserOrder() {
        val regionId = SecondaryPlacementRegion.AgentRow.region.id
        // Match #42310 released order for core/agents.row-menu (Share first, Fork mid-list, Delete before Archive).
        val releasedOrder42310 = listOf(
            SecondaryAction.AgentShare, SecondaryAction.AgentPin, SecondaryAction.AgentMute,
            SecondaryAction.AgentLinkTodo, SecondaryAction.AgentUnlinkTodo, SecondaryAction.AgentAttach,
            SecondaryAction.AgentFork, SecondaryAction.AgentRename, SecondaryAction.AgentHandOff,
            SecondaryAction.AgentSeen, SecondaryAction.AgentCopyResume, SecondaryAction.AgentCopyFolder,
            SecondaryAction.AgentClose, SecondaryAction.AgentDelete, SecondaryAction.AgentArchive,
        ).map { UIPlacementResolvedEntry(it.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Released) }

        val releasedSnapshot = allReleasedSnapshot(
            overrideEntries = mapOf(
                (regionId.raw to "android:compact") to releasedOrder42310,
                (regionId.raw to "android:regular") to releasedOrder42310,
            ),
        )

        // Live session menu: Delete before Archive (AgentsScreen.kt:1929-1930).
        val activeNative = listOf(
            SecondaryAction.AgentShare to "share",
            SecondaryAction.AgentPin to "pin",
            SecondaryAction.AgentClose to "close",
            SecondaryAction.AgentDelete to "delete",
            SecondaryAction.AgentArchive to "archive",
        )
        // Stopped session menu: Archive before Delete (AgentsScreen.kt:1159-1161).
        val stoppedNative = listOf(
            SecondaryAction.AgentShare to "share",
            null to "open-read-only",
            SecondaryAction.AgentFork to "fork",
            SecondaryAction.AgentArchive to "archive",
            SecondaryAction.AgentDelete to "delete",
        )

        for (form in UIPlacementFormFactor.entries) {
            val noLayout = SecondaryPlacement(null, form, SecondaryPlacementRegion.AgentRow)
            val released = SecondaryPlacement(releasedSnapshot, form, SecondaryPlacementRegion.AgentRow)

            assertEquals(listOf("share", "pin", "close", "delete", "archive"), noLayout.menu(activeNative))
            assertEquals(listOf("share", "open-read-only", "fork", "archive", "delete"), noLayout.menu(stoppedNative))
            assertEquals("active session menu must keep Delete before Archive when released (${form.clientScope.raw})",
                noLayout.menu(activeNative), released.menu(activeNative))
            assertEquals("stopped session menu must keep Archive before Delete when released (${form.clientScope.raw})",
                noLayout.menu(stoppedNative), released.menu(stoppedNative))

            // Once the user explicitly orders Archive before Delete, both entry points unify.
            val userArchiveFirst = releasedSnapshot.copy(
                layout = releasedSnapshot.layout.copy(
                    overrides = listOf(
                        UIPlacementBucket(
                            scope = form.clientScope,
                            regionId = regionId,
                            order = listOf(SecondaryAction.AgentArchive.id, SecondaryAction.AgentDelete.id),
                        ),
                    ),
                ),
                resolved = releasedSnapshot.resolved.orEmpty().map { bucket ->
                    if (bucket.regionId == regionId && bucket.scope == form.clientScope) {
                        bucket.copy(
                            entries = bucket.entries.filterNot {
                                it.id == SecondaryAction.AgentDelete.id || it.id == SecondaryAction.AgentArchive.id
                            } + listOf(
                                UIPlacementResolvedEntry(SecondaryAction.AgentArchive.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Override),
                                UIPlacementResolvedEntry(SecondaryAction.AgentDelete.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Override),
                            ),
                        )
                    } else bucket
                },
            )
            val unifiedArchiveFirst = SecondaryPlacement(userArchiveFirst, form, SecondaryPlacementRegion.AgentRow)
            assertEquals(listOf("share", "pin", "close", "archive", "delete"), unifiedArchiveFirst.menu(activeNative))
            assertEquals(listOf("share", "open-read-only", "fork", "archive", "delete"), unifiedArchiveFirst.menu(stoppedNative))

            // Conversely, if the user explicitly orders Delete before Archive, both entry points unify to Delete first.
            val userDeleteFirst = releasedSnapshot.copy(
                layout = releasedSnapshot.layout.copy(
                    overrides = listOf(
                        UIPlacementBucket(
                            scope = form.clientScope,
                            regionId = regionId,
                            order = listOf(SecondaryAction.AgentDelete.id, SecondaryAction.AgentArchive.id),
                        ),
                    ),
                ),
                resolved = releasedSnapshot.resolved.orEmpty().map { bucket ->
                    if (bucket.regionId == regionId && bucket.scope == form.clientScope) {
                        bucket.copy(
                            entries = bucket.entries.map { entry ->
                                if (entry.id == SecondaryAction.AgentDelete.id || entry.id == SecondaryAction.AgentArchive.id) {
                                    entry.copy(source = UIPlacementResolvedSource.Override)
                                } else entry
                            },
                        )
                    } else bucket
                },
            )
            val unifiedDeleteFirst = SecondaryPlacement(userDeleteFirst, form, SecondaryPlacementRegion.AgentRow)
            assertEquals(listOf("share", "pin", "close", "delete", "archive"), unifiedDeleteFirst.menu(activeNative))
            assertEquals(listOf("share", "open-read-only", "fork", "delete", "archive"), unifiedDeleteFirst.menu(stoppedNative))
        }
    }

    @Test
    fun workspaceBoardDualEntryPointsPreserveOppositeNativeOrderWhenReleasedAndUnifyOnUserOrder() {
        val regionId = SecondaryPlacementRegion.AgentsBoard.region.id
        // Match #42310 released order for core/agents.workspace-board-toolbar (Pin before Move).
        val releasedOrder42310 = listOf(
            UIPlacementResolvedEntry(SecondaryAction.BoardSelect.id, UIPlacementVisibility.Pinned, source = UIPlacementResolvedSource.Released),
            UIPlacementResolvedEntry(SecondaryAction.BoardRename.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Released),
            UIPlacementResolvedEntry(SecondaryAction.BoardPin.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Released),
            UIPlacementResolvedEntry(SecondaryAction.BoardReorder.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Released),
            UIPlacementResolvedEntry(SecondaryAction.BoardMove.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Released),
        )
        val releasedSnapshot = allReleasedSnapshot(
            overrideEntries = mapOf(
                (regionId.raw to "android:compact") to releasedOrder42310,
                (regionId.raw to "android:regular") to releasedOrder42310,
            ),
        )

        // Card menu: Pin before Move (WorkspaceBoardScreen.kt:1091-1160).
        val cardMenuNative = listOf(
            SecondaryAction.BoardRename to "rename",
            SecondaryAction.BoardPin to "pin",
            SecondaryAction.BoardReorder to "reorder",
            SecondaryAction.BoardMove to "move",
        )
        // Batch bar: Move before Pin (WorkspaceBoardViews.kt:425).
        val batchBarNative = listOf(SecondaryAction.BoardMove, SecondaryAction.BoardPin)

        for (form in UIPlacementFormFactor.entries) {
            val noLayout = SecondaryPlacement(null, form, SecondaryPlacementRegion.AgentsBoard)
            val released = SecondaryPlacement(releasedSnapshot, form, SecondaryPlacementRegion.AgentsBoard)

            assertEquals(listOf("rename", "pin", "reorder", "move"), noLayout.menu(cardMenuNative))
            assertEquals(listOf(SecondaryAction.BoardMove, SecondaryAction.BoardPin), noLayout.order(batchBarNative))
            assertEquals("card menu must keep Pin before Move when released (${form.clientScope.raw})",
                noLayout.menu(cardMenuNative), released.menu(cardMenuNative))
            assertEquals("batch bar must keep Move before Pin when released (${form.clientScope.raw})",
                noLayout.order(batchBarNative), released.order(batchBarNative))

            // Once the user explicitly orders Pin before Move, both card menu and batch bar unify.
            val userPinFirst = releasedSnapshot.copy(
                layout = releasedSnapshot.layout.copy(
                    overrides = listOf(
                        UIPlacementBucket(
                            scope = form.clientScope,
                            regionId = regionId,
                            order = listOf(SecondaryAction.BoardPin.id, SecondaryAction.BoardMove.id),
                        ),
                    ),
                ),
                resolved = releasedSnapshot.resolved.orEmpty().map { bucket ->
                    if (bucket.regionId == regionId && bucket.scope == form.clientScope) {
                        bucket.copy(
                            entries = bucket.entries.map { entry ->
                                if (entry.id == SecondaryAction.BoardPin.id || entry.id == SecondaryAction.BoardMove.id) {
                                    entry.copy(source = UIPlacementResolvedSource.Override)
                                } else entry
                            },
                        )
                    } else bucket
                },
            )
            val unifiedPinFirst = SecondaryPlacement(userPinFirst, form, SecondaryPlacementRegion.AgentsBoard)
            assertEquals(listOf("rename", "pin", "reorder", "move"), unifiedPinFirst.menu(cardMenuNative))
            assertEquals(listOf(SecondaryAction.BoardPin, SecondaryAction.BoardMove), unifiedPinFirst.order(batchBarNative))

            // Conversely, if the user explicitly orders Move before Pin, both card menu and batch bar unify to Move first.
            val userMoveFirst = releasedSnapshot.copy(
                layout = releasedSnapshot.layout.copy(
                    overrides = listOf(
                        UIPlacementBucket(
                            scope = form.clientScope,
                            regionId = regionId,
                            order = listOf(SecondaryAction.BoardMove.id, SecondaryAction.BoardPin.id),
                        ),
                    ),
                ),
                resolved = releasedSnapshot.resolved.orEmpty().map { bucket ->
                    if (bucket.regionId == regionId && bucket.scope == form.clientScope) {
                        bucket.copy(
                            entries = listOf(
                                UIPlacementResolvedEntry(SecondaryAction.BoardSelect.id, UIPlacementVisibility.Pinned, source = UIPlacementResolvedSource.Released),
                                UIPlacementResolvedEntry(SecondaryAction.BoardRename.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Released),
                                UIPlacementResolvedEntry(SecondaryAction.BoardMove.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Override),
                                UIPlacementResolvedEntry(SecondaryAction.BoardReorder.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Released),
                                UIPlacementResolvedEntry(SecondaryAction.BoardPin.id, UIPlacementVisibility.More, source = UIPlacementResolvedSource.Override),
                            ),
                        )
                    } else bucket
                },
            )
            val unifiedMoveFirst = SecondaryPlacement(userMoveFirst, form, SecondaryPlacementRegion.AgentsBoard)
            assertEquals(listOf("rename", "move", "reorder", "pin"), unifiedMoveFirst.menu(cardMenuNative))
            assertEquals(listOf(SecondaryAction.BoardMove, SecondaryAction.BoardPin), unifiedMoveFirst.order(batchBarNative))
        }
    }

    @Test
    fun adoptedOrOverriddenResolvedEntriesStillApplyModelVariantAndBackgroundActivity() {
        val form = UIPlacementFormFactor.Compact
        val base = allReleasedSnapshot()
        val withOverrides = base.copy(
            resolved = base.resolved.orEmpty().map { bucket ->
                when {
                    bucket.scope == form.clientScope && bucket.regionId == ComposerTool.region.id -> bucket.copy(
                        entries = bucket.entries.map { entry ->
                            if (entry.id == ComposerTool.Model.id) {
                                entry.copy(variant = ComposerModelVariant.Compact.id, source = UIPlacementResolvedSource.Override)
                            } else entry
                        },
                    )
                    bucket.scope == form.clientScope && bucket.regionId == MessageProcessBlock.region.id -> bucket.copy(
                        entries = bucket.entries.map { entry ->
                            if (entry.id == MessageProcessBlock.BackgroundActivity.id) {
                                entry.copy(visibility = UIPlacementVisibility.Pinned, source = UIPlacementResolvedSource.Adopted)
                            } else entry
                        },
                    )
                    else -> bucket
                }
            },
        )
        assertEquals(
            ComposerModelVariant.Compact,
            ChatActionPlacement(withOverrides, form, ComposerTool.region).modelVariant,
        )
        assertEquals(
            UIPlacementVisibility.Pinned,
            withOverrides.backgroundActivityVisibility(form),
        )
        assertFalse(
            BackgroundActivityFold.folds(withOverrides.backgroundActivityVisibility(form), legacyFolded = true),
        )
    }

    @Test
    fun explicitUserOrderInResolvedSplitsComposerReferencesAndSeparatesCodeRewind() {
        val form = UIPlacementFormFactor.Compact
        val base = allReleasedSnapshot()
        val withExplicitOrders = base.copy(
            layout = base.layout.copy(
                overrides = listOf(
                    UIPlacementBucket(
                        scope = form.clientScope,
                        regionId = ComposerTool.region.id,
                        order = listOf(ComposerTool.ReferenceSession.id, ComposerTool.ReferenceFile.id),
                    ),
                    UIPlacementBucket(
                        scope = form.clientScope,
                        regionId = MessageFooterAction.region.id,
                        order = listOf(MessageFooterAction.RewindCode.id, MessageFooterAction.RewindConversation.id),
                    ),
                ),
            ),
            resolved = base.resolved.orEmpty().map { bucket ->
                when {
                    bucket.scope == form.clientScope && bucket.regionId == ComposerTool.region.id -> bucket.copy(
                        entries = bucket.entries.map { entry ->
                            if (entry.id == ComposerTool.ReferenceSession.id || entry.id == ComposerTool.ReferenceFile.id) {
                                entry.copy(source = UIPlacementResolvedSource.Override)
                            } else entry
                        },
                    )
                    bucket.scope == form.clientScope && bucket.regionId == MessageFooterAction.region.id -> bucket.copy(
                        entries = bucket.entries.map { entry ->
                            if (entry.id == MessageFooterAction.RewindCode.id || entry.id == MessageFooterAction.RewindConversation.id) {
                                entry.copy(source = UIPlacementResolvedSource.Override)
                            } else entry
                        },
                    )
                    else -> bucket
                }
            },
        )
        val composer = ChatActionPlacement(withExplicitOrders, form, ComposerTool.region)
        val moreTools = composer.order(ComposerTool.entries.filter { composer.choice(it) == UIPlacementVisibility.More }) { it.id }
        assertFalse(composer.combinesReferences(moreTools))
        val footer = ChatActionPlacement(withExplicitOrders, form, MessageFooterAction.region)
        assertTrue(footer.separatesCodeRewind())
    }

    /**
     * Direct regression test for #42275 P1: real Hub `effective` buckets store final order in `entries` and omit
     * `order` (`order = null`). User-saved `layout.overrides` order must still apply across composer tools,
     * message footer/menu, and secondary menus, and produce identical results with and without `resolved`.
     */
    @Test
    fun effectiveWithoutOrderStillAppliesSavedUserOrderAcrossComposerMessageAndSecondaryMenusAndMatchesResolved() {
        val form = UIPlacementFormFactor.Compact
        val scope = form.clientScope
        val androidBinding = UIPlacementBinding(hosts = listOf("android"))

        val composerEntries = listOf(
            UIPlacementEntry(ComposerTool.Attachments.id, androidBinding, UIPlacementVisibility.Pinned),
            UIPlacementEntry(ComposerTool.LocalAttachment.id, androidBinding, UIPlacementVisibility.More),
            UIPlacementEntry(ComposerTool.ReferenceSession.id, androidBinding, UIPlacementVisibility.More),
            UIPlacementEntry(ComposerTool.ReferenceFile.id, androidBinding, UIPlacementVisibility.More),
            UIPlacementEntry(ComposerTool.Expand.id, androidBinding, UIPlacementVisibility.Pinned),
            UIPlacementEntry(ComposerTool.Dictation.id, androidBinding, UIPlacementVisibility.Pinned),
            UIPlacementEntry(ComposerTool.Model.id, androidBinding, UIPlacementVisibility.Pinned),
        )
        val footerEntries = listOf(
            UIPlacementEntry(MessageFooterAction.Quote.id, androidBinding, UIPlacementVisibility.Pinned),
            UIPlacementEntry(MessageFooterAction.Copy.id, androidBinding, UIPlacementVisibility.Pinned),
            UIPlacementEntry(MessageFooterAction.RewindCode.id, androidBinding, UIPlacementVisibility.More),
            UIPlacementEntry(MessageFooterAction.RewindConversation.id, androidBinding, UIPlacementVisibility.More),
        )
        val agentRowEntries = listOf(
            UIPlacementEntry(SecondaryAction.AgentShare.id, androidBinding, UIPlacementVisibility.More),
            UIPlacementEntry(SecondaryAction.AgentArchive.id, androidBinding, UIPlacementVisibility.More),
            UIPlacementEntry(SecondaryAction.AgentDelete.id, androidBinding, UIPlacementVisibility.More),
        )
        val boardEntries = listOf(
            UIPlacementEntry(SecondaryAction.BoardPin.id, androidBinding, UIPlacementVisibility.More),
            UIPlacementEntry(SecondaryAction.BoardMove.id, androidBinding, UIPlacementVisibility.More),
        )

        val composerOrder = listOf(
            ComposerTool.Dictation.id,
            ComposerTool.Model.id,
            ComposerTool.ReferenceSession.id,
            ComposerTool.ReferenceFile.id,
        )
        val footerOrder = listOf(
            MessageFooterAction.Quote.id,
            MessageFooterAction.Copy.id,
            MessageFooterAction.RewindCode.id,
            MessageFooterAction.RewindConversation.id,
        )
        val agentRowOrder = listOf(SecondaryAction.AgentArchive.id, SecondaryAction.AgentDelete.id)
        val boardOrder = listOf(SecondaryAction.BoardPin.id, SecondaryAction.BoardMove.id)

        val baseline = listOf(
            UIPlacementBucket(scope, ComposerTool.region.id, entries = composerEntries),
            UIPlacementBucket(scope, MessageFooterAction.region.id, entries = footerEntries),
            UIPlacementBucket(scope, SecondaryPlacementRegion.AgentRow.region.id, entries = agentRowEntries),
            UIPlacementBucket(scope, SecondaryPlacementRegion.AgentsBoard.region.id, entries = boardEntries),
        )
        val overrides = listOf(
            UIPlacementBucket(scope, ComposerTool.region.id, order = composerOrder),
            UIPlacementBucket(scope, MessageFooterAction.region.id, order = footerOrder),
            UIPlacementBucket(scope, SecondaryPlacementRegion.AgentRow.region.id, order = agentRowOrder),
            UIPlacementBucket(scope, SecondaryPlacementRegion.AgentsBoard.region.id, order = boardOrder),
        )
        // Mirrors Go server `uiplacements.Project`: `effective` carries permuted `entries` and NEVER emits `order`.
        val effectiveWithoutOrder = listOf(
            UIPlacementBucket(scope, ComposerTool.region.id, entries = composerEntries, order = null),
            UIPlacementBucket(scope, MessageFooterAction.region.id, entries = footerEntries, order = null),
            UIPlacementBucket(scope, SecondaryPlacementRegion.AgentRow.region.id, entries = agentRowEntries, order = null),
            UIPlacementBucket(scope, SecondaryPlacementRegion.AgentsBoard.region.id, entries = boardEntries, order = null),
        )

        val withoutResolved = UIPlacementSnapshot(
            layout = UIPlacementLayout(revision = UIPlacementRevision("r-eff"), baseline = baseline, overrides = overrides),
            recommendation = UIPlacementRecommendation(digest = "d-eff", baseline = baseline),
            effective = effectiveWithoutOrder,
            resolved = null,
            entryPresentation = true,
        )
        val withResolved = withoutResolved.copy(
            resolved = listOf(
                UIPlacementResolvedBucket(
                    scope = scope,
                    regionId = ComposerTool.region.id,
                    countRule = UIPlacementCountRule.Overflow,
                    entries = composerEntries.map {
                        UIPlacementResolvedEntry(it.id, requireNotNull(it.visibility), source = UIPlacementResolvedSource.Override)
                    },
                ),
                UIPlacementResolvedBucket(
                    scope = scope,
                    regionId = MessageFooterAction.region.id,
                    countRule = UIPlacementCountRule.Overflow,
                    entries = footerEntries.map {
                        UIPlacementResolvedEntry(it.id, requireNotNull(it.visibility), source = UIPlacementResolvedSource.Override)
                    },
                ),
                UIPlacementResolvedBucket(
                    scope = scope,
                    regionId = SecondaryPlacementRegion.AgentRow.region.id,
                    countRule = UIPlacementCountRule.Overflow,
                    entries = agentRowEntries.map {
                        UIPlacementResolvedEntry(it.id, requireNotNull(it.visibility), source = UIPlacementResolvedSource.Override)
                    },
                ),
                UIPlacementResolvedBucket(
                    scope = scope,
                    regionId = SecondaryPlacementRegion.AgentsBoard.region.id,
                    countRule = UIPlacementCountRule.Overflow,
                    entries = boardEntries.map {
                        UIPlacementResolvedEntry(it.id, requireNotNull(it.visibility), source = UIPlacementResolvedSource.Override)
                    },
                ),
            ),
            resolvedSupported = true,
        )

        // 1. Composer toolbar & overflow menu honor saved user order.
        val composerNativePinned = listOf(ComposerTool.Attachments, ComposerTool.Expand, ComposerTool.Model, ComposerTool.Dictation)
        val composerEff = ChatActionPlacement(withoutResolved, form, ComposerTool.region)
        val composerRes = ChatActionPlacement(withResolved, form, ComposerTool.region)
        val expectedComposerPinned = listOf(ComposerTool.Attachments, ComposerTool.Expand, ComposerTool.Dictation, ComposerTool.Model)
        assertEquals(expectedComposerPinned, composerEff.order(composerNativePinned) { it.id })
        assertEquals(expectedComposerPinned, composerRes.order(composerNativePinned) { it.id })
        val composerMoreEff = composerEff.order(ComposerTool.entries.filter { composerEff.choice(it) == UIPlacementVisibility.More }) { it.id }
        val composerMoreRes = composerRes.order(ComposerTool.entries.filter { composerRes.choice(it) == UIPlacementVisibility.More }) { it.id }
        val expectedComposerMore = listOf(ComposerTool.LocalAttachment, ComposerTool.ReferenceSession, ComposerTool.ReferenceFile)
        assertEquals(expectedComposerMore, composerMoreEff)
        assertEquals(expectedComposerMore, composerMoreRes)
        assertFalse(composerEff.combinesReferences(composerMoreEff))
        assertFalse(composerRes.combinesReferences(composerMoreRes))

        // 2. Message footer & menu honor saved user order.
        val footerNative = listOf(
            MessageFooterAction.Copy,
            MessageFooterAction.Quote,
            MessageFooterAction.RewindConversation,
            MessageFooterAction.RewindCode,
        )
        val footerEff = ChatActionPlacement(withoutResolved, form, MessageFooterAction.region)
        val footerRes = ChatActionPlacement(withResolved, form, MessageFooterAction.region)
        val expectedFooter = listOf(
            MessageFooterAction.Quote,
            MessageFooterAction.Copy,
            MessageFooterAction.RewindCode,
            MessageFooterAction.RewindConversation,
        )
        assertEquals(expectedFooter, footerEff.order(footerNative) { it.id })
        assertEquals(expectedFooter, footerRes.order(footerNative) { it.id })
        assertTrue(footerEff.separatesCodeRewind())
        assertTrue(footerRes.separatesCodeRewind())

        // 3. Secondary menus (session menu + workspace board) honor saved user order.
        val activeSessionMenu = listOf(
            SecondaryAction.AgentShare to "share",
            SecondaryAction.AgentDelete to "delete",
            SecondaryAction.AgentArchive to "archive",
        )
        val rowEff = SecondaryPlacement(withoutResolved, form, SecondaryPlacementRegion.AgentRow)
        val rowRes = SecondaryPlacement(withResolved, form, SecondaryPlacementRegion.AgentRow)
        assertEquals(listOf("share", "archive", "delete"), rowEff.menu(activeSessionMenu))
        assertEquals(listOf("share", "archive", "delete"), rowRes.menu(activeSessionMenu))

        val boardBatchBar = listOf(SecondaryAction.BoardMove, SecondaryAction.BoardPin)
        val boardEff = SecondaryPlacement(withoutResolved, form, SecondaryPlacementRegion.AgentsBoard)
        val boardRes = SecondaryPlacement(withResolved, form, SecondaryPlacementRegion.AgentsBoard)
        assertEquals(listOf(SecondaryAction.BoardPin, SecondaryAction.BoardMove), boardEff.order(boardBatchBar))
        assertEquals(listOf(SecondaryAction.BoardPin, SecondaryAction.BoardMove), boardRes.order(boardBatchBar))
    }
}
