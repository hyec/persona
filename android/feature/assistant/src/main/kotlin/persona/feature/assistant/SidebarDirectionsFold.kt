package persona.feature.assistant

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import persona.core.contracts.Session
import persona.core.contracts.SessionKey
import persona.core.contracts.api.LeaderCounts
import persona.core.designsystem.JIcon
import persona.core.designsystem.JStatusDot
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Status
import persona.core.designsystem.Tokens
import persona.core.designsystem.foldToggle
import persona.core.designsystem.icons.PersonaIcons
import persona.core.domain.tasks.waitsInBackground

/**
 * Visible and overflow-folded subsets of sidebar Directions (aligned with Web `web/src/lib/sidebar-directions.ts`).
 */
internal data class VisibleDirectionsPlan<T>(
    val visible: List<T>,
    val hidden: List<T>,
    val hasOverflow: Boolean,
)

/**
 * Splits [directions] into visible and overflow-folded slices while keeping [activeId] reachable even when it sits
 * beyond [maxVisible], without mutating the underlying direction order.
 */
internal fun partitionVisibleDirections(
    directions: List<Session>,
    maxVisible: Int,
    expanded: Boolean,
    activeId: String? = null,
): VisibleDirectionsPlan<Session> {
    if (maxVisible <= 0 || directions.size <= maxVisible) {
        return VisibleDirectionsPlan(visible = directions, hidden = emptyList(), hasOverflow = false)
    }
    if (expanded) {
        return VisibleDirectionsPlan(visible = directions, hidden = emptyList(), hasOverflow = true)
    }
    val head = directions.take(maxVisible)
    val tail = directions.drop(maxVisible)
    val activeOverflow = activeId?.let { id -> tail.firstOrNull { it.sessionId == id } }
    if (activeOverflow != null) {
        val hidden = tail.filterNot { it.sessionId == activeOverflow.sessionId }
        return VisibleDirectionsPlan(
            visible = head + activeOverflow,
            hidden = hidden,
            hasOverflow = hidden.isNotEmpty(),
        )
    }
    return VisibleDirectionsPlan(
        visible = head,
        hidden = tail,
        hasOverflow = tail.isNotEmpty(),
    )
}

/** Resolves the currently selected direction's opaque [Session.sessionId], matching row selection semantics. */
internal fun activeDirectionId(
    groups: ConversationGroups,
    active: SessionKey?,
    shadedPlace: String?,
    merged: Boolean,
    shadeConversations: Boolean,
): String? = groups.directions.firstOrNull { session ->
    val external = groups.externalDirections[session.sessionId]
    val target = external?.target
    when {
        external == null -> shadeConversations && session.key == active
        target == null || merged -> false
        shadedPlace != null -> shadedPlace == AssistantSidebarShade.agent(target)
        else -> shadeConversations && target == active
    }
}?.sessionId

/**
 * Resolves the selected Pinned row's globally unique key path (`"<machineId>/<sessionId>"`, or `"/<directionId>"` for
 * an orthogonal external direction), else null (main, Recent, place root). The four-branch selection matches
 * [activeDirectionId] so external direction rows in the orthogonal Pinned section (whose `machineId` is blank) reveal
 * on the Agent shade, while the machine prefix keeps same-named sessions on different computers distinct.
 */
internal fun activePinnedId(
    groups: ConversationGroups,
    active: SessionKey?,
    shadedPlace: String?,
    merged: Boolean,
    shadeConversations: Boolean,
): String? = groups.pinned.firstOrNull { session ->
    val external = groups.externalDirections[session.sessionId]
    val target = external?.target
    when {
        external == null -> shadeConversations && session.key == active
        target == null || merged -> false
        shadedPlace != null -> shadedPlace == AssistantSidebarShade.agent(target)
        else -> shadeConversations && target == active
    }
}?.key?.path

/**
 * Compact folded state tally across a set of Directions (aligned with Web `FoldedCounts` / `StateTally` priority:
 * `needs_you` > `bg_waiting` > `working` > `unread`).
 */
internal data class DirectionFoldedCounts(
    val needsYou: Int = 0,
    val backgroundWaiting: Int = 0,
    val working: Int = 0,
    val unread: Int = 0,
) {
    val hasAny: Boolean get() = needsYou > 0 || backgroundWaiting > 0 || working > 0 || unread > 0
}

internal fun directionFoldedCounts(
    entries: List<Session>,
    counts: Map<String, LeaderCounts>,
    externalDirectionIds: Set<String> = emptySet(),
): DirectionFoldedCounts {
    var needsYou = 0
    var backgroundWaiting = 0
    var working = 0
    var unread = 0
    for (entry in entries) {
        val dc = counts[entry.sessionId]
        val isExternal = entry.sessionId in externalDirectionIds
        val status = if (isExternal) null else entry.conversationStatus()
        when {
            status == Status.NeedsYou || (dc?.needsYou ?: 0) > 0 -> needsYou++
            !isExternal && entry.waitsInBackground -> backgroundWaiting++
            status == Status.Working || dc?.running == true -> working++
            status == Status.Unread -> unread++
        }
    }
    return DirectionFoldedCounts(
        needsYou = needsYou,
        backgroundWaiting = backgroundWaiting,
        working = working,
        unread = unread,
    )
}

/**
 * Compact folded tally across the Pinned section, using the same `needs_you > bg_waiting > working > unread` priority as
 * [directionFoldedCounts]. Leader and external rows read [ConversationGroups.counts]; an ordinary pinned conversation
 * has no leader count row, so its subtask activity comes from [ConversationGroups.conversationHome] (running and the
 * needs-you total shared with the expanded row's label), merged with the conversation's own state.
 */
internal fun pinnedFoldedCounts(groups: ConversationGroups): DirectionFoldedCounts {
    var needsYou = 0
    var backgroundWaiting = 0
    var working = 0
    var unread = 0
    for (entry in groups.pinned) {
        val counts = groups.counts[entry.sessionId]
        val isExternal = entry.sessionId in groups.externalDirections
        val isLeader = !isExternal && entry.sessionId in groups.leaderIds
        val status = if (isExternal) null else entry.conversationStatus()
        val home = if (isExternal || isLeader) null else groups.conversationHome(entry)
        val homeNeedsYou = home?.needsYouWithLooseRequests() ?: 0
        when {
            status == Status.NeedsYou || (counts?.needsYou ?: 0) > 0 || homeNeedsYou > 0 -> needsYou++
            !isExternal && entry.waitsInBackground -> backgroundWaiting++
            status == Status.Working || counts?.running == true || home?.running == true -> working++
            status == Status.Unread -> unread++
        }
    }
    return DirectionFoldedCounts(
        needsYou = needsYou,
        backgroundWaiting = backgroundWaiting,
        working = working,
        unread = unread,
    )
}

/**
 * Edge-triggered fold state for the Directions section (aligned with Web `useFolded("directions", false, { holds })`):
 * - Entering a Direction (or switching to a different Direction id) visually reveals the section without overwriting
 *   the persisted [directionsFolded] preference.
 * - Navigating away from Directions (`heldDirectionId == null`) restores the saved fold preference.
 * - Tapping the heading toggles the visible state, clears the temporary hold, and persists the new choice.
 */
@Composable
internal fun rememberDirectionsFoldState(
    directionsFolded: Boolean,
    onDirectionsFoldedChange: (Boolean) -> Unit,
    heldDirectionId: String?,
    forceOpen: Boolean = false,
): NarrowChatsFoldState {
    var heldOpen by remember { mutableStateOf(heldDirectionId != null) }
    var lastHeldId by remember { mutableStateOf(heldDirectionId) }
    if (lastHeldId != heldDirectionId) {
        lastHeldId = heldDirectionId
        heldOpen = heldDirectionId != null
    }
    val open = forceOpen || heldOpen || !directionsFolded
    return NarrowChatsFoldState(
        open = open,
        toggle = {
            if (!forceOpen) {
                val nextFolded = open
                heldOpen = false
                onDirectionsFoldedChange(nextFolded)
            }
        },
    )
}

/**
 * Fold states for the sidebar's Directions and Pinned sections, plus the resolved active Direction id. Both sections
 * share the same edge-triggered hold machine and their own device-persisted preference; owning the state here keeps the
 * large [AssistantDrawer] composable from growing its own `remember` count.
 */
internal class SidebarSectionFoldStates(
    val directions: NarrowChatsFoldState,
    val pinned: NarrowChatsFoldState,
    val activeDirectionId: String?,
)

@Composable
internal fun rememberSidebarSectionFoldStates(
    foldStore: SidebarFoldStore,
    groups: ConversationGroups,
    active: SessionKey?,
    shadedPlace: String?,
    merged: Boolean,
    shadeConversations: Boolean,
    forceOpen: Boolean = false,
): SidebarSectionFoldStates {
    var directionsFolded by remember { mutableStateOf(foldStore.directionsFolded) }
    var pinnedFolded by remember { mutableStateOf(foldStore.pinnedFolded) }
    val activeDirectionId = remember(groups, active, shadedPlace, merged, shadeConversations) {
        activeDirectionId(groups, active, shadedPlace, merged, shadeConversations)
    }
    val activePinnedId = remember(groups, active, shadedPlace, merged, shadeConversations) {
        activePinnedId(groups, active, shadedPlace, merged, shadeConversations)
    }
    val directions = rememberDirectionsFoldState(
        directionsFolded = directionsFolded,
        onDirectionsFoldedChange = { directionsFolded = it; foldStore.setDirectionsFolded(it) },
        heldDirectionId = activeDirectionId,
        forceOpen = forceOpen,
    )
    val pinned = rememberDirectionsFoldState(
        directionsFolded = pinnedFolded,
        onDirectionsFoldedChange = { pinnedFolded = it; foldStore.setPinnedFolded(it) },
        heldDirectionId = activePinnedId,
        forceOpen = forceOpen,
    )
    return SidebarSectionFoldStates(directions, pinned, activeDirectionId)
}

/** Compact status tally rendered on collapsed Directions headings and folded overflow rows (`StateTally`). */
@Composable
internal fun DirectionsStateTally(
    counts: DirectionFoldedCounts,
    modifier: Modifier = Modifier,
) {
    if (!counts.hasAny) return
    val palette = PersonaTheme.palette
    val separator = stringResource(R.string.assistant_directions_list_separator)
    val parts = buildList {
        if (counts.needsYou > 0) {
            add(pluralStringResource(
                persona.core.designsystem.R.plurals.designsystem_core_count_needs_you,
                counts.needsYou,
                counts.needsYou,
            ))
        }
        if (counts.backgroundWaiting > 0) {
            add(stringResource(
                persona.core.designsystem.R.string.designsystem_count_waiting_background,
                counts.backgroundWaiting,
            ))
        }
        if (counts.working > 0) {
            add(pluralStringResource(
                persona.core.designsystem.R.plurals.designsystem_core_count_working,
                counts.working,
                counts.working,
            ))
        }
        if (counts.unread > 0) {
            add(pluralStringResource(
                persona.core.designsystem.R.plurals.designsystem_core_count_unread,
                counts.unread,
                counts.unread,
            ))
        }
    }
    val spoken = stringResource(R.string.assistant_directions_folded_chats, parts.joinToString(separator))
    Row(
        modifier = modifier.semantics(mergeDescendants = true) { contentDescription = spoken },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        if (counts.needsYou > 0) {
            TallyItem(
                count = counts.needsYou,
                color = palette.status(Status.NeedsYou).text,
            ) {
                JStatusDot(Status.NeedsYou, size = Tokens.Size.dotS, breathes = false)
            }
        }
        if (counts.backgroundWaiting > 0) {
            TallyItem(
                count = counts.backgroundWaiting,
                color = palette.backgroundWaiting.text,
            ) {
                JIcon(
                    icon = PersonaIcons.backgroundWaiting,
                    contentDescription = null,
                    size = Tokens.Size.markXS,
                    tint = palette.backgroundWaiting.dot,
                    decorative = true,
                )
            }
        }
        if (counts.working > 0) {
            TallyItem(
                count = counts.working,
                color = palette.status(Status.Working).text,
            ) {
                JStatusDot(Status.Working, size = Tokens.Size.dotS, spinning = true, breathes = false)
            }
        }
        if (counts.unread > 0) {
            TallyItem(
                count = counts.unread,
                color = palette.status(Status.Unread).text,
            ) {
                JStatusDot(Status.Unread, size = Tokens.Size.dotS, breathes = false)
            }
        }
    }
}

@Composable
private fun TallyItem(
    count: Int,
    color: androidx.compose.ui.graphics.Color,
    mark: @Composable () -> Unit,
) {
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xxs),
    ) {
        mark()
        Text(
            text = count.toString(),
            style = PersonaTheme.type.micro,
            color = color,
            maxLines = 1,
            softWrap = false,
        )
    }
}

/**
 * Collapsible indented subsection heading shared by Directions and Pinned (matching [NarrowRecentSubHeading] and Web
 * `SidebarDirections.tsx`): the chevron hugs the title, and a compact [DirectionsStateTally] appears on the trailing
 * edge while collapsed.
 */
@Composable
internal fun NarrowCollapsibleSubHeading(
    label: String,
    open: Boolean,
    tally: DirectionFoldedCounts?,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
    headingTestTag: String? = null,
    tallyTestTag: String? = null,
) {
    val palette = PersonaTheme.palette
    Row(
        modifier = modifier.fillMaxWidth().padding(start = Tokens.Space.m, top = Tokens.Space.s),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            modifier = Modifier
                .weight(1f)
                .heightIn(min = Tokens.MinTouch.android)
                .clip(PersonaTheme.shapes.controlShape)
                .foldToggle(open = open, onToggle = onToggle)
                .semantics { heading() }
                .then(if (headingTestTag != null) Modifier.testTag(headingTestTag) else Modifier)
                .padding(horizontal = Tokens.Space.s),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
        ) {
            Text(
                text = label,
                modifier = Modifier.weight(1f, fill = false),
                style = PersonaTheme.type.caption.copy(fontWeight = FontWeight.SemiBold),
                color = palette.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            JIcon(
                icon = if (open) PersonaIcons.expand else PersonaIcons.disclosure,
                contentDescription = null,
                size = Tokens.Size.markXS,
                tint = palette.ink3,
                decorative = true,
            )
        }
        if (!open && tally != null && tally.hasAny) {
            DirectionsStateTally(
                counts = tally,
                modifier = (if (tallyTestTag != null) Modifier.testTag(tallyTestTag) else Modifier)
                    .padding(end = Tokens.Space.s),
            )
        }
    }
}

/** Directions heading backed by [NarrowCollapsibleSubHeading]; keeps its original label and test tags. */
@Composable
internal fun NarrowDirectionsSubHeading(
    open: Boolean,
    tally: DirectionFoldedCounts?,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
    headingTestTag: String? = "sidebar-directions-heading",
) {
    NarrowCollapsibleSubHeading(
        label = stringResource(R.string.assistant_directions),
        open = open,
        tally = tally,
        onToggle = onToggle,
        modifier = modifier,
        headingTestTag = headingTestTag,
        tallyTestTag = "sidebar-directions-folded-tally",
    )
}

/**
 * Compact disclosure row at the end of visible Directions (`Show M more` / `Show less`), carrying a trailing
 * [DirectionsStateTally] for the overflow directions while collapsed.
 */
@Composable
internal fun DirectionsOverflowToggleRow(
    hiddenCount: Int,
    expanded: Boolean,
    overflowTally: DirectionFoldedCounts?,
    onToggle: () -> Unit,
    narrowDrawer: Boolean,
    modifier: Modifier = Modifier,
) {
    val palette = PersonaTheme.palette
    val label = if (expanded) {
        stringResource(R.string.assistant_directions_show_less)
    } else {
        stringResource(R.string.assistant_directions_show_more, hiddenCount)
    }
    Row(
        modifier = modifier
            .fillMaxWidth()
            .then(if (narrowDrawer) Modifier.padding(start = Tokens.Space.m) else Modifier)
            .heightIn(min = Tokens.MinTouch.android)
            .clip(PersonaTheme.shapes.controlShape)
            .foldToggle(open = expanded, onToggle = onToggle)
            .testTag("sidebar-directions-overflow-toggle")
            .padding(
                horizontal = if (narrowDrawer) Tokens.Space.s else Tokens.Space.m,
                vertical = Tokens.Space.xs,
            ),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        Row(
            modifier = Modifier.weight(1f),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
        ) {
            Text(
                text = label,
                modifier = Modifier.weight(1f, fill = false),
                style = PersonaTheme.type.caption.copy(fontWeight = FontWeight.Medium),
                color = palette.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            JIcon(
                icon = if (expanded) PersonaIcons.collapse else PersonaIcons.expand,
                contentDescription = null,
                size = Tokens.Size.markXS,
                tint = palette.ink3,
                decorative = true,
            )
        }
        if (!expanded && overflowTally != null && overflowTally.hasAny) {
            DirectionsStateTally(
                counts = overflowTally,
                modifier = Modifier.testTag("sidebar-directions-overflow-tally"),
            )
        }
    }
}
