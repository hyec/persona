package persona.feature.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.LayoutDirection
import kotlinx.coroutines.delay
import persona.core.contracts.Machine
import persona.core.contracts.AnswerDelivery
import persona.core.contracts.Interaction
import persona.core.contracts.Resolution
import persona.core.domain.answer.AnswerAction
import persona.core.domain.answer.AnswerBuilder
import persona.core.domain.answer.AnswerContext
import persona.core.domain.answer.AnswerDraft
import persona.core.domain.answer.RequestExpiry
import persona.core.domain.answer.ScreenAnswers
import persona.core.domain.answer.ScreenOptionKind
import persona.core.domain.answer.hasFieldsForm
import persona.core.domain.answer.parseReadOnlyQuestions
import persona.core.domain.tasks.SessionReviewCardModel
import persona.core.domain.tasks.SessionReviewPresentation
import persona.core.designsystem.AssistantTrayEntry
import persona.core.designsystem.AssistantTrayTone
import persona.core.designsystem.DecisionDock
import persona.core.designsystem.DecisionDockHeader
import persona.core.designsystem.JIconButton
import persona.core.designsystem.JSheet
import persona.core.designsystem.JTextButton
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Tokens
import persona.core.designsystem.icons.PersonaIcons
import persona.core.designsystem.text
import java.time.Instant

@Composable
internal fun ToDecideEntry(ids: List<String>, state: ToDecideState, showing: Boolean, onShow: () -> Unit) {
    if (ids.isEmpty()) return
    val arrived = state.newSinceCollapse(ids)
    val title = if (arrived == 0) stringResource(R.string.chat_to_decide)
        else stringResource(R.string.chat_to_decide_arrived, arrived)
    AssistantTrayEntry(title, ids.size, AssistantTrayTone.Pending, showing,
        stringResource(if (showing) R.string.chat_tray_expanded else R.string.chat_tray_collapsed),
        { if (showing) state.collapse(ids) else onShow() }, Modifier.testTag("assistant-entry-to-decide"),
        hint = stringResource(R.string.chat_tray_hint_to_decide))
}

@Composable
@OptIn(ExperimentalLayoutApi::class)
internal fun ToDecidePanel(
    card: ToDecideCard, ids: List<String>, index: Int, state: ToDecideState, height: Dp,
    machine: Machine?, busy: Boolean, uncertain: Boolean, linkVisible: Boolean, blocked: String?,
    onViewSource: (() -> Unit)?, onAnswer: (Resolution) -> Unit,
    modifier: Modifier = Modifier,
    onOverlay: (Boolean) -> Unit = {}, suggestion: (@Composable (Interaction) -> Unit)? = null,
    onDiscardLocal: (() -> Unit)? = null,
    onStop: (() -> Unit)? = null,
    stopping: Boolean = false,
) {
    val request = card.request
    var full by rememberSaveable(request.id) { mutableStateOf(false) }
    val overlayChanged by rememberUpdatedState(onOverlay)
    LaunchedEffect(LocalChatLinkOpening.current) { full = false }
    LaunchedEffect(full) { overlayChanged(full) }
    DisposableEffect(Unit) { onDispose { overlayChanged(false) } }
    val now by produceState(Instant.now(), request.id) { while (true) { value = Instant.now(); delay(1_000) } }
    val currentAnswer by rememberUpdatedState(onAnswer)
    val cancellationGuard = rememberQuestionCancellationTapGuard(request.id)
    val kind = request.toDecisionKind()
    val direction = LocalLayoutDirection.current
    val select = { step: Int -> state.select(ids, index + step) }
    val terminalOnly = request.isTerminalOnly
    val noSkip = if (terminalOnly) null else request.toDecideSkipReason()
    val requestBlock = if (terminalOnly) null else resolveRequestApprovalBlockedReason(request, blocked)
    val canAnswer = requestBlock == null && !busy && !request.answerLocked && !request.isSupervisorHeld && !terminalOnly &&
        (!uncertain || request.answerDeliveryState != null) && !linkVisible && !RequestExpiry.expired(request.expiresAt, now)
    val skip = if (canAnswer && noSkip == null) AnswerBuilder.build(request, AnswerAction.CancelQuestion, AnswerDraft()).resolution else null
    val reviewModel = remember(request) { SessionReviewPresentation.cardOf(request) }
    val actions: @Composable (Boolean, () -> Unit) -> Unit = { fullPage, collapse ->
        FlowRow(horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs)) {
            if (onViewSource != null) JTextButton(stringResource(R.string.chat_to_decide_view_source), onViewSource)
            if (!terminalOnly && (skip != null || noSkip != null || request.canCancel == true)) JTextButton(
                stringResource(R.string.chat_to_decide_skip), { skip?.let(currentAnswer) },
                modifier = Modifier.questionCancellationTapGuard(cancellationGuard), enabled = skip != null,
            )
            if (onDiscardLocal != null && !request.isSupervisorHeld && !terminalOnly && request.isLocalDiscard(requestBlock)) JTextButton(
                stringResource(R.string.chat_card_discard_local), onDiscardLocal, enabled = !busy && !linkVisible && !request.answerLocked,
            )
            JTextButton(
                stringResource(if (fullPage) R.string.chat_request_collapse_full else persona.core.designsystem.R.string.designsystem_collapse),
                collapse,
            )
        }
        noSkip?.let {
            Text(stringResource(when (it) {
                ToDecideSkipReason.Terminal -> R.string.chat_to_decide_skip_terminal
                ToDecideSkipReason.Permission -> R.string.chat_to_decide_skip_permission
                ToDecideSkipReason.Plan -> R.string.chat_to_decide_skip_plan
            }), style = PersonaTheme.type.caption, color = PersonaTheme.palette.cautionText)
        }
    }
    var dockFocused by remember(request.id) { mutableStateOf(false) }
    val compact = height < Tokens.Size.box150
    val keepInlineDock = dockFocused || request.keepsInlineInputDock()
    val compactDock = keepInlineDock && height < Tokens.Size.box150 + Tokens.MinTouch.android
    if (compact && !keepInlineDock) Row(modifier.fillMaxWidth().padding(horizontal = Tokens.Space.m),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs)) {
        Text(stringResource(R.string.chat_to_decide_position, index + 1, ids.size), style = PersonaTheme.type.caption,
            color = PersonaTheme.palette.ink2)
        JTextButton(stringResource(persona.core.designsystem.R.string.designsystem_decision_open_full), { full = true })
    } else Column(modifier.heightIn(max = height)
        .onFocusChanged { dockFocused = it.hasFocus }
        .testTag("to-decide-panel").pointerInput(ids, index, direction) {
            if (ids.size < 2) return@pointerInput
            var distance = 0f
            detectHorizontalDragGestures(onDragStart = { distance = 0f }, onDragEnd = {
                val forward = if (direction == LayoutDirection.Ltr) -distance else distance
                val threshold = Tokens.MinTouch.android.toPx()
                when {
                    forward > threshold -> select(1)
                    forward < -threshold -> select(-1)
                }
            }) { _, delta -> distance += delta }
        }
    ) {
        val reviewKicker = reviewModel?.let { sessionReviewKicker(it) }
        val fallbackTitle = when {
            terminalOnly && request.kind == "question" && parseReadOnlyQuestions(request).size > 1 ->
                stringResource(R.string.chat_card_questions_title)
            request.kind == "permission" -> semanticPermissionTitle(request)
            else -> request.headline.text()
        }
        val dockHeadline = toDecideReviewHeadline(reviewModel, fallbackTitle)
        val dockKicker = if (compactDock) null else toDecideReviewKicker(card.title, reviewKicker)
        val expiresLabel = RequestExpiry.label(request.expiresAt, now)?.text()
        if (ids.size > 1 && !compactDock) ToDecidePosition(ids.size, index, select, Modifier.padding(horizontal = Tokens.Space.m))
        key(request.id) {
            // Scroll the multi-line kicker, headline, and card action bar together with the body when docked so
            // tall headers never crush the scrollable body into a 1-2 line slit on mobile (#50396). When the
            // full-page sheet is open (`full == true`) the inline editor unmounts and DecisionDock keeps its header.
            DecisionDock(
                kind, dockHeadline, Modifier.weight(1f, fill = false), onExpand = { full = true },
                expires = expiresLabel,
                kicker = dockKicker,
                wholeLinks = request.showsWholeCardLinks,
                pinHeader = full,
            ) {
                if (!full) {
                    ToDecideEditor(
                        request = request,
                        reviewModel = reviewModel,
                        machine = machine,
                        busy = busy,
                        uncertain = uncertain,
                        fullPage = false,
                        linkVisible = linkVisible,
                        requestBlock = requestBlock,
                        onExpand = { full = true },
                        onAnswer = currentAnswer,
                        onStop = onStop,
                        stopping = stopping,
                    ) {
                        DecisionDockHeader(
                            kind = kind,
                            headline = dockHeadline,
                            expires = expiresLabel,
                            onExpand = { full = true },
                            kicker = dockKicker,
                            wholeLinks = request.showsWholeCardLinks,
                        )
                        Spacer(Modifier.height(Tokens.Space.s))
                        if (!compactDock) {
                            actions(false) { state.collapse(ids) }
                            Spacer(Modifier.height(Tokens.Space.xs))
                        }
                    }
                }
            }
            if (!full && !compactDock) suggestion?.invoke(request)
        }
    }
    if (full) {
        val fullFallbackTitle = when {
            terminalOnly && request.kind == "question" && parseReadOnlyQuestions(request).size > 1 ->
                stringResource(R.string.chat_card_questions_title)
            request.kind == "permission" -> semanticPermissionTitle(request)
            else -> request.headline.text()
        }
        val fullTitle = toDecideReviewHeadline(reviewModel, fullFallbackTitle)
        JSheet(onDismiss = { full = false }, title = fullTitle) {
            Column(Modifier.fillMaxHeight().imePadding()) {
                if (ids.size > 1) ToDecidePosition(ids.size, index, select)
                ToDecideEditor(
                    request = request,
                    reviewModel = reviewModel,
                    machine = machine,
                    busy = busy,
                    uncertain = uncertain,
                    fullPage = true,
                    linkVisible = linkVisible,
                    requestBlock = requestBlock,
                    onExpand = { full = true },
                    onAnswer = currentAnswer,
                    onStop = onStop,
                    stopping = stopping,
                ) {
                    actions(true) { full = false }
                    Spacer(Modifier.height(Tokens.Space.xs))
                }
            }
        }
    }
}

@Composable
private fun ToDecideEditor(
    request: Interaction,
    reviewModel: SessionReviewCardModel?,
    machine: Machine?,
    busy: Boolean,
    uncertain: Boolean,
    fullPage: Boolean,
    linkVisible: Boolean,
    requestBlock: String?,
    onExpand: () -> Unit,
    onAnswer: (Resolution) -> Unit,
    onStop: (() -> Unit)?,
    stopping: Boolean,
    bodyHeader: @Composable ColumnScope.() -> Unit,
) {
    if (reviewModel != null) {
        SessionReviewCard(
            interaction = request,
            model = reviewModel,
            busy = busy,
            uncertain = uncertain,
            full = fullPage,
            linkVisible = linkVisible,
            blockedReason = requestBlock,
            onResolve = onAnswer,
            onStop = onStop,
            stopping = stopping,
            bodyHeader = bodyHeader,
        )
    } else {
        val onInterrupt = if (requestBlock == null) ({
            onAnswer(Resolution(action = AnswerDelivery.INTERRUPT_AND_DELIVER_ACTION))
        }) else null
        RequestEditor(
            request = request,
            machine = machine,
            busy = busy,
            uncertain = uncertain,
            full = fullPage,
            linkVisible = linkVisible,
            blockedReason = requestBlock,
            onExpand = onExpand,
            terminalHelp = false,
            onInterrupt = onInterrupt,
            onStop = onStop,
            stopping = stopping,
            bodyHeader = bodyHeader,
        ) { action, draft, read ->
            AnswerBuilder.build(request, action, draft, AnswerContext(fullPlanRead = read)).resolution?.let(onAnswer)
        }
    }
}

internal fun toDecideReviewHeadline(reviewModel: SessionReviewCardModel?, fallback: String): String =
    reviewModel?.title?.takeIf(String::isNotBlank) ?: fallback

internal fun toDecideReviewKicker(cardTitle: String?, reviewKicker: String?): String? {
    val base = cardTitle?.trim()?.takeIf(String::isNotEmpty)
    val review = reviewKicker?.trim()?.takeIf(String::isNotEmpty)
    return when {
        base != null && review != null && !review.contains(base) && !base.contains(review) -> "$base · $review"
        review != null -> review
        else -> base
    }
}

@Composable
private fun ToDecidePosition(count: Int, index: Int, select: (Int) -> Unit, modifier: Modifier = Modifier) {
    Row(modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically) {
        JIconButton(PersonaIcons.back, stringResource(R.string.chat_to_decide_previous), { select(-1) }, enabled = index > 0)
        Row(horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xxs), verticalAlignment = Alignment.CenterVertically) {
            for (dot in toDecideDots(count, index)) Box(Modifier.size(Tokens.Space.xs).background(
                if (dot == index) PersonaTheme.palette.accent else PersonaTheme.palette.ink3, CircleShape,
            ))
        }
        Text(stringResource(R.string.chat_to_decide_position, index + 1, count), color = PersonaTheme.palette.ink2,
            style = PersonaTheme.type.caption, maxLines = 1)
        JIconButton(PersonaIcons.forward, stringResource(R.string.chat_to_decide_next), { select(1) }, enabled = index + 1 < count)
    }
}

/**
 * Whether [ToDecidePanel] must keep [DecisionDock] mounted even when available height drops below
 * [Tokens.Size.box150] (for example when the IME opens for an inline password or form field).
 */
internal fun Interaction.keepsInlineInputDock(): Boolean = when (kind) {
    "permission" -> isSecretRun || isCommandInputPermission || hasFieldsForm
    "elicitation" -> elicitation?.mode == "form"
    "screen" -> secret == true ||
        dialog?.options?.any { it.kind == "type_something" } == true ||
        (dialog == null && ScreenAnswers.parse(screen.orEmpty())?.options?.any { it.kind == ScreenOptionKind.TypeSomething } == true)
    "question" -> questions.orEmpty().any { it.options.isEmpty() }
    else -> false
}
