package com.netzhansa.herold.shared.push

import com.netzhansa.herold.shared.externalaccount.ExternalAccountKind
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * The payload-to-notification mapping (REQ-AND-PUSH-11/12). [MAIL_PAYLOAD]
 * is the envelope herold's dispatcher builds for a new message
 * (`internal/webpush/payload.go` buildEmailPayload), so a server-side
 * rename of a field fails here rather than on the device.
 */
class PushPayloadTest {

    @Test
    fun parsesTheStateChangeEnvelopeAndThePreviewFields() {
        val envelope = PushEnvelope.parse(MAIL_PAYLOAD)!!

        assertEquals(PushKind.MAIL, envelope.kind)
        assertEquals("a2", envelope.accountId)
        assertEquals(listOf("Email"), envelope.changedTypes)
        assertEquals("Bob Example <bob@example.local>", envelope.from)
        assertEquals("Lunch on Friday", envelope.subject)
        assertEquals("Are you free at noon? The place on the corner", envelope.preview)
        assertEquals("41", envelope.emailId)
        assertEquals("t17", envelope.threadId)
        assertEquals("3", envelope.inboxMailboxId)
    }

    @Test
    fun readsThePayloadOutOfTheFcmDataMap() {
        val envelope = PushEnvelope.fromData(mapOf("payload" to MAIL_PAYLOAD))
        assertEquals("t17", envelope?.threadId)
    }

    @Test
    fun aMailPayloadRendersSenderAsTitleSubjectAsBodyAndThePreviewWhenExpanded() {
        val notification = PushEnvelope.parse(MAIL_PAYLOAD)!!.mailNotification()!!

        assertEquals("Bob Example", notification.title)
        assertEquals("bob@example.local", notification.senderAddress)
        assertEquals("Lunch on Friday", notification.body)
        assertEquals(
            "Lunch on Friday\nAre you free at noon? The place on the corner",
            notification.expandedBody,
        )
        assertEquals("t17", notification.threadId)
        assertEquals("41", notification.emailId)
        assertEquals("3", notification.inboxMailboxId)
        assertEquals("thread:a2:t17", notification.tag)
        assertEquals("account:a2", notification.groupKey)
    }

    @Test
    fun theDecodedSenderAndAddressTheServerSendsAreUsedAsTheyArrive() {
        val payload = """{"@type":"StateChange","changed":{"a2":{"Email":"9"}},"kind":"mail",
            |"from":"Hans Huebner","fromAddress":"hans@example.local","subject":"Hello",
            |"emailId":"7","threadId":"t7"}""".trimMargin()
        val notification = PushEnvelope.parse(payload)!!.mailNotification()!!

        assertEquals("Hans Huebner", notification.title)
        assertEquals("hans@example.local", notification.senderAddress)
    }

    @Test
    fun anEncodedWordInAnOlderPayloadsSenderIsDecodedOnTheClient() {
        val payload = """{"@type":"StateChange","changed":{"a2":{"Email":"9"}},"kind":"mail",
            |"from":"=?utf-8?q?Hans_H=C3=BCbner?= <hans@example.local>","subject":"Hello",
            |"emailId":"7","threadId":"t7"}""".trimMargin()
        val notification = PushEnvelope.parse(payload)!!.mailNotification()!!

        assertEquals("Hans H\u00FCbner", notification.title)
        assertEquals("hans@example.local", notification.senderAddress)
    }

    @Test
    fun aSenderWithNoDisplayNameFallsBackToTheAddress() {
        val payload = """{"@type":"StateChange","changed":{"a2":{"Email":"9"}},"kind":"mail",
            |"from":"bob@example.local","subject":"Hello","emailId":"7","threadId":"t7"}""".trimMargin()
        val notification = PushEnvelope.parse(payload)!!.mailNotification()!!

        assertEquals("bob@example.local", notification.title)
        assertEquals("bob@example.local", notification.senderAddress)
    }

    @Test
    fun twoMessagesOnOneThreadShareTheTagSoTheyCoalesce() {
        val first = PushEnvelope.parse(MAIL_PAYLOAD)!!.mailNotification()!!
        val second = PushEnvelope.parse(MAIL_PAYLOAD.replace("\"41\"", "\"42\""))!!.mailNotification()!!

        assertEquals(first.tag, second.tag)
        assertEquals("42", second.emailId)
    }

    @Test
    fun aSenderlessPayloadStillRenders() {
        val payload = """{"@type":"StateChange","changed":{"a2":{"Email":"9"}},"kind":"mail",
            |"subject":"No sender","emailId":"7","threadId":"t7"}""".trimMargin()
        val notification = PushEnvelope.parse(payload)!!.mailNotification()!!

        assertEquals(MailNotification.DEFAULT_TITLE, notification.title)
        assertEquals("No sender", notification.body)
    }

    @Test
    fun aChatPayloadIsNotAMailNotificationAndPostsToTheChatChannel() {
        val payload = """{"@type":"StateChange","changed":{"a2":{"Message":"5"}},"kind":"chat",
            |"from":"Alice","body":"ping","conversationId":"12"}""".trimMargin()
        val envelope = PushEnvelope.parse(payload)!!

        assertNull(envelope.mailNotification())
        assertEquals(PushChannels.CHAT, envelope.kind!!.channelId())
        assertEquals("12", envelope.conversationId)
    }

    @Test
    fun aRefusedExternalAccountIsReadFromItsOwnFields() {
        val payload = """{"@type":"StateChange","changed":{"a2":{"ExternalAccount":"9"}},
            |"kind":"external-account","type":"external-account","accountKind":"imap","accountId":"7/a",
            |"account":"import@fakeimap.test","url":"https://elsewhere.example/#/x"}""".trimMargin()
        val envelope = PushEnvelope.parse(payload)!!

        assertEquals(PushKind.EXTERNAL_ACCOUNT, envelope.kind)
        assertEquals("a2", envelope.accountId)
        val account = envelope.refusedAccount!!
        assertEquals(RefusedExternalAccount(ExternalAccountKind.IMAP, "7/a", "import@fakeimap.test"), account)
        assertEquals(
            "https://mail.example.test/#/settings/external-accounts/imap/7%2Fa",
            account.repairUrl("https://mail.example.test"),
        )
        assertNull(envelope.mailNotification())
    }

    @Test
    fun anExternalAccountPushWithoutAKnownAccountNamesNone() {
        fun account(fields: String) =
            PushEnvelope.parse("""{"kind":"external-account",$fields}""")!!.refusedAccount

        assertNull(account(""" "accountKind":"carddav","accountId":"1" """))
        assertNull(account(""" "accountKind":"smtp" """))
        assertNull(PushEnvelope.parse("""{"kind":"mail","accountKind":"smtp","accountId":"1"}""")!!.refusedAccount)
    }

    @Test
    fun everyKindThatPostsHasItsOwnChannel() {
        val channels = PushKind.entries.mapNotNull { it.channelId() }
        assertEquals(channels.size, channels.toSet().size)
        assertTrue(PushChannels.ALL.containsAll(channels))
        assertNull(PushKind.MAIL_DISMISS.channelId(), "a dismissal posts nothing")
    }

    @Test
    fun theVerificationHandshakeIsReadFromItsOwnDataKey() {
        val data = mapOf(
            "verification" to """{"@type":"PushVerification","pushSubscriptionId":"7",
                |"verificationCode":"abc123"}""".trimMargin(),
        )
        val handshake = PushVerification.fromData(data)!!

        assertEquals("7", handshake.subscriptionId)
        assertEquals("abc123", handshake.code)
        // It is not a payload push and renders nothing.
        assertNull(PushEnvelope.fromData(data))
    }

    @Test
    fun aPayloadPushIsNotMistakenForAHandshake() {
        assertNull(PushVerification.fromData(mapOf("payload" to MAIL_PAYLOAD)))
    }

    @Test
    fun aDismissPayloadResolvesToTheWithdrawalItNamesAndRendersNothing() {
        val envelope = PushEnvelope.parse(DISMISS_PAYLOAD)!!

        assertEquals(PushKind.MAIL_DISMISS, envelope.kind)
        assertNull(envelope.mailNotification(), "a dismissal never shows a notification")

        val dismissal = envelope.mailDismissal()!!
        assertEquals("a2", dismissal.accountId)
        assertEquals("t17", dismissal.threadId)
        assertEquals("41", dismissal.emailId)
        assertEquals(DismissReason.SEEN, dismissal.reason)
    }

    @Test
    fun theOtherTwoDismissReasonsAreCarriedThroughAsTheServerSendsThem() {
        assertEquals(
            DismissReason.LEFT_INBOX,
            PushEnvelope.parse(DISMISS_PAYLOAD.replace("\"seen\"", "\"left-inbox\""))!!
                .mailDismissal()!!.reason,
        )
        assertEquals(
            DismissReason.DESTROYED,
            PushEnvelope.parse(DISMISS_PAYLOAD.replace("\"seen\"", "\"destroyed\""))!!
                .mailDismissal()!!.reason,
        )
    }

    /** The withdrawal happens whatever the reason says. */
    @Test
    fun aReasonThisClientDoesNotKnowStillWithdrawsTheNotification() {
        val dismissal = PushEnvelope.parse(DISMISS_PAYLOAD.replace("\"seen\"", "\"muted\""))!!
            .mailDismissal()!!

        assertEquals("t17", dismissal.threadId)
        assertNull(dismissal.reason)
    }

    @Test
    fun anArrivalIsNotADismissal() {
        assertNull(PushEnvelope.parse(MAIL_PAYLOAD)!!.mailDismissal())
    }

    @Test
    fun garbageIsDroppedRatherThanThrown() {
        assertNull(PushEnvelope.parse("not json"))
        assertNull(PushEnvelope.fromData(emptyMap()))
    }

    private companion object {
        /**
         * Recorded from herold's dispatcher: the JMAP `StateChange`
         * envelope plus the bounded preview fields, as the FCM transport
         * sends it in `data.payload`.
         */
        const val MAIL_PAYLOAD = """{"@type":"StateChange","changed":{"a2":{"Email":"128"}},
            "kind":"mail","type":"email","from":"Bob Example <bob@example.local>",
            "body":"Lunch on Friday","subject":"Lunch on Friday",
            "preview":"Are you free at noon? The place on the corner","mailbox":"Inbox",
            "emailId":"41","msgid":"41","threadId":"t17","inboxMailboxId":"3"}"""

        /**
         * The withdrawal the dispatcher sends when a notified message is
         * read, filed away or deleted on any client (issue #481).
         */
        const val DISMISS_PAYLOAD = """{"@type":"StateChange","changed":{"a2":{"Email":"129"}},
            "kind":"mail-dismiss","type":"mail-dismiss",
            "emailId":"41","threadId":"t17","reason":"seen"}"""
    }
}
