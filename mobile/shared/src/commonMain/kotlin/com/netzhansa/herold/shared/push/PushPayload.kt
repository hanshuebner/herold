package com.netzhansa.herold.shared.push

import com.netzhansa.herold.shared.externalaccount.ExternalAccountKind
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

private val payloadJson = Json { ignoreUnknownKeys = true }

/**
 * The event class a push payload carries. herold's dispatcher stamps it as
 * the payload's `kind` (`internal/webpush/payload.go`); it selects both the
 * notification channel (REQ-AND-PUSH-10) and the action set.
 */
enum class PushKind(val wire: String) {
    MAIL("mail"),

    /**
     * A message the device was notified about is read, out of the inbox
     * or gone; the payload withdraws that notification and shows nothing
     * (issue #481).
     */
    MAIL_DISMISS("mail-dismiss"),
    CHAT("chat"),
    CALENDAR_INVITE("calendar-invite"),
    CALL("call"),
    REACTION("reaction"),

    /**
     * The server verified a newer release of the Android app; the
     * payload carries `versionName` and `versionCode`, and the app runs
     * its update check on it (REQ-AND-UPD-10..12, issue #583).
     */
    APP_UPDATE("app-update"),

    /**
     * The sign-in of an external account is refused; the payload names
     * the account in `accountKind`, `accountId` and `account`
     * (REQ-AND-PUSH-15, issue #604).
     */
    EXTERNAL_ACCOUNT("external-account"),
    ;

    companion object {
        fun fromWire(value: String?): PushKind? = entries.firstOrNull { it.wire == value }
    }
}

/**
 * A decoded push payload: the RFC 8620 section 7.3 `StateChange` envelope
 * plus the bounded preview fields herold adds so a notification renders
 * without a follow-up `/get` (suite REQ-PUSH-40..47, architecture
 * `04-push.md`). Bodies are never carried, only the server's 80-byte
 * preview (suite REQ-PUSH-92).
 *
 * The account id is read from the `changed` map's single key rather than a
 * field of its own — that is where the dispatcher puts it, and the Suite's
 * service worker reads it the same way.
 */
data class PushEnvelope(
    val kind: PushKind?,
    val accountId: String?,
    val changedTypes: List<String>,
    val from: String = "",
    /**
     * The sender's bare address, which herold sends alongside the decoded
     * display name in `from` (issue #347). Absent from an older server's
     * payload, where `from` is the raw header.
     */
    val fromAddress: String = "",
    val subject: String = "",
    val preview: String = "",
    val emailId: String? = null,
    val threadId: String? = null,
    val inboxMailboxId: String? = null,
    val conversationId: String? = null,
    /** Why a `mail-dismiss` withdraws its notification: `seen`, `left-inbox` or `destroyed`. */
    val reason: String? = null,
    /** The account an `external-account` push reports; null for a kind this build does not know. */
    val refusedAccount: RefusedExternalAccount? = null,
) {
    companion object {
        /**
         * Parses the JSON the FCM data field `payload` carries. Returns null
         * when the text is not a JSON object, so a malformed message is
         * dropped rather than crashing the messaging service.
         */
        fun parse(text: String): PushEnvelope? {
            val root = runCatching { payloadJson.parseToJsonElement(text).jsonObject }.getOrNull()
                ?: return null
            val changed = (root["changed"] as? JsonObject)
            val accountId = changed?.keys?.firstOrNull()
            val changedTypes = accountId
                ?.let { (changed[it] as? JsonObject)?.keys?.toList() }
                ?: emptyList()
            val kind = PushKind.fromWire(root.string("kind"))
            return PushEnvelope(
                kind = kind,
                accountId = accountId,
                changedTypes = changedTypes,
                from = root.string("from").orEmpty(),
                fromAddress = root.string("fromAddress").orEmpty(),
                subject = root.string("subject") ?: root.string("body").orEmpty(),
                preview = root.string("preview").orEmpty(),
                emailId = root.string("emailId") ?: root.string("msgid"),
                threadId = root.string("threadId"),
                inboxMailboxId = root.string("inboxMailboxId"),
                conversationId = root.string("conversationId"),
                reason = root.string("reason"),
                refusedAccount = if (kind == PushKind.EXTERNAL_ACCOUNT) root.refusedAccount() else null,
            )
        }

        /** The FCM data key the dispatcher puts the payload under. */
        const val DATA_KEY = "payload"

        /** Reads the payload out of an FCM message's data map. */
        fun fromData(data: Map<String, String>): PushEnvelope? =
            data[DATA_KEY]?.let { parse(it) }
    }
}

private fun JsonObject.refusedAccount(): RefusedExternalAccount? {
    val kind = string("accountKind")?.let { ExternalAccountKind.of(it) } ?: return null
    val id = string("accountId") ?: return null
    return RefusedExternalAccount(kind, id, string("account") ?: id)
}

private fun JsonObject.string(key: String): String? =
    this[key]?.let { runCatching { it.jsonPrimitive.content }.getOrNull() }?.takeIf { it.isNotBlank() }

/**
 * The RFC 8620 section 7.2.2 `PushVerification` handshake. herold sends it
 * to a freshly created subscription under its own `verification` data key
 * and delivers nothing else until the client echoes [code] back
 * (`internal/webpush/dispatcher.go` sendVerificationPingFCM).
 */
data class PushVerification(
    val subscriptionId: String,
    val code: String,
) {
    companion object {
        /** The FCM data key the dispatcher puts the handshake under. */
        const val DATA_KEY = "verification"

        fun parse(text: String): PushVerification? {
            val root = runCatching { payloadJson.parseToJsonElement(text).jsonObject }.getOrNull()
                ?: return null
            if (root.string("@type") != "PushVerification") return null
            val code = root.string("verificationCode") ?: return null
            return PushVerification(
                subscriptionId = root.string("pushSubscriptionId").orEmpty(),
                code = code,
            )
        }

        fun fromData(data: Map<String, String>): PushVerification? =
            data[DATA_KEY]?.let { parse(it) }
    }
}
