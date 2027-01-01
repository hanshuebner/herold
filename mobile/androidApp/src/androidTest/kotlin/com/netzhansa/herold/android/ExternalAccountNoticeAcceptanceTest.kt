package com.netzhansa.herold.android

import android.app.Activity
import android.app.Instrumentation.ActivityResult
import android.content.Intent
import android.net.Uri
import android.os.SystemClock
import androidx.compose.ui.test.assertContentDescriptionContains
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.isRoot
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.lifecycle.Lifecycle
import androidx.test.espresso.Espresso
import androidx.test.espresso.intent.Intents
import androidx.test.espresso.intent.Intents.intended
import androidx.test.espresso.intent.Intents.intending
import androidx.test.espresso.intent.matcher.IntentMatchers.hasAction
import androidx.test.espresso.intent.matcher.IntentMatchers.hasData
import androidx.test.espresso.intent.matcher.IntentMatchers.isInternal
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.netzhansa.herold.android.links.ExternalBrowser
import com.netzhansa.herold.shared.externalaccount.ExternalAccountKind
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import kotlinx.coroutines.runBlocking
import org.hamcrest.CoreMatchers.allOf
import org.hamcrest.CoreMatchers.not
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Before
import org.junit.FixMethodOrder
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.junit.runners.MethodSorters

/**
 * The notice of an external account whose sign-in is refused (issue #603,
 * REQ-AND-NAV-60/61), against the dev instance's fakes: a sign-in is
 * refused, the notice appears, its button opens the account's page in
 * the Suite, the account is repaired, the notice goes.
 *
 * Needs an instance started with HEROLD_DEV_EXTERNAL_SUBMISSION=1, whose
 * seed gives alice two identities with a refused sign-in and one that
 * works, and the addresses of the fakes as `heroldFakeSmtpHttpAddr` and
 * `heroldFakeGcalAddr`. The browser is stubbed: the checks read the
 * address the button opens and repair the account over herold's API.
 */
@RunWith(AndroidJUnit4::class)
@FixMethodOrder(MethodSorters.NAME_ASCENDING)
class ExternalAccountNoticeAcceptanceTest {

    @get:Rule
    val compose = createAndroidComposeRule<MainActivity>()

    private val instrumentation get() = InstrumentationRegistry.getInstrumentation()

    private val app get() = instrumentation.targetContext.applicationContext as HeroldApplication

    private lateinit var api: ExternalAccountsApi

    @Before
    fun signedIn() {
        assumeTrue("heroldFakeSmtpHttpAddr is not set", DevInstance.fakeSmtpHttpAddr != null)
        assumeTrue("heroldFakeGcalAddr is not set", DevInstance.fakeGcalAddr != null)
        grantNotificationPermission()
        Intents.init()
        intending(allOf(hasAction(Intent.ACTION_VIEW), not(isInternal()))).respondWith(ActivityResult(Activity.RESULT_OK, null))
        api = ExternalAccountsApi(
            DevInstance.baseUrl,
            runBlocking { DevInstance.deviceToken(DevInstance.email) },
        )
        api.refuseSmtp(false)
        api.testSubmission(WORKING)
        runBlocking { app.signInAsDevInstancePrincipal() }
        compose.awaitTag("inbox-list")
    }

    @After
    fun release() {
        if (!this::api.isInitialized) return
        api.refuseSmtp(false)
        api.testSubmission(WORKING)
        Intents.release()
    }

    /** Requirements 1 and 4: several accounts at once, on each main screen, the list usable below. */
    @Test
    fun t10_severalRefusedAccountsStandAboveAUsableList() {
        awaitRefused("smtp", BROKEN)
        awaitRefused("smtp", BROKEN_OAUTH)
        compose.onNodeWithTag("external-account-text-smtp-$BROKEN")
            .assertTextContains("alice-broken@foreign.example", substring = true)
        compose.onNodeWithTag("external-account-repair-smtp-$BROKEN")
            .assertContentDescriptionContains("alice-broken@foreign.example", substring = true)

        val screen = compose.onAllNodes(isRoot()).onFirst().fetchSemanticsNode().size.height
        val list = compose.onNodeWithTag("inbox-list").fetchSemanticsNode().size.height
        assertTrue("the list keeps $list of $screen px", list * 2 > screen)
        // Nothing in the notice dismisses it: its buttons are the repairs.
        val buttons = compose.onAllNodes(
            hasAnyAncestor(hasTestTag("external-account-notice")) and
                hasClickAction(),
        ).fetchSemanticsNodes().size
        assertEquals("one button per account", refusedIds().size, buttons)
        compose.captureScreen("603-several-inbox")

        openFromDrawer("drawer-settings", "settings-screen")
        assertNoticeStands("603-several-settings")
        openFromDrawer("drawer-outbox", "outbox-screen")
        assertNoticeStands("603-several-outbox")
        openFromDrawer("drawer-filters", "filters-list")
        assertNoticeStands("603-several-filters")
        compose.onNodeWithTag("inbox-search").performClick()
        compose.awaitTag("search-field")
        assertNoticeStands("603-several-search")
        compose.openThreadBelowTheEdge("inbox-list")
        compose.awaitTag("thread-messages")
        assertNoticeStands("603-several-thread")
    }

    /** At a large font the lines exceed their part of the screen; the button leads to the last one. */
    @Test
    fun t15_theAccountsBelowTheEdgeAreAnnouncedAndReachable() {
        val accounts = (1..4).map {
            RefusedExternalAccount(ExternalAccountKind.SMTP, "$it", "team-$it@foreign.example")
        }
        val last = accounts.last()
        try {
            // The font change restarts the activity, whose first pass reads the server's list.
            shellOut("settings put system font_scale 1.5")
            SystemClock.sleep(AWAY_MS)
            compose.awaitTag("external-account-notice")
            runBlocking { app.container.store.replaceRefusedExternalAccounts(accounts) }
            compose.awaitTag("external-account-text-smtp-${last.id}")
            compose.awaitTag("external-account-more")
            compose.captureScreen("603-font150-more")
            val more = compose.onAllNodesWithTag("external-account-more")
            var presses = 0
            while (more.fetchSemanticsNodes().isNotEmpty()) {
                check(presses++ < accounts.size) { "the button never reaches the last account" }
                more.onFirst().performClick()
                compose.waitForIdle()
            }
            compose.onNodeWithTag("external-account-repair-smtp-${last.id}").assertIsDisplayed()
            compose.captureScreen("603-font150-last")
        } finally {
            shellOut("settings put system font_scale 1.0")
        }
    }

    /** An account with a password: refusal and repair while the app is open. */
    @Test
    fun t20_aRefusedPasswordRaisesTheNoticeAndTheRepairClearsIt() {
        assertGone("smtp", WORKING)
        refuseWorkingIdentity()
        awaitRefused("smtp", WORKING, PUSH_BUDGET_MS)
        compose.captureScreen("603-password-refused")
        assertRepairOpens("smtp", WORKING)

        api.refuseSmtp(false)
        api.testSubmission(WORKING)
        assertGone("smtp", WORKING, PUSH_BUDGET_MS)
        compose.captureScreen("603-password-repaired")
    }

    /** A Google authorisation: the calendar grant is revoked at Google and consented to again. */
    @Test
    fun t30_aRevokedGoogleAuthorisationRaisesTheNoticeAndTheConsentClearsIt() {
        api.connectGoogleCalendar()
        awaitServer("calendar", GOOGLE, "ok")
        assertGone("calendar", GOOGLE)

        api.revokeGoogle()
        awaitServer("calendar", GOOGLE, "refused")
        awaitRefused("calendar", GOOGLE, PUSH_BUDGET_MS)
        compose.onNodeWithTag("external-account-text-calendar-$GOOGLE")
            .assertTextContains("user@gmail.example", substring = true)
        compose.captureScreen("603-google-refused")
        assertRepairOpens("calendar", GOOGLE)

        api.connectGoogleCalendar()
        assertGone("calendar", GOOGLE, PUSH_BUDGET_MS)
        compose.captureScreen("603-google-repaired")
    }

    /** Requirement 3: a refusal met while the app was away stands when it returns. */
    @Test
    fun t40_theNoticeIsCurrentAfterTheAppReturns() {
        assertGone("smtp", WORKING)
        compose.activityRule.scenario.moveToState(Lifecycle.State.CREATED)
        refuseWorkingIdentity()
        SystemClock.sleep(AWAY_MS)
        assertTrue("the app is away", WORKING !in refusedIds())

        compose.activityRule.scenario.moveToState(Lifecycle.State.RESUMED)
        awaitRefused("smtp", WORKING, PUSH_BUDGET_MS)
    }

    /**
     * The Suite's origin is an App Link of the app itself. With the link
     * handed to the app, a plain view of the repair page resolves to the
     * app; the notice's own intent goes to the browser.
     */
    @Test
    fun t50_theRepairPageOpensInTheBrowserWhereTheAppHoldsTheLink() {
        val context = instrumentation.targetContext
        val url = "https://mail.netzhansa.com/#/settings/external-accounts/smtp/1"
        shellOut("pm set-app-links-user-selection --user cur --package ${context.packageName} true mail.netzhansa.com")
        try {
            val view = Intent(Intent.ACTION_VIEW, Uri.parse(url)).addCategory(Intent.CATEGORY_BROWSABLE)
            assertEquals(context.packageName, view.resolveActivity(context.packageManager)?.packageName)

            assertTrue(ExternalBrowser.openSuite(context, url))
            val opened = Intents.getIntents().last()
            assertEquals(url, opened.dataString)
            val target = opened.resolveActivity(context.packageManager)?.packageName
            assertNotEquals(context.packageName, target)
            assertTrue("a browser takes the page", target != null)

            // The intent of a device whose browser has no Custom Tabs.
            val plain = ExternalBrowser.suiteIntent(context, url, customTabs = null)
            assertEquals(Intent.ACTION_VIEW, plain.action)
            assertEquals(url, plain.dataString)
            val browser = plain.resolveActivity(context.packageManager)
            assertEquals(target, browser?.packageName)
            Intents.release()
            context.startActivity(plain)
            SystemClock.sleep(AWAY_MS)
            captureDeviceScreen("603-browser-without-custom-tabs")
            assertTrue("the browser is on top", shellOut("dumpsys activity activities").lineSequence()
                .any { "topResumedActivity" in it && target!! in it })
        } finally {
            runCatching { Intents.release() }
            Intents.init()
            shellOut(
                "pm set-app-links-user-selection --user cur --package ${context.packageName} false mail.netzhansa.com",
            )
        }
    }

    /** Opens a screen from the message list's drawer. */
    private fun openFromDrawer(item: String, screen: String) {
        compose.onNodeWithTag("inbox-drawer-open").performClick()
        compose.awaitTag(item)
        compose.onNodeWithTag(item).performClick()
        compose.awaitTag(screen)
    }

    /** The notice is on the screen shown; then back to the message list. */
    private fun assertNoticeStands(shot: String) {
        compose.waitForIdle()
        compose.onNodeWithTag("external-account-repair-smtp-$BROKEN").assertIsDisplayed()
        compose.captureScreen(shot)
        // The keyboard of the search field takes a back of its own.
        Espresso.closeSoftKeyboard()
        Gestures.pressBack(compose)
        compose.awaitTag("inbox-list")
    }

    private fun refuseWorkingIdentity() {
        api.refuseSmtp(true)
        api.testSubmission(WORKING)
        awaitServer("smtp", WORKING, "refused")
    }

    private fun refusedIds() = app.container.refusedExternalAccounts.value.map { it.id }

    private fun awaitServer(kind: String, id: String, state: String) {
        val deadline = SystemClock.elapsedRealtime() + SERVER_BUDGET_MS
        while (api.list().none { it.kind == kind && it.id == id && it.state == state }) {
            check(SystemClock.elapsedRealtime() < deadline) { "$kind/$id never became $state: ${api.list()}" }
            SystemClock.sleep(POLL_MS)
        }
    }

    private fun awaitRefused(kind: String, id: String, budgetMs: Long = TIMEOUT_MS) {
        compose.awaitTag("external-account-text-$kind-$id", budgetMs)
        compose.onNodeWithTag("external-account-text-$kind-$id").performScrollTo().assertIsDisplayed()
    }

    private fun assertGone(kind: String, id: String, budgetMs: Long = TIMEOUT_MS) {
        compose.waitUntil(budgetMs) {
            compose.onAllNodesWithTag("external-account-text-$kind-$id").fetchSemanticsNodes().isEmpty()
        }
    }

    private fun assertRepairOpens(kind: String, id: String) {
        compose.onNodeWithTag("external-account-repair-$kind-$id").performScrollTo().performClick()
        compose.waitForIdle()
        intended(
            allOf(
                hasAction(Intent.ACTION_VIEW),
                hasData("${DevInstance.baseUrl}/#/settings/external-accounts/$kind/$id"),
            ),
        )
        // The button repairs nothing by itself, so the notice stays.
        compose.onNodeWithTag("external-account-text-$kind-$id").assertIsDisplayed()
    }

    private companion object {
        /** The seeded external identities of `herold dev seed-external-identities`. */
        const val WORKING = "800002"
        const val BROKEN = "800003"
        const val BROKEN_OAUTH = "800004"
        const val GOOGLE = "google"

        const val TIMEOUT_MS = 30_000L

        /** Below the sync loop's 60 s floor, so the state change is what carries it. */
        const val PUSH_BUDGET_MS = 20_000L

        /** The calendar worker meets a revocation on its next pass. */
        const val SERVER_BUDGET_MS = 180_000L
        const val POLL_MS = 1_000L
        const val AWAY_MS = 3_000L
    }
}
