package persona.feature.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.getBoundsInRoot
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isDialog
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.height
import androidx.compose.ui.unit.width
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import persona.core.contracts.Interaction
import persona.core.contracts.Question
import persona.core.contracts.QuestionOption
import persona.core.contracts.Resolution
import persona.core.designsystem.AppStyle
import persona.core.designsystem.JButtonSize
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Tokens
import java.time.Instant

/**
 * Geometric layout regression tests for docked and full-page [ToDecidePanel] cards on narrow phones (#50396):
 * - A long multi-line task kicker, expiry, multi-line question headline, card action bar, and delivery/draft banner
 *   must scroll together with the question body instead of crushing `interaction-card-body` into a 1-2 line slit.
 * - Docked cards must not apply duplicate horizontal margins and must label the inline collapse button "收起"
 *   (reserving "收起完整页" for the full-page sheet).
 * - Multi-question and permission cards keep their pinned footer actions unclipped below a readable body viewport.
 */
@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "zh-w360dp-h780dp-xhdpi", application = QuestionTestApplication::class)
class ToDecidePanelLayoutGeometryTest {
    @get:Rule val rule = createComposeRule()

    private val expiresSoon = Instant.now().plusSeconds(14 * 60L + 30L).toString()

    private val longQuestionPrompt =
        "在当前发布窗口里，是否需要先把实验性缓存回退开关合入主干并同步更新移动端配置，以便灰度阶段可以随时切回旧路径？"

    private fun longSingleChoiceQuestion() = Interaction(
        id = "ask-long-mobile",
        machineId = "hub",
        sessionId = "task-session",
        kind = "question",
        canCancel = true,
        expiresAt = expiresSoon,
        answerDelivery = "input_draft",
        questions = listOf(
            Question(
                question = longQuestionPrompt,
                header = "发布策略",
                options = listOf(
                    QuestionOption("立刻合入并开启灰度", "保留一键回退开关，按 10% 流量逐步放量。"),
                    QuestionOption("仅合入开关，暂不放量", "等待夜间回归全部通过后再手动开启。"),
                    QuestionOption("延后到下个发布窗口", "保持当前稳定路径不变，先收集更多线上指标。"),
                ),
            ),
        ),
    )

    private fun multiStepQuestion() = Interaction(
        id = "ask-multi-mobile",
        machineId = "hub",
        sessionId = "task-session",
        kind = "question",
        canCancel = true,
        expiresAt = expiresSoon,
        questions = listOf(
            Question(
                question = longQuestionPrompt,
                header = "发布策略",
                options = listOf(
                    QuestionOption("选项 A", "按默认发布节奏执行。"),
                    QuestionOption("选项 B", "先只更新灰度集群。"),
                ),
            ),
            Question(
                question = "需要附带详细诊断日志吗？",
                header = "诊断",
                options = listOf(
                    QuestionOption("需要", "附带完整上下文。"),
                    QuestionOption("不需要", "仅保留摘要。"),
                ),
            ),
        ),
    )

    private fun permissionRequest(
        id: String = "perm-mobile",
        offersAlways: Boolean = false,
    ) = Interaction(
        id = id,
        machineId = "hub",
        sessionId = "task-session",
        kind = "permission",
        toolName = "Bash",
        summary = "Run gradle assembleDebug and collect layout verification artifacts for the mobile decision card.",
        expiresAt = expiresSoon,
        alwaysHonored = offersAlways,
    )

    @Test fun zhLongQuestionCardWithTallChromeKeepsGenerousScrollableBodyAndCollapseLabel() {
        val request = longSingleChoiceQuestion()
        val card = ToDecideCard(
            request = request,
            task = true,
            title = "排查并修复移动端待决定卡片在窄屏下的正文挤压问题 · 自动发布检查任务",
        )
        val ids = listOf(card.id, "ask-next")
        val state = ToDecideState(current = card.id)
        var style by mutableStateOf(AppStyle.Brief)
        var height by mutableStateOf(320.dp)
        val answers = mutableListOf<Resolution>()

        rule.setContent {
            PersonaTheme(style = style, reduceMotion = true) {
                Box(
                    Modifier.width(360.dp).fillMaxHeight().background(PersonaTheme.palette.background),
                    contentAlignment = Alignment.BottomCenter,
                ) {
                    ToDecidePanel(
                        card = card,
                        ids = ids,
                        index = 0,
                        state = state,
                        height = height,
                        machine = null,
                        busy = false,
                        uncertain = false,
                        linkVisible = false,
                        blocked = null,
                        onViewSource = {},
                        onAnswer = { answers += it },
                    )
                }
            }
        }

        for (currentStyle in AppStyle.entries) {
            for ((cap, minBodyHeight) in listOf(320.dp to 150.dp, 260.dp to 115.dp)) {
                rule.runOnIdle {
                    style = currentStyle
                    height = cap
                }
                rule.waitForIdle()

                val bodyNode = rule.onNodeWithTag("interaction-card-body")
                val bodyBounds = bodyNode.getBoundsInRoot()
                assertTrue(
                    "$currentStyle cap=$cap: scrollable body must not be crushed into a 1-2 line slit (got ${bodyBounds.height})",
                    bodyBounds.height >= minBodyHeight,
                )
                assertTrue(
                    "$currentStyle cap=$cap: docked card should not double-inset horizontal padding (bodyWidth=${bodyBounds.width})",
                    bodyBounds.width >= 275.dp,
                )

                // Docked card uses "收起", never the full-page label "收起完整页".
                rule.onNodeWithText("收起完整页").assertDoesNotExist()
                rule.onNode(
                    hasText("收起") and hasClickAction() and hasAnyAncestor(hasTestTag("interaction-card-body")),
                ).assertExists()

                // Terminal draft banner stays inside the scrollable body instead of eating fixed footer height.
                rule.onNode(
                    hasText("终端里有草稿", substring = true) and hasAnyAncestor(hasTestTag("interaction-card-body")),
                    useUnmergedTree = true,
                ).assertExists()
            }
        }

        // Scrolling inside the body reaches later options and submits the answer cleanly.
        val thirdOption = rule.onNode(
            hasText("延后到下个发布窗口", substring = true) and hasClickAction() and hasAnyAncestor(hasTestTag("interaction-card-body")),
        )
        thirdOption.performScrollTo()
        rule.waitForIdle()
        thirdOption.performClick()
        rule.waitForIdle()
        assertEquals(listOf(Resolution(answers = mapOf(longQuestionPrompt to "延后到下个发布窗口"))), answers)
    }

    @Test fun zhFullPageSheetShowsCollapseFullLabelAndAmpleBodyHeight() {
        val request = longSingleChoiceQuestion()
        val card = ToDecideCard(
            request = request,
            task = true,
            title = "移动端待决定卡片完整页布局回归校验",
        )
        val ids = listOf(card.id, "ask-next")
        val state = ToDecideState(current = card.id)

        rule.setContent {
            PersonaTheme(style = AppStyle.Brief, reduceMotion = true) {
                Box(
                    Modifier.width(360.dp).fillMaxHeight().background(PersonaTheme.palette.background),
                    contentAlignment = Alignment.BottomCenter,
                ) {
                    ToDecidePanel(
                        card = card,
                        ids = ids,
                        index = 0,
                        state = state,
                        height = 320.dp,
                        machine = null,
                        busy = false,
                        uncertain = false,
                        linkVisible = false,
                        blocked = null,
                        onViewSource = {},
                        onAnswer = {},
                    )
                }
            }
        }

        rule.onNodeWithContentDescription("打开完整页").performClick()
        rule.waitForIdle()

        val inSheet = hasAnyAncestor(isDialog())
        val sheetBody = rule.onNode(hasTestTag("interaction-card-body") and inSheet)
        val sheetBodyBounds = sheetBody.getBoundsInRoot()
        assertTrue(
            "Full-page sheet body should have ample readable height (got ${sheetBodyBounds.height})",
            sheetBodyBounds.height >= 360.dp,
        )

        val collapseFull = rule.onNode(
            hasText("收起完整页") and hasClickAction() and inSheet and hasAnyAncestor(hasTestTag("interaction-card-body")),
        )
        collapseFull.assertIsDisplayed().performClick()
        rule.waitForIdle()
        rule.onNode(hasText("收起完整页") and inSheet).assertDoesNotExist()
    }

    private data class FooterCase(
        val card: ToDecideCard,
        val primaryLabel: String,
        val minButtonHeight: androidx.compose.ui.unit.Dp,
        val minBodyHeight: androidx.compose.ui.unit.Dp,
    )

    @Test fun zhMultiQuestionAndPermissionCardsKeepPinnedFooterUnclippedAndBodyReadable() {
        val multiCard = ToDecideCard(
            request = multiStepQuestion(),
            task = true,
            title = "多步骤提问任务 · 验证页脚固定按钮不裁切且正文仍有足够滚动空间",
        )
        val permCard = ToDecideCard(
            request = permissionRequest(id = "perm-mobile", offersAlways = false),
            task = true,
            title = "命令审批任务 · 验证允许与拒绝按钮不被裁切且正文可读",
        )
        val alwaysPermCard = ToDecideCard(
            request = permissionRequest(id = "perm-mobile-always", offersAlways = true),
            task = true,
            title = "命令审批任务 · 验证带总是允许页脚时正文仍可滚动且按钮不裁切",
        )
        var card by mutableStateOf(multiCard)
        var style by mutableStateOf(AppStyle.Glass)

        rule.setContent {
            val ids = listOf(card.id, "other-card")
            val state = ToDecideState(current = card.id)
            PersonaTheme(style = style, reduceMotion = true) {
                Box(
                    Modifier.width(360.dp).fillMaxHeight().background(PersonaTheme.palette.background),
                    contentAlignment = Alignment.BottomCenter,
                ) {
                    ToDecidePanel(
                        card = card,
                        ids = ids,
                        index = 0,
                        state = state,
                        height = 320.dp,
                        machine = null,
                        busy = false,
                        uncertain = false,
                        linkVisible = false,
                        blocked = null,
                        onViewSource = {},
                        onAnswer = {},
                    )
                }
            }
        }

        val cases = listOf(
            FooterCase(multiCard, "下一题", JButtonSize.Medium.height, 140.dp),
            FooterCase(permCard, "允许", Tokens.MinTouch.android, 140.dp),
            // Permission cards offering "Always allow" plus its scope caption have a ~160dp footer;
            // the body must still keep > 72dp (never crushed to a 1-2 line slit) while buttons stay unclipped.
            FooterCase(alwaysPermCard, "允许", Tokens.MinTouch.android, 72.dp),
        )

        val eps = 1.dp
        for (currentStyle in AppStyle.entries) {
            for (case in cases) {
                val targetCard = case.card
                val primaryLabel = case.primaryLabel
                val minButtonHeight = case.minButtonHeight
                rule.runOnIdle {
                    style = currentStyle
                    card = targetCard
                }
                rule.waitForIdle()

                val panelBounds = rule.onNodeWithTag("to-decide-panel").getBoundsInRoot()
                val bodyBounds = rule.onNodeWithTag("interaction-card-body").getBoundsInRoot()
                val actionsBounds = rule.onNodeWithTag("interaction-card-actions").getBoundsInRoot()
                val primaryNode = rule.onNode(hasText(primaryLabel) and hasClickAction())
                val primaryClipped = primaryNode.getBoundsInRoot()
                val primaryUnclipped = primaryNode.getUnclippedBoundsInRoot()

                assertTrue(
                    "$currentStyle ${targetCard.id}: body height must stay readable (got ${bodyBounds.height}, min=${case.minBodyHeight})",
                    bodyBounds.height >= case.minBodyHeight,
                )
                assertTrue(
                    "$currentStyle ${targetCard.id}: body bottom (${bodyBounds.bottom}) must stay above footer (${actionsBounds.top})",
                    bodyBounds.bottom <= actionsBounds.top + eps,
                )
                assertTrue(
                    "$currentStyle ${targetCard.id}: '$primaryLabel' unclipped height (${primaryUnclipped.height}) must be >= $minButtonHeight",
                    primaryUnclipped.height >= minButtonHeight - eps,
                )
                assertTrue(
                    "$currentStyle ${targetCard.id}: '$primaryLabel' must not be vertically clipped (clipped=${primaryClipped.height}, unclipped=${primaryUnclipped.height})",
                    primaryClipped.height >= primaryUnclipped.height - eps,
                )
                assertTrue(
                    "$currentStyle ${targetCard.id}: '$primaryLabel' bottom (${primaryUnclipped.bottom}) must stay inside panel (${panelBounds.bottom})",
                    primaryUnclipped.bottom <= panelBounds.bottom + eps,
                )
            }
        }
    }
}
