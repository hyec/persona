package persona.platform.notify

import android.content.Context
import org.json.JSONArray
import org.json.JSONObject
import persona.core.contracts.SessionKey
import java.security.KeyPair
import java.util.UUID

sealed class PushHandlingResult {
    data class Notified(val tag: String, val group: String) : PushHandlingResult()
    data class Retracted(val count: Int, val group: String) : PushHandlingResult()
    data class Woke(val reason: String, val group: String) : PushHandlingResult()
    data object Fallback : PushHandlingResult()
    data object Ignored : PushHandlingResult()
}

/**
 * Decrypts incoming sealed push envelopes (from FCM data-only messages or UnifiedPush broadcasts),
 * posts notifications using the same tags/channels as WebSocket delivery, retracts resolved cards,
 * wakes [HubService] on background wake pushes, and shows a content-free fallback on decryption failure.
 */
class PushPayloadHandler(
    private val context: Context,
    private val notifier: Notifier,
    private val keys: () -> List<Pair<String, KeyPair>>,
    private val wake: (String) -> Unit = { val _ = HubService.start(context) },
    private val nowEpochSeconds: () -> Long = { System.currentTimeMillis() / 1000L },
) {
    fun handleSealedBytes(sealed: ByteArray): PushHandlingResult {
        val now = nowEpochSeconds()
        for ((group, keyPair) in keys()) {
            val payload = PushCrypto.openPayload(sealed, keyPair, now)
            if (payload != null) {
                return handlePayload(payload, group)
            }
        }
        postFallback()
        return PushHandlingResult.Fallback
    }

    fun handleSealedBase64(sealedBase64: String): PushHandlingResult {
        if (sealedBase64.isBlank()) {
            postFallback()
            return PushHandlingResult.Fallback
        }
        val now = nowEpochSeconds()
        for ((group, keyPair) in keys()) {
            val payload = PushCrypto.openPayloadFromBase64(sealedBase64, keyPair, now)
            if (payload != null) {
                return handlePayload(payload, group)
            }
        }
        postFallback()
        return PushHandlingResult.Fallback
    }

    fun handlePayload(payload: JSONObject, group: String = ""): PushHandlingResult {
        val retracted = retractResolved(payload)
        if (retracted > 0) {
            return PushHandlingResult.Retracted(retracted, group)
        }
        val wakeReason = payload.optString("persona_wake").trim()
        if (wakeReason.isNotEmpty()) {
            wake(wakeReason)
            return PushHandlingResult.Woke(wakeReason, group)
        }
        val aps = payload.optJSONObject("aps") ?: return PushHandlingResult.Ignored
        val (title, subtitle, body) = extractAlert(aps) ?: return PushHandlingResult.Ignored

        val interactionId = payload.optString("interaction_id").takeIf { it.isNotBlank() }
        val createdAt = payload.optString("interaction_created_at").takeIf { it.isNotBlank() }
        val machineId = payload.optString("machine_id").trim()
        val sessionId = payload.optString("session_id").trim()
        val session = if (machineId.isNotEmpty() && sessionId.isNotEmpty()) SessionKey(machineId, sessionId) else null
        val kind = payload.optString("kind").trim()
        val alertId = payload.optString("id").takeIf { it.isNotBlank() }
        val todoId = payload.optString("todo_id").takeIf { it.isNotBlank() }
            ?: payload.optJSONObject("todo")?.optString("id")?.takeIf { it.isNotBlank() }
        val link = payload.optString("link").takeIf { it.isNotBlank() }
        val silent = !aps.has("sound") || aps.isNull("sound")

        val (channel, tag) = when {
            interactionId != null -> Notifier.CH_INPUT to "interaction:$interactionId"
            kind == "done" && session != null -> Notifier.CH_DONE to "done:${session.path}"
            kind == "reply" && session != null -> Notifier.CH_DONE to "reply:${session.path}"
            kind == "assistant" && session != null -> Notifier.CH_ALERT to "assistant:${session.path}"
            alertId != null -> Notifier.CH_ALERT to "alert:id:$alertId"
            todoId != null -> Notifier.CH_ALERT to "alert:todo:$todoId"
            else -> Notifier.CH_ALERT to "alert:sealed:${UUID.randomUUID()}"
        }
        notifier.postSealedPush(
            tag = tag,
            channel = channel,
            title = title,
            subtitle = subtitle,
            body = body,
            session = session,
            interactionId = interactionId,
            createdAt = createdAt,
            silent = silent,
            link = link,
        )
        return PushHandlingResult.Notified(tag, group)
    }

    private fun retractResolved(payload: JSONObject): Int {
        var count = 0
        val entries: JSONArray? = payload.optJSONArray("resolved_interactions")
        if (entries != null && entries.length() > 0) {
            for (i in 0 until entries.length()) {
                val item = entries.optJSONObject(i) ?: continue
                val id = item.optString("id").trim()
                if (id.isNotEmpty()) {
                    val createdAt = item.optString("created_at").takeIf { it.isNotBlank() }
                    notifier.retract(id, createdAt)
                    count++
                }
            }
            return count
        }
        val legacyIds: JSONArray? = payload.optJSONArray("resolved_interaction_ids")
        if (legacyIds != null && legacyIds.length() > 0) {
            for (i in 0 until legacyIds.length()) {
                val id = legacyIds.optString(i).trim()
                if (id.isNotEmpty()) {
                    notifier.retract(id, null)
                    count++
                }
            }
        }
        return count
    }

    private fun extractAlert(aps: JSONObject): Triple<String, String?, String>? {
        val alertObj = aps.optJSONObject("alert")
        if (alertObj != null) {
            val title = alertObj.optString("title").trim()
            val subtitle = alertObj.optString("subtitle").takeIf { it.isNotBlank() }
            val body = alertObj.optString("body").trim()
            if (title.isEmpty() && body.isEmpty() && subtitle == null) return null
            return Triple(title, subtitle, body)
        }
        val alertString = aps.optString("alert").trim()
        if (alertString.isNotEmpty()) {
            return Triple(context.getString(R.string.notify_public_title), null, alertString)
        }
        return null
    }

    private fun postFallback() {
        notifier.postSealedPush(
            tag = FALLBACK_TAG,
            channel = Notifier.CH_ALERT,
            title = context.getString(R.string.notify_public_title),
            subtitle = null,
            body = "",
            session = null,
            interactionId = null,
            createdAt = null,
            silent = false,
        )
    }

    companion object {
        const val FALLBACK_TAG = "alert:sealed-fallback"
    }
}
