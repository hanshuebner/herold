package com.netzhansa.herold.android.push

import com.netzhansa.herold.shared.externalaccount.ExternalAccountKind
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertNull

/**
 * The server's notice that an external account's sign-in is refused
 * (issue #604, REQ-AND-PUSH-15): it names one account, which is what the
 * notification is addressed by.
 */
class PushExternalAccountRoutingTest {

    @Test
    fun `an external-account push names the refused account`() {
        val data = mapOf("payload" to payload("smtp", "12"))

        assertEquals(
            RefusedExternalAccount(ExternalAccountKind.SMTP, "12", "alice@foreign.example"),
            PushDelivery.refusedAccountOf(data),
        )
        assertNull(PushDelivery.dismissalOf(data))
        assertFalse(PushDelivery.isAppUpdate(data))
    }

    @Test
    fun `other kinds and malformed pushes name no account`() {
        assertNull(PushDelivery.refusedAccountOf(mapOf("payload" to """{"kind":"app-update"}""")))
        assertNull(PushDelivery.refusedAccountOf(mapOf("payload" to payload("carddav", "12"))))
        assertNull(PushDelivery.refusedAccountOf(mapOf("payload" to "not json")))
        assertNull(PushDelivery.refusedAccountOf(emptyMap()))
    }

    @Test
    fun `each account has one notification`() {
        fun tag(kind: String, id: String) = ExternalAccountNotifier.tag(
            PushDelivery.refusedAccountOf(mapOf("payload" to payload(kind, id)))!!,
        )

        assertEquals(tag("smtp", "12"), tag("smtp", "12"))
        assertNotEquals(tag("smtp", "12"), tag("imap", "12"))
        assertNotEquals(tag("smtp", "12"), tag("smtp", "13"))
    }

    private fun payload(kind: String, id: String) =
        """{"@type":"StateChange","changed":{"a2":{"ExternalAccount":"130"}},"kind":"external-account",
            "type":"external-account","accountKind":"$kind","accountId":"$id","account":"alice@foreign.example",
            "url":"/#/settings/external-accounts/$kind/$id"}"""
}
