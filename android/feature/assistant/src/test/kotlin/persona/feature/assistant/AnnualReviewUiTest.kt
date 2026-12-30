package persona.feature.assistant

import androidx.activity.ComponentActivity
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.click
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToKey
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTouchInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import persona.core.contracts.api.AnnualReview
import persona.core.contracts.api.AnnualReviewAgent
import persona.core.contracts.api.AnnualReviewMachine
import persona.core.contracts.api.AnnualReviewModel as ApiAnnualReviewModel
import persona.core.contracts.api.AnnualReviewMonth
import persona.core.contracts.api.AnnualReviewPeakDay
import persona.core.contracts.api.AnnualReviewProject
import persona.core.contracts.api.UsageDay
import persona.core.contracts.api.UsageDays
import persona.core.contracts.api.UsageHistoryApi
import persona.core.contracts.api.UsageHours
import persona.core.contracts.api.UsageProjectDetail
import persona.core.contracts.api.UsageProjects
import persona.core.contracts.api.UsageTokens
import persona.core.designsystem.AppStyle
import persona.core.designsystem.PersonaTheme

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = "en-w400dp-h1400dp-xhdpi")
class AnnualReviewUiTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    @Before
    fun setUp() {
        AnnualReviewSessionGate.resetForTest()
    }

    @After
    fun tearDown() {
        AnnualReviewSessionGate.resetForTest()
    }

    private class Hub(var annualReview: AnnualReview?) : UsageHistoryApi {
        var annualReviewReads = 0

        override suspend fun usageDays(days: Int) = UsageDays(
            zone = "Asia/Shanghai",
            days = listOf(UsageDay(date = "2026-12-25", input = 10, cacheWrite = 20, cacheRead = 40, output = 80)),
        )

        override suspend fun usageHours(days: Int) = UsageHours(zone = "Asia/Shanghai")

        override suspend fun usageProjects(): UsageProjects? = null

        override suspend fun usageProjectDetail(key: String): UsageProjectDetail = error("not used")

        override suspend fun usageAnnualReview(year: Int?): AnnualReview? {
            annualReviewReads++
            return annualReview
        }
    }

    @Test
    fun usagePageShowsReentryBannerWhenInWindowAndOpensSheet() {
        val hub = Hub(sampleReview(inWindow = true))
        rule.setContent {
            PersonaTheme(reduceMotion = true) {
                UsageCalendarPage(api = hub, onBack = {})
            }
        }
        rule.waitUntil(5_000) {
            rule.onAllNodesWithTag("usage-annual-review-banner").fetchSemanticsNodes().isNotEmpty()
        }

        rule.onNodeWithTag("usage-annual-review-banner").performClick()
        rule.onNodeWithTag("annual-review-sheet").assertExists()
        rule.onNodeWithTag("annual-review-hero").assertExists()
    }

    @Test
    fun usagePageHidesReentryBannerOutsideWindow() {
        val hub = Hub(sampleReview(inWindow = false))
        rule.setContent {
            PersonaTheme(reduceMotion = true) {
                UsageCalendarPage(api = hub, onBack = {})
            }
        }
        rule.waitUntil(5_000) { hub.annualReviewReads > 0 }
        rule.waitForIdle()

        rule.onNodeWithTag("usage-annual-review-banner").assertDoesNotExist()
    }

    @Test
    fun annualReviewSheetRendersAllSectionsSwitchesMonthAndSendsLetter() {
        val review = sampleReview(inWindow = true)
        var sentPrompt: String? = null
        rule.setContent {
            PersonaTheme(style = AppStyle.Glass, reduceMotion = true) {
                AnnualReviewSheet(
                    review = review,
                    sending = false,
                    sendError = false,
                    onDismiss = {},
                    onSendLetter = { prompt ->
                        sentPrompt = prompt
                    },
                )
            }
        }

        rule.onNodeWithTag("annual-review-total-tokens").assertExists()
        rule.onNodeWithTag("annual-review-list").performScrollToNode(hasTestTag("annual-review-monthly-chart"))
        rule.onNodeWithTag("annual-review-month-10").assertIsSelected()
        rule.onNodeWithTag("annual-review-month-bars").performTouchInput {
            click(Offset(width * (2.5f / 12f), centerY))
        }
        rule.onNodeWithTag("annual-review-month-3").assertIsSelected()
        val selectSixth = rule.onNodeWithTag("annual-review-month-6")
            .fetchSemanticsNode()
            .config[SemanticsActions.CustomActions]
            .first()
        rule.runOnIdle { assertTrue(selectSixth.action()) }
        rule.onNodeWithTag("annual-review-month-6").assertIsSelected()

        rule.onNodeWithTag("annual-review-list").performScrollToNode(hasTestTag("annual-review-letter-card"))
        rule.onNodeWithTag("annual-review-prompt-toggle").performClick()
        rule.onNodeWithTag("annual-review-prompt-field").assertExists()

        rule.onNodeWithTag("annual-review-list").performScrollToKey("bottom-inset")
        rule.onNodeWithTag("annual-review-send-letter").performClick()
        rule.waitUntil(5_000) { sentPrompt != null }
        assertTrue(sentPrompt.orEmpty().contains("2026"))
        assertEquals(rule.activity.getString(R.string.assistant_annual_review_letter_prompt, 2026), sentPrompt)
    }

    @Test
    fun annualReviewSheetAdaptsAcrossBriefAndBoardDarkThemes() {
        val review = sampleReview(inWindow = true)
        rule.setContent {
            PersonaTheme(style = AppStyle.Brief, darkTheme = true, reduceMotion = true) {
                AnnualReviewSheet(
                    review = review,
                    sending = false,
                    sendError = true,
                    onDismiss = {},
                    onSendLetter = {},
                )
            }
        }
        rule.onNodeWithTag("annual-review-hero").assertExists()
        rule.onNodeWithTag("annual-review-list").performScrollToNode(hasTestTag("annual-review-letter-card"))
        rule.onNodeWithTag("annual-review-send-error").assertExists()
    }

    @Test
    @Config(sdk = [35], qualifiers = "zh-w400dp-h1400dp-xhdpi")
    fun zhLocaleUsesVerbatimAnnualLetterPrompt() {
        val actual = rule.activity.getString(R.string.assistant_annual_review_letter_prompt, 2026)
        val lines = actual.split("\n")
        assertEquals(7, lines.size)
        assertTrue(lines.first().startsWith("2026"))
        assertTrue(lines.first().contains("harness"))
        assertTrue(lines.first().contains("Session"))
        assertTrue(lines.last().contains("2026"))
        rule.setContent {
            PersonaTheme(style = AppStyle.Board, darkTheme = false, reduceMotion = true) {
                AnnualReviewSheet(
                    review = sampleReview(inWindow = true),
                    sending = false,
                    sendError = false,
                    onDismiss = {},
                    onSendLetter = {},
                )
            }
        }
        rule.onNodeWithTag("annual-review-hero").assertExists()
        rule.onNodeWithText(rule.activity.getString(R.string.assistant_annual_review_total_label, 2026)).assertExists()
    }

    private companion object {
        fun sampleReview(inWindow: Boolean) = AnnualReview(
            year = 2026,
            zone = "Asia/Shanghai",
            stored = true,
            inWindow = inWindow,
            windowYear = 2026,
            windowStart = "2026-12-20",
            windowEnd = "2027-01-10",
            seen = false,
            seenYear = 2025,
            shouldAutoShow = inWindow,
            total = UsageTokens(input = 1_200_000, cacheWrite = 300_000, cacheRead = 8_500_000, output = 900_000, requests = 420),
            totalTokens = 10_900_000L,
            activeDays = 148,
            longestStreakDays = 21,
            peakDay = AnnualReviewPeakDay(date = "2026-10-14", totalTokens = 412_000),
            months = listOf(
                AnnualReviewMonth(month = 3, totalTokens = 1_200_000L, input = 150_000L, output = 120_000L, cacheRead = 900_000L, cacheWrite = 30_000L),
                AnnualReviewMonth(month = 10, totalTokens = 3_400_000L, input = 400_000L, output = 300_000L, cacheRead = 2_600_000L, cacheWrite = 100_000L),
            ),
            agents = listOf(AnnualReviewAgent(agent = "claude", totalTokens = 7_900_000L)),
            machines = listOf(AnnualReviewMachine(id = "m1", name = "Studio", totalTokens = 10_900_000L)),
            models = listOf(ApiAnnualReviewModel(model = "claude-sonnet-4", totalTokens = 7_900_000L)),
            projects = listOf(AnnualReviewProject(key = "repo:1", kind = "repo", name = "acme/app", totalTokens = 5_000_000L)),
        )
    }
}
