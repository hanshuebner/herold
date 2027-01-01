package com.netzhansa.herold.shared.externalaccount

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFails

/** The shapes of herold's external accounts list, and the repair page's address (issue #603). */
class RefusedExternalAccountTest {

    @Test
    fun onlyRefusedAccountsOfAKnownKindAreRead() {
        val body = """{"items":[
            {"kind":"calendar","id":"google","account":"me@gmail.example","auth":"oauth",
             "provider":"google","state":"refused","since":"2027-01-01T08:00:00Z"},
            {"kind":"smtp","id":"800002","account":"me@work.example","auth":"password","state":"ok"},
            {"kind":"imap","id":"7","account":"old@host.example","auth":"password","state":"refused"},
            {"kind":"carddav","id":"1","account":"x","auth":"password","state":"refused"}]}"""
        assertEquals(
            listOf(
                RefusedExternalAccount(ExternalAccountKind.CALENDAR, "google", "me@gmail.example"),
                RefusedExternalAccount(ExternalAccountKind.IMAP, "7", "old@host.example"),
            ),
            RefusedExternalAccount.parse(body),
        )
    }

    @Test
    fun aBodyWithoutTheListIsRejected() {
        assertFails { RefusedExternalAccount.parse("{}") }
        assertFails { RefusedExternalAccount.parse("<html></html>") }
    }

    @Test
    fun theRepairPageIsAFragmentRouteOfTheSuite() {
        fun url(kind: ExternalAccountKind, id: String, base: String = "https://mail.example") =
            RefusedExternalAccount(kind, id, "me").repairUrl(base)

        assertEquals(
            "https://mail.example/#/settings/external-accounts/calendar/google",
            url(ExternalAccountKind.CALENDAR, "google"),
        )
        assertEquals(
            "https://mail.example/#/settings/external-accounts/smtp/800002",
            url(ExternalAccountKind.SMTP, "800002", base = "https://mail.example/"),
        )
        assertEquals(
            "https://mail.example/#/settings/external-accounts/imap/a%2Fb%3Fc%20%C3%BC%25",
            url(ExternalAccountKind.IMAP, "a/b?c \u00fc%"),
        )
    }
}
