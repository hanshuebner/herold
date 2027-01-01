package com.netzhansa.herold.android

import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.os.SystemClock
import android.service.notification.StatusBarNotification
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.lifecycle.Lifecycle
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.netzhansa.herold.android.links.ExternalBrowser
import com.netzhansa.herold.shared.push.RegistrationOutcome
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Before
import org.junit.FixMethodOrder
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.junit.runners.MethodSorters

/**
 * The push of an external account whose sign-in is refused (issue #604,
 * REQ-AND-PUSH-15/16): the fake SMTP server refuses alice's identity,
 * herold sends the notice to the fake FCM, and the payload it recorded is
 * handed to the messaging service.
 *
 * Needs the instance of [ExternalAccountNoticeAcceptanceTest] and its
 * fake FCM as `heroldFakeFcmAddr`.
 */
@RunWith(AndroidJUnit4::class)
@FixMethodOrder(MethodSorters.NAME_ASCENDING)
class ExternalAccountPushAcceptanceTest {

    @get:Rule
    val compose = createAndroidComposeRule<MainActivity>()

    private val context: Context
        get() = InstrumentationRegistry.getInstrumentation().targetContext.applicationContext

    private val container get() = (context as HeroldApplication).container

    private val notifications get() = context.getSystemService(NotificationManager::class.java)

    private lateinit var api: ExternalAccountsApi

    @Before
    fun registered() {
        assumeTrue("heroldFakeSmtpHttpAddr is not set", DevInstance.fakeSmtpHttpAddr != null)
        grantNotificationPermission()
        notifications.cancelAll()
        api = ExternalAccountsApi(
            DevInstance.baseUrl,
            runBlocking { DevInstance.deviceToken(DevInstance.email) },
        )
        api.refuseSmtp(false)
        api.testSubmission(ACCOUNT)
        runBlocking { (context as HeroldApplication).signInAsDevInstancePrincipal() }
        compose.awaitTag("inbox-list")
        container.push.externalAccountNotices = true
        register()
    }

    @After
    fun released() {
        if (!this::api.isInitialized) return
        api.refuseSmtp(false)
        api.testSubmission(ACCOUNT)
        container.push.externalAccountNotices = true
        runBlocking { container.session.value?.pushRegistrar?.unregister() }
        notifications.cancelAll()
    }

    /** Refusal with the app away, one notification, the tap, and the repair. */
    @Test
    fun t10_aRefusalIsNotifiedOnceAndLeavesWithTheRepair() {
        compose.activityRule.scenario.moveToState(Lifecycle.State.CREATED)
        val payload = refuse()!!
        injectPush(context, payload)
        injectPush(context, payload)

        val posted = shown().single()
        assertEquals("external-accounts", posted.notification.channelId)
        assertEquals("Sign-in refused", posted.notification.extras.getString(Notification.EXTRA_TITLE))
        assertEquals(
            "$NAME: sending through the external mail server has stopped.",
            posted.notification.extras.getString(Notification.EXTRA_TEXT),
        )
        shellOut("cmd statusbar expand-notifications")
        SystemClock.sleep(SHADE_MS)
        captureDeviceScreen("604-shade-en")
        shellOut("cmd statusbar collapse")

        // Intents compare by action, data, package and categories.
        val repair = ExternalBrowser.suiteIntent(
            context,
            "${DevInstance.baseUrl}/#/settings/external-accounts/smtp/$ACCOUNT",
        )
        val expected = PendingIntent.getActivity(
            context, 0, repair, PendingIntent.FLAG_NO_CREATE or PendingIntent.FLAG_IMMUTABLE,
        )
        assertNotNull("the tap opens the repair page", expected)
        assertEquals(expected, posted.notification.contentIntent)

        api.refuseSmtp(false)
        api.testSubmission(ACCOUNT)
        compose.activityRule.scenario.moveToState(Lifecycle.State.RESUMED)
        awaitNone()

        // A push that arrives after the repair reports nothing.
        injectPush(context, payload)
        assertTrue(shown().isEmpty())
    }

    /** The switch: what it registers is what herold's rules engine obeys. */
    @Test
    fun t30_turnedOffHeroldSendsNoneAndTheDeviceShowsNone() {
        compose.onNodeWithTag("inbox-drawer-open").performClick()
        compose.awaitTag("drawer-settings")
        compose.onNodeWithTag("drawer-settings").performClick()
        compose.awaitTag("settings-screen")
        compose.onNodeWithTag("push-external-accounts").performScrollTo().assertIsOn().performClick()
        compose.onNodeWithTag("push-external-accounts").assertIsOff()
        compose.captureScreen("604-settings-off")
        assertEquals(mapOf("external_account" to false), container.push.rules?.perEventType)

        register()
        assertNull("a push was sent", refuse(QUIET_MS))
        injectPush(
            context,
            """{"kind":"external-account","accountKind":"smtp","accountId":"$ACCOUNT","account":"$NAME"}""",
        )
        assertTrue(shown().isEmpty())
    }

    /** Last, since the language change restarts the activity. */
    @Test
    fun t90_theTextFollowsTheLanguage() {
        val payload = refuse()!!
        try {
            shellOut("cmd locale set-app-locales ${context.packageName} --user 0 --locales de")
            SystemClock.sleep(SHADE_MS)
            injectPush(context, payload)
            val extras = shown().single().notification.extras
            assertEquals("Anmeldung abgelehnt", extras.getString(Notification.EXTRA_TITLE))
            assertTrue(extras.getString(Notification.EXTRA_TEXT)!!.startsWith("$NAME: Der Versand"))
            shellOut("cmd statusbar expand-notifications")
            SystemClock.sleep(SHADE_MS)
            captureDeviceScreen("604-shade-de")
        } finally {
            shellOut("cmd statusbar collapse")
            shellOut("cmd locale set-app-locales ${context.packageName} --user 0 --locales en")
        }
    }

    /** Registers a token of the fake FCM with the rules the settings give. */
    private fun register() {
        FakeFcm.clear(DevInstance.fakeFcmAddr)
        val token = "fcm-604-${System.nanoTime()}"
        val outcome = runBlocking {
            container.session.value!!.pushRegistrar.register(token, container.push.rules)
        }
        assertTrue("registration: $outcome", outcome is RegistrationOutcome.Registered)
        assertNotNull(
            "no handshake",
            FakeFcm.await(DevInstance.fakeFcmAddr) { it.token == token && "verification" in it.data },
        )
    }

    /** Has the sign-in refused and returns the notice herold sent, null when none came. */
    private fun refuse(timeoutMs: Long = PUSH_MS): String? {
        api.refuseSmtp(true)
        api.testSubmission(ACCOUNT)
        assertTrue(api.list().any { it.kind == "smtp" && it.id == ACCOUNT && it.state == "refused" })
        return FakeFcm.await(DevInstance.fakeFcmAddr, timeoutMs) {
            it.payload?.contains("\"kind\":\"external-account\"") == true
        }?.payload
    }

    private fun shown(): List<StatusBarNotification> {
        SystemClock.sleep(SETTLE_MS)
        return notifications.activeNotifications.filter { it.notification.channelId == "external-accounts" }
    }

    private fun awaitNone() {
        val deadline = SystemClock.elapsedRealtime() + PUSH_MS
        while (shown().isNotEmpty()) {
            check(SystemClock.elapsedRealtime() < deadline) { "the notification stands after the repair" }
        }
    }

    private companion object {
        /** The working identity of `herold dev seed-external-identities`. */
        const val ACCOUNT = "800002"
        const val NAME = "alice-work@foreign.example"
        const val PUSH_MS = 30_000L
        const val QUIET_MS = 15_000L

        /** The shade's own drawing on an emulator without a GPU. */
        const val SHADE_MS = 8_000L
        const val SETTLE_MS = 500L
    }
}
