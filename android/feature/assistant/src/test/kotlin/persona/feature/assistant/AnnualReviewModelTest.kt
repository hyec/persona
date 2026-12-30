package persona.feature.assistant

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import persona.core.contracts.SessionKey
import persona.core.contracts.api.AnnualReview
import persona.core.contracts.api.AnnualReviewMonth
import persona.core.contracts.api.AnnualReviewPeakDay
import persona.core.contracts.api.UsageDays
import persona.core.contracts.api.UsageHistoryApi
import persona.core.contracts.api.UsageHours
import persona.core.contracts.api.UsageProjectDetail
import persona.core.contracts.api.UsageProjects
import persona.core.contracts.api.UsageTokens
import java.io.IOException
import java.time.LocalDate

@OptIn(ExperimentalCoroutinesApi::class)
class AnnualReviewModelTest {
    @Before
    fun setUp() {
        AnnualReviewSessionGate.resetForTest()
    }

    @After
    fun tearDown() {
        AnnualReviewSessionGate.resetForTest()
    }

    private class FakeHub(
        var review: AnnualReview? = sampleReview(),
    ) : UsageHistoryApi {
        var reviewReads = 0
        var seenYears = mutableListOf<Int>()
        var reviewFailure: Exception? = null
        var seenFailure: Exception? = null

        override suspend fun usageDays(days: Int): UsageDays = UsageDays(zone = "Asia/Shanghai")
        override suspend fun usageHours(days: Int): UsageHours = UsageHours(zone = "Asia/Shanghai")
        override suspend fun usageProjects(): UsageProjects? = null
        override suspend fun usageProjectDetail(key: String): UsageProjectDetail = error("not used")

        override suspend fun usageAnnualReview(year: Int?): AnnualReview? {
            reviewReads++
            reviewFailure?.let { throw it }
            return review
        }

        override suspend fun markAnnualReviewSeen(year: Int): Int? {
            seenYears += year
            seenFailure?.let { throw it }
            return year
        }
    }

    @Test
    fun localWindowMatchesDec19ThroughJan11TimezoneBufferedBoundaries() {
        assertFalse(isLocalAnnualReviewWindow(LocalDate.of(2026, 12, 18)))
        assertTrue(isLocalAnnualReviewWindow(LocalDate.of(2026, 12, 19)))
        assertTrue(isLocalAnnualReviewWindow(LocalDate.of(2026, 12, 20)))
        assertTrue(isLocalAnnualReviewWindow(LocalDate.of(2026, 12, 31)))
        assertTrue(isLocalAnnualReviewWindow(LocalDate.of(2027, 1, 1)))
        assertTrue(isLocalAnnualReviewWindow(LocalDate.of(2027, 1, 10)))
        assertTrue(isLocalAnnualReviewWindow(LocalDate.of(2027, 1, 11)))
        assertFalse(isLocalAnnualReviewWindow(LocalDate.of(2027, 1, 12)))
        assertFalse(isLocalAnnualReviewWindow(LocalDate.of(2026, 7, 15)))
    }

    @Test
    fun checkAutoShowSkipsNetworkOutsideLocalWindow() = runTest {
        val hub = FakeHub()
        val model = AnnualReviewModel(
            api = hub,
            scopeKey = "hub-1:default",
            today = { LocalDate.of(2026, 6, 15) },
        )

        model.checkAutoShow()

        assertEquals(0, hub.reviewReads)
        assertFalse(model.state.value.visible)
        assertNull(model.state.value.review)
    }

    @Test
    fun checkAutoShowOpensOncePerSessionScopeAndDeduplicates() = runTest {
        val hub = FakeHub()
        val inWindow = { LocalDate.of(2026, 12, 25) }
        val first = AnnualReviewModel(api = hub, scopeKey = "hub-1:default", today = inWindow)

        first.checkAutoShow()
        assertEquals(1, hub.reviewReads)
        assertTrue(first.state.value.visible)
        assertEquals(2026, first.state.value.review?.year)

        // Second model in the same process session for the same hub+manager+year must not auto-pop again.
        val second = AnnualReviewModel(api = hub, scopeKey = "hub-1:default", today = inWindow)
        second.checkAutoShow()
        assertEquals(2, hub.reviewReads)
        assertFalse(second.state.value.visible)

        // A distinct manager scope in the same session can still auto-show once.
        val otherManager = AnnualReviewModel(api = hub, scopeKey = "hub-1:work", today = inWindow)
        otherManager.checkAutoShow()
        assertTrue(otherManager.state.value.visible)
    }

    @Test
    fun checkAutoShowSkipsWhenNotAutoShowOrZeroTokensOrNullReview() = runTest {
        val inWindow = { LocalDate.of(2026, 12, 28) }

        val alreadySeenHub = FakeHub(sampleReview(shouldAutoShow = false))
        val seenModel = AnnualReviewModel(alreadySeenHub, scopeKey = "s1", today = inWindow)
        seenModel.checkAutoShow()
        assertFalse(seenModel.state.value.visible)
        assertNotNull(seenModel.state.value.review)

        val emptyHub = FakeHub(sampleReview(totalTokens = 0L))
        val emptyModel = AnnualReviewModel(emptyHub, scopeKey = "s2", today = inWindow)
        emptyModel.checkAutoShow()
        assertFalse(emptyModel.state.value.visible)

        val olderHub = FakeHub(review = null)
        val olderModel = AnnualReviewModel(olderHub, scopeKey = "s3", today = inWindow)
        olderModel.checkAutoShow()
        assertFalse(olderModel.state.value.visible)
        assertNull(olderModel.state.value.review)
    }

    @Test
    fun dismissClosesImmediatelyAndMarksSeenToleratingErrors() = runTest {
        val hub = FakeHub().apply { seenFailure = IOException("offline") }
        val model = AnnualReviewModel(hub, scopeKey = "hub-1:default", today = { LocalDate.of(2026, 12, 25) })
        model.checkAutoShow()
        assertTrue(model.state.value.visible)

        model.dismiss(this)
        assertFalse(model.state.value.visible)
        assertTrue(model.state.value.review?.seen == true)
        assertFalse(model.state.value.review?.shouldAutoShow == true)

        advanceUntilIdle()
        assertEquals(listOf(2026), hub.seenYears)
    }

    @Test
    fun sendLetterMarksSeenStartsStandaloneConversationSendsPromptAndOpensIt() = runTest {
        val hub = FakeHub()
        val model = AnnualReviewModel(hub, scopeKey = "hub-1:default", today = { LocalDate.of(2026, 12, 26) })
        model.checkAutoShow()

        val standaloneKey = SessionKey("mac-1", "standalone-annual-letter-session")
        var starts = 0
        var sentKey: SessionKey? = null
        var sentText: String? = null
        var sentClientId: String? = null
        var openedKey: SessionKey? = null

        model.sendLetter(
            prompt = "  Write me an honest 2026 letter.  ",
            seenScope = this,
            startConversation = {
                starts++
                standaloneKey
            },
            sendMessage = { key, text, clientId ->
                sentKey = key
                sentText = text
                sentClientId = clientId
            },
            onOpened = { openedKey = it },
            idGenerator = { "cid-annual-2026" },
        )
        advanceUntilIdle()

        assertEquals(1, starts)
        assertEquals(standaloneKey, sentKey)
        assertEquals("Write me an honest 2026 letter.", sentText)
        assertEquals("cid-annual-2026", sentClientId)
        assertEquals(standaloneKey, openedKey)
        assertEquals(listOf(2026), hub.seenYears)
        assertFalse(model.state.value.visible)
        assertFalse(model.state.value.sending)
        assertFalse(model.state.value.sendError)
    }

    @Test
    fun sendLetterFailureKeepsSheetOpenAndReusesStartedConversationOnRetry() = runTest {
        val hub = FakeHub()
        val model = AnnualReviewModel(hub, scopeKey = "hub-1:default", today = { LocalDate.of(2026, 12, 27) })
        model.checkAutoShow()

        val standaloneKey = SessionKey("mac-1", "standalone-retry-session")
        var starts = 0
        var attempts = 0
        var openedKey: SessionKey? = null

        model.sendLetter(
            prompt = "Custom prompt",
            seenScope = this,
            startConversation = {
                starts++
                standaloneKey
            },
            sendMessage = { _, _, _ ->
                attempts++
                throw IOException("transient failure")
            },
            onOpened = { openedKey = it },
        )
        advanceUntilIdle()

        assertTrue(model.state.value.visible)
        assertTrue(model.state.value.sendError)
        assertFalse(model.state.value.sending)
        assertNull(openedKey)
        assertEquals(1, starts)
        assertEquals(1, attempts)

        model.sendLetter(
            prompt = "Custom prompt",
            seenScope = this,
            startConversation = {
                starts++
                SessionKey("mac-1", "unexpected-duplicate")
            },
            sendMessage = { key, _, _ ->
                attempts++
                assertEquals(standaloneKey, key)
            },
            onOpened = { openedKey = it },
        )
        advanceUntilIdle()

        assertEquals(1, starts)
        assertEquals(2, attempts)
        assertEquals(standaloneKey, openedKey)
        assertFalse(model.state.value.visible)
        assertFalse(model.state.value.sendError)
    }

    @Test
    fun loadForUsageBannerSetsCanReenterOnlyWhenInWindowAndPositiveTokens() = runTest {
        val inWindowHub = FakeHub(sampleReview(inWindow = true, shouldAutoShow = false, totalTokens = 5_000L))
        val inWindowModel = AnnualReviewModel(inWindowHub, scopeKey = "u1")
        inWindowModel.loadForUsageBanner()
        assertTrue(inWindowModel.state.value.canReenter)
        assertFalse(inWindowModel.state.value.visible)

        val outWindowHub = FakeHub(sampleReview(inWindow = false, shouldAutoShow = false, totalTokens = 5_000L))
        val outWindowModel = AnnualReviewModel(outWindowHub, scopeKey = "u2")
        outWindowModel.loadForUsageBanner()
        assertFalse(outWindowModel.state.value.canReenter)

        val zeroHub = FakeHub(sampleReview(inWindow = true, shouldAutoShow = false, totalTokens = 0L))
        val zeroModel = AnnualReviewModel(zeroHub, scopeKey = "u3")
        zeroModel.loadForUsageBanner()
        assertFalse(zeroModel.state.value.canReenter)
    }

    @Test
    fun normalizedMonthsAlwaysReturnsTwelveMonthsAndFindsPeakMonth() {
        val normalized = annualReviewNormalizedMonths(
            listOf(
                AnnualReviewMonth(month = 3, totalTokens = 200L),
                AnnualReviewMonth(month = 10, totalTokens = 950L),
            ),
        )
        assertEquals((1..12).toList(), normalized.map { it.month })
        assertEquals(0L, normalized[0].totalTokens)
        assertEquals(200L, normalized[2].totalTokens)
        assertEquals(950L, normalized[9].totalTokens)
        assertEquals(10, annualReviewPeakMonth(normalized)?.month)
        assertNull(annualReviewPeakMonth(emptyList()))
    }

    private companion object {
        fun sampleReview(
            year: Int = 2026,
            inWindow: Boolean = true,
            shouldAutoShow: Boolean = true,
            totalTokens: Long = 10_900_000L,
        ) = AnnualReview(
            year = year,
            zone = "Asia/Shanghai",
            stored = true,
            inWindow = inWindow,
            windowYear = year,
            windowStart = "$year-12-20",
            windowEnd = "${year + 1}-01-10",
            seen = !shouldAutoShow,
            seenYear = if (shouldAutoShow) year - 1 else year,
            shouldAutoShow = shouldAutoShow,
            total = UsageTokens(input = 1_200_000, cacheWrite = 300_000, cacheRead = 8_500_000, output = 900_000, requests = 420),
            totalTokens = totalTokens,
            activeDays = 148,
            longestStreakDays = 21,
            peakDay = AnnualReviewPeakDay(date = "$year-10-14", totalTokens = 412_000),
        )
    }
}
