package persona.platform.notify

import android.Manifest
import android.app.Application
import android.app.Notification
import android.app.NotificationManager
import android.content.Intent
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import kotlinx.coroutines.flow.MutableStateFlow
import org.json.JSONArray
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import persona.core.contracts.Machine
import persona.core.contracts.Session
import persona.core.contracts.SessionKey
import persona.core.contracts.api.DeviceNotificationPreferences
import persona.core.contracts.api.SessionsRepository
import java.security.interfaces.ECPublicKey
import java.util.Base64

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35])
class PushPayloadHandlerTest {
    @After
    fun tearDown() {
        UnifiedPushConnector.listener = null
    }

    private fun makeNotifier(app: Application): Pair<Notifier, NotificationManager> {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val sessions = object : SessionsRepository {
            override val machines = MutableStateFlow<List<Machine>>(emptyList())
            override val sessions = MutableStateFlow<List<Session>>(emptyList())
            override suspend fun refresh() = Unit
        }
        val prefs = object : NotificationPreferencesSource {
            override val preferences = MutableStateFlow<DeviceNotificationPreferences?>(
                DeviceNotificationPreferences(input = true, lockDetails = true),
            )
            override suspend fun refreshPreferences() = preferences.value
        }
        return Notifier(app, sessions, prefs) to app.getSystemService(NotificationManager::class.java)
    }

    @Test
    fun decryptsInteractionAlertRetractsResolvedAndWakesOnBackgroundPush() {
        val app = ApplicationProvider.getApplicationContext<Application>()
        val (notifier, manager) = makeNotifier(app)
        val keyPair = PushCrypto.generateKeyPair()
        val now = 1_760_000_000L
        val wokeReasons = mutableListOf<String>()
        val handler = PushPayloadHandler(
            context = app,
            notifier = notifier,
            keys = { listOf("" to keyPair) },
            wake = { wokeReasons += it },
            nowEpochSeconds = { now },
        )

        // 1. Sealed interaction alert posts with interaction:<id> tag (matching WebSocket delivery).
        val alertPayload = JSONObject().apply {
            put("iat", now - 5)
            put("interaction_id", "ix_push_1")
            put("interaction_created_at", "2026-12-30T10:00:00Z")
            put("machine_id", "m1")
            put("session_id", "s1")
            put(
                "aps",
                JSONObject().apply {
                    put("sound", "default")
                    put(
                        "alert",
                        JSONObject().apply {
                            put("title", "Approval needed")
                            put("body", "Run unit tests")
                        },
                    )
                },
            )
        }
        val sealedAlert = PushCrypto.seal(
            keyPair.public as ECPublicKey,
            alertPayload.toString().toByteArray(Charsets.UTF_8),
        )
        val notifyResult = handler.handleSealedBase64(Base64.getEncoder().encodeToString(sealedAlert))
        assertEquals(PushHandlingResult.Notified("interaction:ix_push_1", ""), notifyResult)
        val shown = manager.activeNotifications.single { it.tag == "interaction:ix_push_1" }
        assertEquals("Approval needed", shown.notification.extras.getCharSequence(Notification.EXTRA_TITLE))
        assertEquals("Run unit tests", shown.notification.extras.getCharSequence(Notification.EXTRA_TEXT))

        // 2. Sealed withdrawal push retracts the notification with matching occurrence.
        val withdrawPayload = JSONObject().apply {
            put("iat", now)
            put(
                "resolved_interactions",
                JSONArray().put(
                    JSONObject().apply {
                        put("id", "ix_push_1")
                        put("created_at", "2026-12-30T10:00:00Z")
                    },
                ),
            )
        }
        val sealedWithdraw = PushCrypto.seal(
            keyPair.public as ECPublicKey,
            withdrawPayload.toString().toByteArray(Charsets.UTF_8),
        )
        val retractResult = handler.handleSealedBytes(sealedWithdraw)
        assertEquals(PushHandlingResult.Retracted(1, ""), retractResult)
        assertTrue(manager.activeNotifications.none { it.tag == "interaction:ix_push_1" })

        // 3. Payloads sharing aps.category=SESSION_DONE are routed strictly by explicit kind so assistant and reply
        // pushes are never misclassified as done alerts.
        fun makeSessionCategoryPayload(kind: String?, title: String, body: String): ByteArray {
            val obj = JSONObject().apply {
                put("iat", now)
                put("machine_id", "m1")
                put("session_id", "s1")
                if (kind != null) put("kind", kind)
                put(
                    "aps",
                    JSONObject().apply {
                        put("category", "SESSION_DONE")
                        put("sound", "default")
                        put(
                            "alert",
                            JSONObject().apply {
                                put("title", title)
                                put("body", body)
                            },
                        )
                    },
                )
            }
            return PushCrypto.seal(keyPair.public as ECPublicKey, obj.toString().toByteArray(Charsets.UTF_8))
        }

        // 3a. Done push -> CH_DONE, tag done:m1/s1, retracted by retractSeen.
        assertEquals(
            PushHandlingResult.Notified("done:m1/s1", ""),
            handler.handleSealedBytes(makeSessionCategoryPayload("done", "Build finished", "All tests passed")),
        )
        val doneShown = manager.activeNotifications.single { it.tag == "done:m1/s1" }
        assertEquals(Notifier.CH_DONE, doneShown.notification.channelId)
        notifier.retractSeen(SessionKey("m1", "s1"))
        assertTrue(manager.activeNotifications.none { it.tag == "done:m1/s1" })

        // 3b. Assistant push with SESSION_DONE category -> CH_ALERT, tag assistant:m1/s1 (never CH_DONE / done:).
        assertEquals(
            PushHandlingResult.Notified("assistant:m1/s1", ""),
            handler.handleSealedBytes(makeSessionCategoryPayload("assistant", "Assistant", "Need your input")),
        )
        val assistantShown = manager.activeNotifications.single { it.tag == "assistant:m1/s1" }
        assertEquals(Notifier.CH_ALERT, assistantShown.notification.channelId)

        // 3c. Reply push with SESSION_DONE category -> CH_DONE, tag reply:m1/s1 (never done:).
        assertEquals(
            PushHandlingResult.Notified("reply:m1/s1", ""),
            handler.handleSealedBytes(makeSessionCategoryPayload("reply", "Reply", "Agent replied")),
        )
        val replyShown = manager.activeNotifications.single { it.tag == "reply:m1/s1" }
        assertEquals(Notifier.CH_DONE, replyShown.notification.channelId)

        // 3d. Legacy payload without kind and with SESSION_DONE category -> CH_ALERT (not misclassified as done:).
        val legacyResult = handler.handleSealedBytes(makeSessionCategoryPayload(null, "Alert", "Legacy hub")) as PushHandlingResult.Notified
        assertTrue(legacyResult.tag.startsWith("alert:sealed:"))
        val legacyShown = manager.activeNotifications.single { it.tag == legacyResult.tag }
        assertEquals(Notifier.CH_ALERT, legacyShown.notification.channelId)

        // 4. Sealed wake push triggers wake callback without posting a visible alert.
        val wakePayload = JSONObject().apply {
            put("iat", now)
            put("persona_wake", "phone_tool")
        }
        val sealedWake = PushCrypto.seal(
            keyPair.public as ECPublicKey,
            wakePayload.toString().toByteArray(Charsets.UTF_8),
        )
        assertEquals(PushHandlingResult.Woke("phone_tool", ""), handler.handleSealedBytes(sealedWake))
        assertEquals(listOf("phone_tool"), wokeReasons)
    }

    @Test
    fun postsContentFreeFallbackOnCorruptOrExpiredSealedPayload() {
        val app = ApplicationProvider.getApplicationContext<Application>()
        val (notifier, manager) = makeNotifier(app)
        val keyPair = PushCrypto.generateKeyPair()
        val now = 1_760_000_000L
        val handler = PushPayloadHandler(
            context = app,
            notifier = notifier,
            keys = { listOf("" to keyPair) },
            wake = {},
            nowEpochSeconds = { now },
        )

        // Corrupt bytes -> fallback.
        assertEquals(PushHandlingResult.Fallback, handler.handleSealedBytes(byteArrayOf(1, 2, 3, 4)))
        assertTrue(manager.activeNotifications.any { it.tag == PushPayloadHandler.FALLBACK_TAG })

        // Expired iat (>24h old) -> fallback.
        manager.cancelAll()
        val stalePayload = JSONObject().apply {
            put("iat", now - PushCrypto.MAX_AGE_SECONDS - 60)
            put("aps", JSONObject().put("alert", JSONObject().put("title", "Old").put("body", "Secret")))
        }
        val staleSealed = PushCrypto.seal(
            keyPair.public as ECPublicKey,
            stalePayload.toString().toByteArray(Charsets.UTF_8),
        )
        assertEquals(PushHandlingResult.Fallback, handler.handleSealedBytes(staleSealed))
        val fallback = manager.activeNotifications.single { it.tag == PushPayloadHandler.FALLBACK_TAG }
        assertEquals(app.getString(R.string.notify_public_title), fallback.notification.extras.getCharSequence(Notification.EXTRA_TITLE))
    }

    @Test
    fun unifiedPushReceiverDispatchesAllDistributorActions() {
        val app = ApplicationProvider.getApplicationContext<Application>()
        var gotEndpoint: Pair<String, String>? = null
        var gotMessage: Pair<String, ByteArray>? = null
        var gotFailed: Pair<String, String>? = null
        var gotUnregistered: String? = null

        UnifiedPushConnector.listener = object : UnifiedPushEventListener {
            override fun onNewEndpoint(context: android.content.Context, instance: String, endpoint: String) {
                gotEndpoint = instance to endpoint
            }
            override fun onMessage(context: android.content.Context, instance: String, message: ByteArray) {
                gotMessage = instance to message
            }
            override fun onRegistrationFailed(context: android.content.Context, instance: String, reason: String) {
                gotFailed = instance to reason
            }
            override fun onUnregistered(context: android.content.Context, instance: String) {
                gotUnregistered = instance
            }
        }

        val receiver = UnifiedPushReceiver()
        receiver.onReceive(
            app,
            Intent(UnifiedPushConnector.ACTION_NEW_ENDPOINT).apply {
                putExtra(UnifiedPushConnector.EXTRA_TOKEN, "default")
                putExtra(UnifiedPushConnector.EXTRA_ENDPOINT, "https://ntfy.example.com/up_1")
            },
        )
        assertEquals("default" to "https://ntfy.example.com/up_1", gotEndpoint)

        val payloadBytes = byteArrayOf(0x04, 0x11, 0x22, 0x33)
        receiver.onReceive(
            app,
            Intent(UnifiedPushConnector.ACTION_MESSAGE).apply {
                putExtra(UnifiedPushConnector.EXTRA_TOKEN, "default")
                putExtra(UnifiedPushConnector.EXTRA_BYTES_MESSAGE, payloadBytes)
            },
        )
        assertEquals("default", gotMessage?.first)
        assertArrayEquals(payloadBytes, gotMessage?.second)

        receiver.onReceive(
            app,
            Intent(UnifiedPushConnector.ACTION_REGISTRATION_FAILED).apply {
                putExtra(UnifiedPushConnector.EXTRA_TOKEN, "default")
                putExtra(UnifiedPushConnector.EXTRA_REASON, "NETWORK")
            },
        )
        assertEquals("default" to "NETWORK", gotFailed)

        receiver.onReceive(
            app,
            Intent(UnifiedPushConnector.ACTION_UNREGISTERED).apply {
                putExtra(UnifiedPushConnector.EXTRA_TOKEN, "default")
            },
        )
        assertEquals("default", gotUnregistered)
    }
}
