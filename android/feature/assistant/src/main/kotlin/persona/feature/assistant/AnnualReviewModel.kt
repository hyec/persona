package persona.feature.assistant

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import persona.core.contracts.SessionKey
import persona.core.contracts.api.AnnualReview
import persona.core.contracts.api.AnnualReviewMonth
import persona.core.contracts.api.UsageHistoryApi
import java.time.LocalDate
import java.util.UUID

internal data class AnnualReviewUiState(
    val review: AnnualReview? = null,
    val visible: Boolean = false,
    val sending: Boolean = false,
    val sendError: Boolean = false,
) {
    val canReenter: Boolean get() = annualReviewCanReenter(review)
}

/** Local-date gate with a +/-1 day buffer around Dec 20 - Jan 10 for timezone boundaries while skipping off-season launches. */
internal fun isLocalAnnualReviewWindow(date: LocalDate): Boolean =
    (date.monthValue == 12 && date.dayOfMonth >= 19) || (date.monthValue == 1 && date.dayOfMonth <= 11)

internal fun annualReviewCanReenter(review: AnnualReview?): Boolean =
    review != null && review.inWindow && review.totalTokens > 0L

/** Normalizes server monthly buckets into an ordered 1..12 series for the rhythm bar chart. */
internal fun annualReviewNormalizedMonths(months: List<AnnualReviewMonth>): List<AnnualReviewMonth> {
    val byMonth = months.associateBy { it.month }
    return (1..12).map { month -> byMonth[month] ?: AnnualReviewMonth(month = month) }
}

/** Returns the highest-volume month with positive usage, or null when the year has no monthly data. */
internal fun annualReviewPeakMonth(months: List<AnnualReviewMonth>): AnnualReviewMonth? =
    annualReviewNormalizedMonths(months).filter { it.totalTokens > 0L }.maxByOrNull { it.totalTokens }

/** Process-scoped deduplication so auto-show triggers at most once per hub, manager, and year per session. */
internal object AnnualReviewSessionGate {
    private val claimed = mutableSetOf<String>()

    @Synchronized
    fun tryClaim(scopeKey: String, year: Int): Boolean = claimed.add(claimKey(scopeKey, year))

    @Synchronized
    fun markClaimed(scopeKey: String, year: Int) {
        claimed.add(claimKey(scopeKey, year))
    }

    @Synchronized
    internal fun resetForTest() {
        claimed.clear()
    }

    private fun claimKey(scopeKey: String, year: Int): String = "$scopeKey:$year"
}

/** Coordinates lazy window-gated auto-show, usage-page re-entry, seen acknowledgements, and letter delivery. */
internal class AnnualReviewModel(
    private val api: UsageHistoryApi,
    private val scopeKey: String = "",
    private val today: () -> LocalDate = { LocalDate.now() },
    private val sessionGate: AnnualReviewSessionGate = AnnualReviewSessionGate,
) {
    private val mutable = MutableStateFlow(AnnualReviewUiState())
    val state = mutable.asStateFlow()

    private var pendingConversation: SessionKey? = null
    private var pendingYear: Int? = null

    /** Checks the local Dec 20 - Jan 10 window before reading the hub, and auto-opens once per process session. */
    suspend fun checkAutoShow() {
        if (!isLocalAnnualReviewWindow(today())) return
        val review = readReviewQuietly() ?: return
        val shouldOpen = review.shouldAutoShow &&
            review.totalTokens > 0L &&
            sessionGate.tryClaim(scopeKey, review.year)
        mutable.update { current ->
            current.copy(
                review = review,
                visible = current.visible || shouldOpen,
            )
        }
    }

    /** Loads review metadata quietly for the Usage page re-entry banner without auto-opening the modal. */
    suspend fun loadForUsageBanner() {
        val review = readReviewQuietly() ?: return
        mutable.update { it.copy(review = review) }
    }

    fun open() {
        val current = mutable.value.review ?: return
        if (pendingYear != current.year) {
            pendingConversation = null
            pendingYear = current.year
        }
        mutable.update { it.copy(visible = true, sendError = false) }
    }

    fun dismiss(seenScope: CoroutineScope) {
        val current = mutable.value.review
        pendingConversation = null
        pendingYear = null
        if (current != null) {
            sessionGate.markClaimed(scopeKey, current.year)
        }
        mutable.update { state ->
            state.copy(
                review = current?.markLocallySeen(),
                visible = false,
                sending = false,
                sendError = false,
            )
        }
        if (current != null) {
            seenScope.launch { markSeenQuietly(current.year) }
        }
    }

    /**
     * Marks the review seen in the background, starts a standalone non-main assistant conversation,
     * sends the letter prompt, closes the sheet, and opens the new conversation.
     */
    suspend fun sendLetter(
        prompt: String,
        seenScope: CoroutineScope,
        startConversation: suspend () -> SessionKey,
        sendMessage: suspend (SessionKey, String, String) -> Unit,
        onOpened: (SessionKey) -> Unit,
        idGenerator: () -> String = { UUID.randomUUID().toString() },
    ) {
        val current = mutable.value.review ?: return
        val trimmed = prompt.trim()
        if (trimmed.isEmpty() || mutable.value.sending) return

        sessionGate.markClaimed(scopeKey, current.year)
        mutable.update { it.copy(sending = true, sendError = false) }
        seenScope.launch { markSeenQuietly(current.year) }

        try {
            val conversation = if (pendingYear == current.year && pendingConversation != null) {
                pendingConversation!!
            } else {
                startConversation().also {
                    pendingConversation = it
                    pendingYear = current.year
                }
            }
            sendMessage(conversation, trimmed, idGenerator())
            pendingConversation = null
            pendingYear = null
            mutable.update {
                it.copy(
                    review = current.markLocallySeen(),
                    visible = false,
                    sending = false,
                    sendError = false,
                )
            }
            onOpened(conversation)
        } catch (cancelled: CancellationException) {
            mutable.update { it.copy(sending = false) }
            throw cancelled
        } catch (_: Exception) {
            mutable.update { it.copy(sending = false, sendError = true) }
        }
    }

    private suspend fun readReviewQuietly(): AnnualReview? = try {
        api.usageAnnualReview()
    } catch (cancelled: CancellationException) {
        throw cancelled
    } catch (_: Exception) {
        null
    }

    private suspend fun markSeenQuietly(year: Int) {
        try {
            api.markAnnualReviewSeen(year)
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            // Best-effort acknowledgement: older or read-only hubs must not block dismissal or letter delivery.
        }
    }

    private fun AnnualReview.markLocallySeen(): AnnualReview = copy(
        seen = true,
        seenYear = maxOf(seenYear, year),
        shouldAutoShow = false,
    )
}
