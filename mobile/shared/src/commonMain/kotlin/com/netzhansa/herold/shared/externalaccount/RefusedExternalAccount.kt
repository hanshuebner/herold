package com.netzhansa.herold.shared.externalaccount

import io.ktor.http.encodeURLParameter
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

/** What herold uses an external account for; [wire] is the server's `kind`. */
enum class ExternalAccountKind(val wire: String) {
    /** A calendar grant, whose events are imported. */
    CALENDAR("calendar"),

    /** The external mail server an identity sends through. */
    SMTP("smtp"),

    /** An IMAP import. */
    IMAP("imap"),
    ;

    companion object {
        fun of(wire: String): ExternalAccountKind? = entries.firstOrNull { it.wire == wire }
    }
}

/**
 * An external account whose sign-in the remote server or the OAuth
 * provider refuses (REQ-AND-NAV-60). [id] addresses the account among
 * those of its [kind]; [account] is the address or user name to show.
 */
data class RefusedExternalAccount(
    val kind: ExternalAccountKind,
    val id: String,
    val account: String,
) {
    /**
     * The page of the Suite's settings that repairs this account:
     * `settings/external-accounts/<kind>/<id>` on the Suite's fragment
     * router (`web/apps/suite/src/lib/router/router.svelte.ts`).
     */
    fun repairUrl(baseUrl: String): String =
        "${baseUrl.trimEnd('/')}/#/settings/external-accounts/${kind.wire.encodeURLParameter()}/${id.encodeURLParameter()}"

    companion object {
        private val wireJson = Json { ignoreUnknownKeys = true }

        /**
         * The refused accounts in a `GET /api/v1/me/external-accounts`
         * body. A kind this build does not know is left out. Throws when
         * the body is not the endpoint's answer.
         */
        fun parse(body: String): List<RefusedExternalAccount> =
            wireJson.decodeFromString(WirePage.serializer(), body).items
                .filter { it.state == STATE_REFUSED }
                .mapNotNull { item ->
                    ExternalAccountKind.of(item.kind)?.let { RefusedExternalAccount(it, item.id, item.account) }
                }

        private const val STATE_REFUSED = "refused"
    }
}

@Serializable
private data class WirePage(val items: List<WireAccount>)

@Serializable
private data class WireAccount(
    val kind: String,
    val id: String,
    val account: String,
    val state: String,
)
