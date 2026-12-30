@file:OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)

package persona.feature.assistant

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import dagger.hilt.android.EntryPointAccessors
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import persona.core.contracts.SessionKey
import persona.core.contracts.TokenFormat
import persona.core.contracts.api.AnnualReview
import persona.core.contracts.api.AnnualReviewMonth
import persona.core.contracts.api.AnnualReviewProject
import persona.core.contracts.api.AssistantConversations
import persona.core.contracts.api.UsageHistoryApi
import persona.core.contracts.api.UsageTokens
import persona.core.designsystem.AgentMarkSpec
import persona.core.designsystem.GroupPosition
import persona.core.designsystem.JAgentMark
import persona.core.designsystem.JButton
import persona.core.designsystem.JButtonKind
import persona.core.designsystem.JButtonSize
import persona.core.designsystem.JCard
import persona.core.designsystem.JFullScreen
import persona.core.designsystem.JGroupItem
import persona.core.designsystem.JHue
import persona.core.designsystem.JIcon
import persona.core.designsystem.JIconButton
import persona.core.designsystem.JLinearProgress
import persona.core.designsystem.JNotice
import persona.core.designsystem.JRow
import persona.core.designsystem.JSectionHeader
import persona.core.designsystem.JSegmentedShareBar
import persona.core.designsystem.JStat
import persona.core.designsystem.JStatGrid
import persona.core.designsystem.JTag
import persona.core.designsystem.JTextButton
import persona.core.designsystem.JTextField
import persona.core.designsystem.LocalizedFormats
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Status
import persona.core.designsystem.Tokens
import persona.core.designsystem.Tone
import persona.core.designsystem.currentLocale
import persona.core.designsystem.hue
import persona.core.designsystem.icons.PersonaIcons
import persona.core.designsystem.icons.PhIcon
import persona.core.designsystem.series
import persona.core.domain.models.AgentModelPanel
import persona.core.navigation.ChatRoute
import persona.core.navigation.ConversationKind
import persona.core.navigation.Navigator
import java.time.LocalDate
import java.time.ZoneId
import java.util.Locale

private const val ANNUAL_REVIEW_TOP_LIMIT = 5
private const val ANNUAL_REVIEW_HERO_RATIO = 16f / 9f

/** Callbacks required to start a standalone annual-letter conversation and open it. */
internal data class AnnualReviewLetterActions(
    val seenScope: CoroutineScope,
    val startConversation: suspend () -> SessionKey,
    val sendMessage: suspend (SessionKey, String, String) -> Unit,
    val onOpened: (SessionKey) -> Unit,
)

private data class AnnualReviewKindItem(
    val labelRes: Int,
    val value: Long,
    val color: Color,
)

private data class AnnualReviewBreakdownItem(
    val key: String,
    val name: String,
    val tokens: Long,
    val icon: PhIcon? = null,
    val agentMark: AgentMarkSpec? = null,
)

/**
 * Lazy, window-gated host mounted inside [AssistantScreen]. Outside Dec 20 - Jan 10 local dates it does no network
 * work; inside the window it checks once per session and presents [AnnualReviewSheet] when the hub asks to auto-show.
 */
@Composable
internal fun AssistantAnnualReviewHost(
    api: UsageHistoryApi?,
    enabled: Boolean,
    scopeKey: String,
    seenScope: CoroutineScope,
    startConversation: suspend () -> SessionKey,
    sendMessage: suspend (SessionKey, String, String) -> Unit,
    onOpened: (SessionKey) -> Unit,
    today: () -> LocalDate = { LocalDate.now() },
) {
    if (!enabled || api == null) return
    val model = remember(api, scopeKey) { AnnualReviewModel(api = api, scopeKey = scopeKey, today = today) }
    val state by model.state.collectAsStateWithLifecycle()
    LaunchedEffect(model) {
        model.checkAutoShow()
    }
    val review = state.review
    if (state.visible && review != null) {
        AnnualReviewSheet(
            review = review,
            sending = state.sending,
            sendError = state.sendError,
            onDismiss = { model.dismiss(seenScope) },
            onSendLetter = { prompt ->
                model.sendLetter(
                    prompt = prompt,
                    seenScope = seenScope,
                    startConversation = startConversation,
                    sendMessage = sendMessage,
                    onOpened = onOpened,
                )
            },
        )
    }
}

/** Resolves letter-delivery actions for [UsageCalendarDestination] using Hilt when running inside the app. */
@Composable
internal fun rememberUsageAnnualReviewLetterActions(
    host: AssistantHostBindings?,
    navigator: Navigator,
): AnnualReviewLetterActions? {
    val context = LocalContext.current.applicationContext
    val fallbackScope = rememberCoroutineScope()
    val entryPoint = remember(context) {
        runCatching { EntryPointAccessors.fromApplication(context, AssistantEntryPoint::class.java) }.getOrNull()
    }
    val conversations = (host?.conversations as? AssistantConversations) ?: entryPoint?.assistantConversations()
    val sender = entryPoint?.messageSender()
    val seenScope = host?.coroutineScope ?: fallbackScope
    if (conversations == null || sender == null) return null
    return remember(conversations, sender, seenScope, navigator) {
        AnnualReviewLetterActions(
            seenScope = seenScope,
            startConversation = { conversations.startConversation() },
            sendMessage = { key, text, clientId -> sender.send(key, text, clientId) },
            onOpened = { key ->
                navigator.navigate(ChatRoute(key.machineId, key.sessionId, ConversationKind.Assistant))
                seenScope.launch { assistantAttempt { conversations.refresh() } }
            },
        )
    }
}

/** Compact re-entry banner shown on the Token Usage page while the annual review window is open. */
@Composable
internal fun AnnualReviewReentryBanner(
    review: AnnualReview,
    onOpen: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = PersonaTheme.palette
    val spoken = stringResource(R.string.assistant_annual_review_banner_open, review.year)
    JCard(
        modifier = modifier
            .testTag("usage-annual-review-banner")
            .semantics { contentDescription = spoken },
        onClick = onOpen,
        padding = Tokens.Space.m,
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.m),
        ) {
            Image(
                painter = painterResource(R.drawable.annual_review_hero),
                contentDescription = null,
                contentScale = ContentScale.Crop,
                modifier = Modifier
                    .width(Tokens.Size.box80)
                    .aspectRatio(ANNUAL_REVIEW_HERO_RATIO)
                    .clip(PersonaTheme.shapes.controlShape)
                    .border(Tokens.Size.line, palette.line, PersonaTheme.shapes.controlShape),
            )
            Column(
                Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(Tokens.Space.xxs),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
                ) {
                    JIcon(PersonaIcons.ai, null, size = Tokens.Size.markS, tint = palette.accent, decorative = true)
                    Text(
                        stringResource(R.string.assistant_annual_review_banner_title, review.year),
                        style = PersonaTheme.type.headline,
                        color = palette.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                Text(
                    stringResource(
                        R.string.assistant_annual_review_banner_subtitle,
                        compactTokens(review.totalTokens),
                        review.activeDays,
                    ),
                    style = PersonaTheme.type.caption,
                    color = palette.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            JIcon(
                PersonaIcons.disclosure,
                null,
                size = Tokens.Size.iconS,
                tint = palette.ink3,
                decorative = true,
            )
        }
    }
}

/** Full-screen adaptive annual review modal following Glass, Brief, and Board tokens in light and dark modes. */
@Composable
internal fun AnnualReviewSheet(
    review: AnnualReview,
    sending: Boolean,
    sendError: Boolean,
    onDismiss: () -> Unit,
    onSendLetter: (suspend (String) -> Unit)?,
) {
    val scope = rememberCoroutineScope()
    val zone = remember(review.zone) { usageZone(review.zone) }
    val locale = currentLocale
    val defaultPrompt = stringResource(R.string.assistant_annual_review_letter_prompt, review.year)
    var promptText by rememberSaveable(review.year, defaultPrompt) { mutableStateOf(defaultPrompt) }
    var promptExpanded by rememberSaveable(review.year) { mutableStateOf(false) }

    JFullScreen(onDismiss = { if (!sending) onDismiss() }) {
        Column(
            Modifier
                .fillMaxSize()
                .background(PersonaTheme.palette.background)
                .imePadding()
                .testTag("annual-review-sheet"),
        ) {
            AnnualReviewTopBar(
                year = review.year,
                sending = sending,
                onDismiss = onDismiss,
            )
            LazyColumn(
                modifier = Modifier.fillMaxSize().testTag("annual-review-list"),
                horizontalAlignment = Alignment.CenterHorizontally,
                contentPadding = PaddingValues(
                    start = Tokens.Space.page,
                    end = Tokens.Space.page,
                    top = Tokens.Space.s,
                    bottom = Tokens.Space.xxl,
                ),
                verticalArrangement = Arrangement.spacedBy(Tokens.Space.l),
            ) {
                item("hero") {
                    AnnualReviewHeroCard(
                        review = review,
                        locale = locale,
                        modifier = Modifier.widthIn(max = Tokens.Size.readable),
                    )
                }
                item("rhythm") {
                    AnnualReviewRhythmCard(
                        review = review,
                        zone = zone,
                        modifier = Modifier.widthIn(max = Tokens.Size.readable),
                    )
                }
                item("months") {
                    AnnualReviewMonthlyChartCard(
                        review = review,
                        zone = zone,
                        modifier = Modifier.widthIn(max = Tokens.Size.readable),
                    )
                }
                item("breakdowns") {
                    AnnualReviewBreakdowns(
                        review = review,
                        modifier = Modifier.widthIn(max = Tokens.Size.readable),
                    )
                }
                if (onSendLetter != null) {
                    item("letter") {
                        AnnualReviewLetterCard(
                            year = review.year,
                            promptText = promptText,
                            defaultPrompt = defaultPrompt,
                            promptExpanded = promptExpanded,
                            sending = sending,
                            sendError = sendError,
                            toggleExpanded = { promptExpanded = !promptExpanded },
                            onPromptChange = { promptText = it },
                            restore = { promptText = defaultPrompt },
                            onSend = {
                                scope.launch { onSendLetter(promptText) }
                            },
                            modifier = Modifier.widthIn(max = Tokens.Size.readable),
                        )
                    }
                }
                item("bottom-inset") {
                    Spacer(Modifier.navigationBarsPadding())
                }
            }
        }
    }
}

@Composable
private fun AnnualReviewTopBar(
    year: Int,
    sending: Boolean,
    onDismiss: () -> Unit,
) {
    val palette = PersonaTheme.palette
    Box(
        Modifier
            .fillMaxWidth()
            .statusBarsPadding()
            .padding(horizontal = Tokens.Space.page, vertical = Tokens.Space.s),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier.widthIn(max = Tokens.Size.readable).fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
        ) {
            Column(Modifier.weight(1f)) {
                Text(
                    stringResource(R.string.assistant_annual_review_title),
                    style = PersonaTheme.type.title,
                    color = palette.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.semantics { heading() },
                )
                Text(
                    stringResource(R.string.assistant_annual_review_badge, year),
                    style = PersonaTheme.type.caption,
                    color = palette.ink3,
                    maxLines = 1,
                )
            }
            JIconButton(
                icon = PersonaIcons.close,
                contentDescription = stringResource(R.string.assistant_annual_review_close),
                onClick = onDismiss,
                enabled = !sending,
                modifier = Modifier.testTag("annual-review-close"),
            )
        }
    }
}

@Composable
private fun AnnualReviewHeroCard(
    review: AnnualReview,
    locale: Locale,
    modifier: Modifier = Modifier,
) {
    val palette = PersonaTheme.palette
    val kinds = annualReviewTokenKinds(review.total)
    val totalSum = maxOf(1L, review.total.total.takeIf { it > 0L } ?: review.totalTokens)

    JCard(modifier.testTag("annual-review-hero"), padding = Tokens.Space.flush) {
        Box(
            Modifier
                .fillMaxWidth()
                .aspectRatio(ANNUAL_REVIEW_HERO_RATIO),
        ) {
            Image(
                painter = painterResource(R.drawable.annual_review_hero),
                contentDescription = stringResource(R.string.assistant_annual_review_hero_desc, review.year),
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
            Box(
                Modifier
                    .fillMaxSize()
                    .background(
                        Brush.verticalGradient(
                            0.42f to Tokens.Android.RichText.transparent,
                            1f to palette.surfaceOpaque,
                        ),
                    ),
            )
            Row(
                Modifier
                    .align(Alignment.TopStart)
                    .padding(Tokens.Space.m)
                    .clip(PersonaTheme.shapes.chipShape)
                    .background(palette.surfaceOpaque.copy(alpha = 0.88f))
                    .border(Tokens.Size.line, palette.line, PersonaTheme.shapes.chipShape)
                    .padding(horizontal = Tokens.Space.s, vertical = Tokens.Space.xs),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
            ) {
                JIcon(PersonaIcons.ai, null, size = Tokens.Size.markS, tint = palette.accent, decorative = true)
                Text(
                    stringResource(R.string.assistant_annual_review_badge, review.year),
                    style = PersonaTheme.type.caption,
                    color = palette.ink,
                    maxLines = 1,
                )
            }
        }
        Column(
            Modifier
                .fillMaxWidth()
                .background(palette.surfaceOpaque)
                .padding(Tokens.Space.l),
            verticalArrangement = Arrangement.spacedBy(Tokens.Space.m),
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs)) {
                Text(
                    stringResource(R.string.assistant_annual_review_total_label, review.year),
                    style = PersonaTheme.type.caption,
                    color = palette.ink2,
                )
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
                    verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
                ) {
                    Text(
                        compactTokens(review.totalTokens),
                        style = PersonaTheme.type.number,
                        color = palette.ink,
                        maxLines = 1,
                        modifier = Modifier.testTag("annual-review-total-tokens"),
                    )
                    if (review.total.requests > 0) {
                        Box(Modifier.align(Alignment.CenterVertically)) {
                            JTag(
                                text = stringResource(
                                    R.string.assistant_annual_review_requests,
                                    LocalizedFormats.number(review.total.requests, locale),
                                ),
                            )
                        }
                    }
                }
            }
            JSegmentedShareBar(
                ratios = kinds.map { it.value.toDouble() / totalSum },
                colors = kinds.map { it.color },
                modifier = Modifier.fillMaxWidth(),
            )
            AnnualReviewTokenLegend(kinds = kinds)
        }
    }
}

@Composable
private fun AnnualReviewTokenLegend(kinds: List<AnnualReviewKindItem>) {
    FlowRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.m),
        verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        kinds.forEach { kind ->
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
            ) {
                Box(
                    Modifier
                        .size(Tokens.Size.dotS)
                        .clip(CircleShape)
                        .background(kind.color),
                )
                Text(
                    "${stringResource(kind.labelRes)} ${compactTokens(kind.value)}",
                    style = PersonaTheme.type.micro,
                    color = PersonaTheme.palette.ink2,
                    maxLines = 1,
                )
            }
        }
    }
}

@Composable
private fun AnnualReviewRhythmCard(
    review: AnnualReview,
    zone: ZoneId,
    modifier: Modifier = Modifier,
) {
    val peakDay = review.peakDay
    val peakDateText = peakDay?.let { formatAnnualReviewDate(it.date, zone) }
        ?.takeIf(String::isNotBlank)
        ?: stringResource(R.string.assistant_annual_review_peak_day_empty)
    val peakDetail = peakDay?.takeIf { it.totalTokens > 0L }?.let { compactTokens(it.totalTokens) }

    JCard(modifier.testTag("annual-review-rhythm"), padding = Tokens.Space.l) {
        JStatGrid(
            listOf(
                JStat(
                    label = stringResource(R.string.assistant_annual_review_active_days_label),
                    value = stringResource(R.string.assistant_annual_review_active_days_value, review.activeDays),
                ),
                JStat(
                    label = stringResource(R.string.assistant_annual_review_longest_streak_label),
                    value = stringResource(R.string.assistant_annual_review_longest_streak_value, review.longestStreakDays),
                ),
                JStat(
                    label = stringResource(R.string.assistant_annual_review_peak_day_label),
                    value = peakDateText,
                    detail = peakDetail,
                    tone = if (peakDetail != null) Tone.Positive else Tone.Neutral,
                ),
            ),
        )
    }
}

@Composable
private fun AnnualReviewMonthlyChartCard(
    review: AnnualReview,
    zone: ZoneId,
    modifier: Modifier = Modifier,
) {
    val months = remember(review.months) { annualReviewNormalizedMonths(review.months) }
    val peak = remember(months) { annualReviewPeakMonth(months) }
    var selectedMonthNumber by rememberSaveable(review.year) { mutableStateOf(peak?.month) }
    val selectedMonth = months.firstOrNull { it.month == selectedMonthNumber } ?: peak
    val maxTokens = maxOf(1L, months.maxOfOrNull { it.totalTokens } ?: 0L)

    JCard(modifier.testTag("annual-review-monthly-chart"), padding = Tokens.Space.l) {
        Column(verticalArrangement = Arrangement.spacedBy(Tokens.Space.m)) {
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
            ) {
                Column(Modifier.weight(1f)) {
                    Text(
                        stringResource(R.string.assistant_annual_review_months_title),
                        style = PersonaTheme.type.headline,
                        color = PersonaTheme.palette.ink,
                        modifier = Modifier.semantics { heading() },
                    )
                    Text(
                        stringResource(R.string.assistant_annual_review_months_hint),
                        style = PersonaTheme.type.caption,
                        color = PersonaTheme.palette.ink3,
                    )
                }
                if (peak != null) {
                    JTag(
                        text = stringResource(
                            R.string.assistant_annual_review_months_peak,
                            formatAnnualReviewMonth(review.year, peak.month, zone),
                        ),
                        hue = JHue.Blue,
                    )
                }
            }
            AnnualReviewMonthBars(
                year = review.year,
                months = months,
                peakMonth = peak?.month,
                selectedMonth = selectedMonth?.month,
                maxTokens = maxTokens,
                zone = zone,
                onSelect = { selectedMonthNumber = it },
            )
            if (selectedMonth != null) {
                AnnualReviewMonthDetailStrip(
                    year = review.year,
                    month = selectedMonth,
                    zone = zone,
                )
            }
        }
    }
}

@Composable
private fun AnnualReviewMonthBars(
    year: Int,
    months: List<AnnualReviewMonth>,
    peakMonth: Int?,
    selectedMonth: Int?,
    maxTokens: Long,
    zone: ZoneId,
    onSelect: (Int) -> Unit,
) {
    val palette = PersonaTheme.palette
    val density = LocalDensity.current
    val cornerRadiusPx = with(density) { Tokens.Space.xs.toPx() }
    val gapPx = with(density) { Tokens.Space.xs.toPx() }
    val minActivePx = with(density) { Tokens.Space.s.toPx() }
    val emptyBarPx = with(density) { Tokens.Size.bar.toPx() }
    val activeBucket = months.firstOrNull { it.month == selectedMonth } ?: months.firstOrNull()
    val selectedIndex = months.indexOfFirst { it.month == selectedMonth }.takeIf { it >= 0 }
    val previousMonthLabel = stringResource(R.string.assistant_annual_review_month_previous)
    val nextMonthLabel = stringResource(R.string.assistant_annual_review_month_next)
    val selectMonthLabel = stringResource(R.string.assistant_annual_review_month_select)
    val chartDescription = activeBucket?.let { bucket ->
        stringResource(
            R.string.assistant_annual_review_month_bar_desc,
            formatAnnualReviewMonth(year, bucket.month, zone),
            TokenFormat.count(bucket.totalTokens),
        )
    }.orEmpty()

    Column(verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs)) {
        Canvas(
            modifier = Modifier
                .fillMaxWidth()
                .height(Tokens.Size.box120)
                .testTag("annual-review-month-bars")
                .semantics {
                    contentDescription = chartDescription
                    if (months.isNotEmpty()) {
                        val current = selectedIndex ?: 0
                        customActions = listOfNotNull(
                            if (current > 0) {
                                CustomAccessibilityAction(previousMonthLabel) {
                                    onSelect(months[current - 1].month)
                                    true
                                }
                            } else {
                                null
                            },
                            if (current < months.lastIndex) {
                                CustomAccessibilityAction(nextMonthLabel) {
                                    onSelect(months[current + 1].month)
                                    true
                                }
                            } else {
                                null
                            },
                        )
                    }
                }
                .pointerInput(months) {
                    fun pickAt(x: Float) {
                        if (months.isEmpty() || size.width <= 0) return
                        val index = ((x / size.width) * months.size).toInt().coerceIn(0, months.lastIndex)
                        onSelect(months[index].month)
                    }
                    detectTapGestures { offset -> pickAt(offset.x) }
                }
                .pointerInput(months) {
                    detectHorizontalDragGestures { change, _ ->
                        if (months.isEmpty() || size.width <= 0) return@detectHorizontalDragGestures
                        val index = ((change.position.x / size.width) * months.size).toInt().coerceIn(0, months.lastIndex)
                        onSelect(months[index].month)
                    }
                },
        ) {
            val count = months.size.coerceAtLeast(1)
            val totalGap = gapPx * (count - 1)
            val barWidth = ((size.width - totalGap) / count).coerceAtLeast(emptyBarPx)
            months.forEachIndexed { index, bucket ->
                val isPeak = bucket.month == peakMonth
                val isSelected = bucket.month == selectedMonth
                val barColor = when {
                    bucket.totalTokens <= 0L -> palette.sunken
                    isSelected || isPeak -> palette.accent
                    else -> palette.accent.copy(alpha = 0.38f)
                }
                val ratio = (bucket.totalTokens.toDouble() / maxTokens).toFloat().coerceIn(0f, 1f)
                val barHeight = if (bucket.totalTokens <= 0L) {
                    emptyBarPx
                } else {
                    (size.height * ratio).coerceAtLeast(minActivePx)
                }
                val left = index * (barWidth + gapPx)
                val top = (size.height - barHeight).coerceAtLeast(0f)
                drawRoundRect(
                    color = barColor,
                    topLeft = Offset(left, top),
                    size = Size(barWidth, barHeight),
                    cornerRadius = CornerRadius(cornerRadiusPx, cornerRadiusPx),
                )
            }
        }
        Row(
            Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
        ) {
            months.forEach { bucket ->
                val isPeak = bucket.month == peakMonth
                val isSelected = bucket.month == selectedMonth
                val monthDesc = stringResource(
                    R.string.assistant_annual_review_month_bar_desc,
                    formatAnnualReviewMonth(year, bucket.month, zone),
                    TokenFormat.count(bucket.totalTokens),
                )
                Text(
                    bucket.month.toString(),
                    modifier = Modifier
                        .weight(1f)
                        .testTag("annual-review-month-${bucket.month}")
                        .semantics {
                            contentDescription = monthDesc
                            selected = isSelected
                            customActions = listOf(
                                CustomAccessibilityAction(selectMonthLabel) {
                                    onSelect(bucket.month)
                                    true
                                },
                            )
                        },
                    style = PersonaTheme.type.micro.copy(
                        fontWeight = if (isSelected || isPeak) FontWeight.Bold else FontWeight.Medium,
                    ),
                    color = when {
                        isSelected -> palette.accent
                        isPeak -> palette.ink
                        else -> palette.ink3
                    },
                    textAlign = TextAlign.Center,
                    maxLines = 1,
                )
            }
        }
    }
}

@Composable
private fun AnnualReviewMonthDetailStrip(
    year: Int,
    month: AnnualReviewMonth,
    zone: ZoneId,
) {
    val palette = PersonaTheme.palette
    val monthLabel = formatAnnualReviewMonth(year, month.month, zone)
    Column(
        Modifier
            .fillMaxWidth()
            .clip(PersonaTheme.shapes.controlShape)
            .background(palette.sunken)
            .padding(Tokens.Space.m)
            .testTag("annual-review-month-detail"),
        verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        Text(
            stringResource(
                R.string.assistant_annual_review_month_detail,
                monthLabel,
                compactTokens(month.totalTokens),
            ),
            style = PersonaTheme.type.labelSmall,
            color = palette.ink,
        )
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.m),
            verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
        ) {
            AnnualReviewMiniKind(R.string.assistant_usage_input, month.input)
            AnnualReviewMiniKind(R.string.assistant_usage_output, month.output)
            AnnualReviewMiniKind(R.string.assistant_usage_cache_write, month.cacheWrite)
            AnnualReviewMiniKind(R.string.assistant_usage_cache_read, month.cacheRead)
        }
    }
}

@Composable
private fun AnnualReviewMiniKind(labelRes: Int, value: Long) {
    Text(
        "${stringResource(labelRes)} ${compactTokens(value)}",
        style = PersonaTheme.type.micro,
        color = PersonaTheme.palette.ink2,
        maxLines = 1,
    )
}

@Composable
private fun AnnualReviewBreakdowns(
    review: AnnualReview,
    modifier: Modifier = Modifier,
) {
    val palette = PersonaTheme.palette
    val unknownAgent = stringResource(R.string.assistant_usage_before_agent_split)
    val unknownMachine = stringResource(R.string.assistant_usage_unknown_machine)
    val unknownModel = stringResource(R.string.assistant_usage_project_unknown_model)

    val agentItems = review.agents
        .filter { it.totalTokens > 0L }
        .take(ANNUAL_REVIEW_TOP_LIMIT)
        .mapIndexed { index, item ->
            val mark = usageAgentMark(item.agent)
            AnnualReviewBreakdownItem(
                key = item.agent.ifBlank { "agent-$index" },
                name = mark?.name ?: item.agent.ifBlank { unknownAgent },
                tokens = item.totalTokens,
                agentMark = mark,
                icon = if (mark == null) PersonaIcons.agents else null,
            )
        }
    val machineItems = review.machines
        .filter { it.totalTokens > 0L }
        .take(ANNUAL_REVIEW_TOP_LIMIT)
        .mapIndexed { index, item ->
            AnnualReviewBreakdownItem(
                key = item.id.ifBlank { "machine-$index" },
                name = item.name.ifBlank { unknownMachine },
                tokens = item.totalTokens,
                icon = PersonaIcons.machine,
            )
        }
    val modelItems = review.models
        .filter { it.totalTokens > 0L }
        .take(ANNUAL_REVIEW_TOP_LIMIT)
        .mapIndexed { index, item ->
            AnnualReviewBreakdownItem(
                key = item.model.ifBlank { "model-$index" },
                name = item.model.takeIf(String::isNotBlank)?.let(AgentModelPanel::modelLabel) ?: unknownModel,
                tokens = item.totalTokens,
                icon = PersonaIcons.model,
            )
        }
    val projectItems = review.projects
        .filter { it.totalTokens > 0L }
        .take(ANNUAL_REVIEW_TOP_LIMIT)
        .mapIndexed { index, item ->
            AnnualReviewBreakdownItem(
                key = item.key.ifBlank { "project-$index" },
                name = annualReviewProjectName(item),
                tokens = item.totalTokens,
                icon = annualReviewProjectIcon(item.kind),
            )
        }

    Column(modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Tokens.Space.m)) {
        if (agentItems.isNotEmpty()) {
            AnnualReviewBreakdownSection(
                title = stringResource(R.string.assistant_annual_review_agents_title),
                items = agentItems,
                barColor = palette.series(0),
                tagPrefix = "annual-review-agent",
            )
        }
        if (machineItems.isNotEmpty()) {
            AnnualReviewBreakdownSection(
                title = stringResource(R.string.assistant_annual_review_machines_title),
                items = machineItems,
                barColor = palette.series(1),
                tagPrefix = "annual-review-machine",
            )
        }
        if (modelItems.isNotEmpty()) {
            AnnualReviewBreakdownSection(
                title = stringResource(R.string.assistant_annual_review_models_title),
                items = modelItems,
                barColor = palette.series(2),
                tagPrefix = "annual-review-model",
            )
        }
        if (projectItems.isNotEmpty()) {
            AnnualReviewBreakdownSection(
                title = stringResource(R.string.assistant_annual_review_projects_title),
                items = projectItems,
                barColor = palette.series(3),
                tagPrefix = "annual-review-project",
            )
        }
    }
}

@Composable
private fun AnnualReviewBreakdownSection(
    title: String,
    items: List<AnnualReviewBreakdownItem>,
    barColor: Color,
    tagPrefix: String,
) {
    val largest = maxOf(1L, items.maxOf { it.tokens })
    Column(Modifier.fillMaxWidth()) {
        JSectionHeader(title)
        items.forEachIndexed { index, item ->
            JGroupItem(GroupPosition.of(index, items.size)) {
                AnnualReviewBreakdownRow(
                    item = item,
                    ratio = (item.tokens.toDouble() / largest).toFloat().coerceIn(0f, 1f),
                    barColor = barColor,
                    modifier = Modifier.testTag("$tagPrefix-$index"),
                )
            }
        }
    }
}

@Composable
private fun AnnualReviewBreakdownRow(
    item: AnnualReviewBreakdownItem,
    ratio: Float,
    barColor: Color,
    modifier: Modifier = Modifier,
) {
    val palette = PersonaTheme.palette
    val spoken = stringResource(
        R.string.assistant_usage_token_description,
        item.name,
        TokenFormat.count(item.tokens),
    )
    JRow(modifier.clearAndSetSemantics { contentDescription = spoken }) {
        Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs)) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
            ) {
                if (item.agentMark != null) {
                    JAgentMark(item.agentMark)
                } else if (item.icon != null) {
                    JIcon(item.icon, null, size = Tokens.Size.markS, tint = barColor, decorative = true)
                }
                Text(
                    item.name,
                    Modifier.weight(1f),
                    style = PersonaTheme.type.body,
                    color = palette.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    compactTokens(item.tokens),
                    style = PersonaTheme.type.labelSmall,
                    color = palette.ink2,
                    maxLines = 1,
                )
            }
            JLinearProgress(progress = ratio, color = barColor)
        }
    }
}

@Composable
private fun AnnualReviewLetterCard(
    year: Int,
    promptText: String,
    defaultPrompt: String,
    promptExpanded: Boolean,
    sending: Boolean,
    sendError: Boolean,
    toggleExpanded: () -> Unit,
    onPromptChange: (String) -> Unit,
    restore: () -> Unit,
    onSend: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = PersonaTheme.palette
    val shape = PersonaTheme.shapes.panelShape
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(palette.quoteFill)
            .border(Tokens.Size.line, palette.accent.copy(alpha = 0.28f), shape)
            .padding(Tokens.Space.l)
            .testTag("annual-review-letter-card"),
        verticalArrangement = Arrangement.spacedBy(Tokens.Space.m),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
        ) {
            JIcon(PersonaIcons.mail, null, size = Tokens.Size.iconXS, tint = palette.accent, decorative = true)
            Text(
                stringResource(R.string.assistant_annual_review_letter_badge),
                style = PersonaTheme.type.caption,
                color = palette.accent,
            )
        }
        Column(verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs)) {
            Text(
                stringResource(R.string.assistant_annual_review_letter_title, year),
                style = PersonaTheme.type.title,
                color = palette.ink,
                modifier = Modifier.semantics { heading() },
            )
            Text(
                stringResource(R.string.assistant_annual_review_letter_subtitle),
                style = PersonaTheme.type.callout,
                color = palette.ink2,
            )
        }
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            JTextButton(
                text = stringResource(
                    if (promptExpanded) R.string.assistant_annual_review_letter_preview_hide
                    else R.string.assistant_annual_review_letter_preview_show,
                ),
                onClick = toggleExpanded,
                icon = if (promptExpanded) PersonaIcons.collapse else PersonaIcons.expand,
                enabled = !sending,
                modifier = Modifier.testTag("annual-review-prompt-toggle"),
            )
            if (promptExpanded && promptText != defaultPrompt) {
                JTextButton(
                    text = stringResource(R.string.assistant_annual_review_letter_prompt_reset),
                    onClick = restore,
                    icon = PersonaIcons.undo,
                    enabled = !sending,
                    modifier = Modifier.testTag("annual-review-prompt-reset"),
                )
            }
        }
        if (promptExpanded) {
            JTextField(
                value = promptText,
                onValueChange = onPromptChange,
                label = stringResource(R.string.assistant_annual_review_letter_prompt_label),
                minLines = 5,
                maxLines = 12,
                enabled = !sending,
                readingContent = true,
                modifier = Modifier.fillMaxWidth().testTag("annual-review-prompt-field"),
            )
        }
        if (sendError) {
            JNotice(
                text = stringResource(R.string.assistant_annual_review_letter_failed),
                status = Status.NeedsYou,
                icon = PersonaIcons.error,
                modifier = Modifier.testTag("annual-review-send-error"),
            )
        }
        JButton(
            text = stringResource(R.string.assistant_annual_review_letter_cta, year),
            onClick = onSend,
            modifier = Modifier.fillMaxWidth().testTag("annual-review-send-letter"),
            kind = JButtonKind.Primary,
            size = JButtonSize.Large,
            icon = PersonaIcons.sendMail,
            enabled = promptText.isNotBlank() && !sending,
            loading = sending,
            loadingText = stringResource(R.string.assistant_annual_review_letter_sending),
        )
    }
}

@Composable
private fun annualReviewTokenKinds(total: UsageTokens): List<AnnualReviewKindItem> {
    val palette = PersonaTheme.palette
    return listOf(
        AnnualReviewKindItem(R.string.assistant_usage_cache_read, total.cacheRead, palette.hue(JHue.Green).dot),
        AnnualReviewKindItem(R.string.assistant_usage_cache_write, total.cacheWrite, palette.hue(JHue.Purple).dot),
        AnnualReviewKindItem(R.string.assistant_usage_output, total.output, palette.hue(JHue.Orange).dot),
        AnnualReviewKindItem(R.string.assistant_usage_input, total.input, palette.hue(JHue.Blue).dot),
    )
}

@Composable
private fun annualReviewProjectName(project: AnnualReviewProject): String = when (UsageProjectKind.of(project.kind)) {
    UsageProjectKind.Home -> stringResource(R.string.assistant_usage_project_home)
    UsageProjectKind.Temp -> stringResource(R.string.assistant_usage_project_temp)
    UsageProjectKind.Assistant -> stringResource(R.string.assistant_usage_project_assistant)
    UsageProjectKind.Unknown -> stringResource(R.string.assistant_usage_project_unknown)
    else -> project.name.ifBlank { stringResource(R.string.assistant_usage_project_unknown) }
}

private fun annualReviewProjectIcon(kind: String): PhIcon = when (UsageProjectKind.of(kind)) {
    UsageProjectKind.Repo, UsageProjectKind.Local -> PersonaIcons.gitBranch
    UsageProjectKind.Home -> PersonaIcons.home
    UsageProjectKind.Temp -> PersonaIcons.backgroundWaiting
    UsageProjectKind.Assistant -> PersonaIcons.ai
    UsageProjectKind.Folder, UsageProjectKind.Unknown -> PersonaIcons.folder
}

@Composable
private fun formatAnnualReviewDate(raw: String, zone: ZoneId): String {
    val parsed = parseUsageDate(raw) ?: return ""
    return LocalizedFormats.format(parsed.atStartOfDay(zone).toInstant(), LocalizedFormats.MONTH_DAY, currentLocale, zone)
}

@Composable
private fun formatAnnualReviewMonth(year: Int, month: Int, zone: ZoneId): String {
    val safeYear = year.coerceAtLeast(2000)
    val safeMonth = month.coerceIn(1, 12)
    val instant = LocalDate.of(safeYear, safeMonth, 1).atStartOfDay(zone).toInstant()
    return LocalizedFormats.format(instant, "MMM", currentLocale, zone)
}
