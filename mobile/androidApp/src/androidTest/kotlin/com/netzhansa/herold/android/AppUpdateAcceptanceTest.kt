package com.netzhansa.herold.android

import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.netzhansa.herold.android.update.AppUpdates
import com.netzhansa.herold.shared.update.AppUpdateCheck
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.FixMethodOrder
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.junit.runners.MethodSorters

/**
 * The update bar against a dev instance (issue #583, REQ-AND-UPD-10/11).
 * `scripts/dev-instance.sh` points the server's poller at its fake
 * releases API, which publishes `android-v99.0.0` (versionCode 990000), so
 * the instance's `GET /api/v1/android/update` answers with that release.
 * [HeroldTestRunner] pins the installed versionCode above every release
 * so no other suite sees the bar; this class sets it on either side of
 * the served one: below shows the bar, equal shows none.
 */
@RunWith(AndroidJUnit4::class)
@FixMethodOrder(MethodSorters.NAME_ASCENDING)
class AppUpdateAcceptanceTest {

    @get:Rule
    val compose = createAndroidComposeRule<MainActivity>()

    private val app get() = InstrumentationRegistry.getInstrumentation()
        .targetContext.applicationContext as HeroldApplication

    @Before
    fun signedIn() {
        grantNotificationPermission()
        runBlocking { app.signInAsDevInstancePrincipal() }
        compose.awaitTag("inbox-list")
        // The runner's pin: the shell's start check offered nothing.
        val pinned = runBlocking { app.container.updates.check() }
        assertEquals(AppUpdateCheck.UpToDate, pinned)
        assertTrue(compose.onAllNodesWithTag("update-bar").fetchSemanticsNodes().isEmpty())
    }

    /** Back to the runner's pin, so no later suite sees the bar. */
    @After
    fun restoreInstalledVersion() {
        AppUpdates.installedVersionCodeOverride = HeroldTestRunner.NO_UPDATE_OFFERED
        runBlocking { app.container.updates.check() }
    }

    @Test
    fun t01_aHigherVersionCodeShowsTheBar() {
        AppUpdates.installedVersionCodeOverride = 1
        val check = runBlocking { app.container.updates.check() }
        assertTrue("expected an offer, got $check", check is AppUpdateCheck.Available)
        assertEquals(RELEASE_CODE, (check as AppUpdateCheck.Available).update.versionCode)

        compose.awaitTag("update-bar")
        compose.onNodeWithTag("update-bar-text").assertTextEquals("Update available: 99.0.0")
        compose.awaitTag("update-bar-install")
        compose.captureScreen("583-update-bar-higher")
    }

    @Test
    fun t02_anEqualVersionCodeShowsNoBar() {
        AppUpdates.installedVersionCodeOverride = RELEASE_CODE
        val check = runBlocking { app.container.updates.check() }
        assertEquals(AppUpdateCheck.UpToDate, check)

        compose.waitUntil(TIMEOUT_MS) {
            compose.onAllNodesWithTag("update-bar").fetchSemanticsNodes().isEmpty()
        }
        compose.onAllNodesWithTag("update-bar").fetchSemanticsNodes().let { assertTrue(it.isEmpty()) }
        compose.captureScreen("583-update-bar-equal")
    }

    private companion object {
        /** `android-v99.0.0` under the build's formula. */
        const val RELEASE_CODE = 990000L
        const val TIMEOUT_MS = 30_000L
    }
}
