package com.netzhansa.herold.android.push

import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * The server's announcement of a new build (issue #583, REQ-AND-UPD-10..12):
 * an FCM data message whose `payload` carries `kind: "app-update"` runs
 * the update check and posts no mail notification.
 */
class PushAppUpdateRoutingTest {

    @Test
    fun `an app-update push runs the update check`() {
        assertTrue(PushDelivery.isAppUpdate(mapOf("payload" to APP_UPDATE_PAYLOAD)))
        assertNull(PushDelivery.dismissalOf(mapOf("payload" to APP_UPDATE_PAYLOAD)))
    }

    @Test
    fun `mail and malformed pushes are not app updates`() {
        assertFalse(PushDelivery.isAppUpdate(mapOf("payload" to MAIL_PAYLOAD)))
        assertFalse(PushDelivery.isAppUpdate(mapOf("payload" to "not json")))
        assertFalse(PushDelivery.isAppUpdate(emptyMap()))
    }

    private companion object {
        const val APP_UPDATE_PAYLOAD = """{"kind":"app-update","versionName":"99.0.0","versionCode":990000}"""
        const val MAIL_PAYLOAD = """{"@type":"StateChange","changed":{"a2":{"Email":"130"}},
            "kind":"mail","from":"Bob","subject":"Hi","emailId":"42","threadId":"t17"}"""
    }
}
