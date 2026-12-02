package com.netzhansa.herold.android

import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.netzhansa.herold.shared.domain.Email
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Opening a conversation that holds unread messages lands on the first
 * unread one, aligned to the top of the message list; a conversation
 * with nothing unread opens on its newest message (issue #575).
 */
@RunWith(AndroidJUnit4::class)
class ThreadFirstUnreadAcceptanceTest {

    @get:Rule
    val compose = createAndroidComposeRule<MainActivity>()

    private val app get() = InstrumentationRegistry.getInstrumentation()
        .targetContext.applicationContext as HeroldApplication

    @Test
    fun t10_aConversationWithUnreadMessagesOpensOnTheFirstUnreadOne() {
        val thread = seedThread("Unread tail", read = READ, unread = UNREAD)
        val firstUnread = thread[READ]
        assertTrue("seed: the first unread message must be unread", firstUnread.isUnread)

        openThread(firstUnread.threadId)

        compose.waitUntil(TIMEOUT_MS) {
            compose.onAllNodesWithTag("message-${firstUnread.id}").fetchSemanticsNodes().isNotEmpty()
        }
        compose.waitForIdle()
        val listTop = compose.onNodeWithTag("thread-messages").getUnclippedBoundsInRoot().top
        val cardTop = compose.onNodeWithTag("message-${firstUnread.id}").getUnclippedBoundsInRoot().top
        compose.captureScreen("575-thread-first-unread")
        assertTrue(
            "the first unread message sits at $cardTop, not at the top of the list ($listTop)",
            cardTop - listTop <= 16.dp,
        )
        backToInbox()
    }

    @Test
    fun t20_aConversationWithNothingUnreadOpensOnTheNewestMessage() {
        val thread = seedThread("All read", read = READ, unread = 0)
        openThread(thread.first().threadId)

        compose.waitUntil(TIMEOUT_MS) {
            compose.onAllNodesWithTag("message-${thread.last().id}").fetchSemanticsNodes().isNotEmpty()
        }
        compose.waitForIdle()
        val newest = thread.last()
        compose.onNodeWithTag("message-${newest.id}").assertExists()
        val list = compose.onNodeWithTag("thread-messages").getUnclippedBoundsInRoot()
        val card = compose.onNodeWithTag("message-${newest.id}").getUnclippedBoundsInRoot()
        compose.captureScreen("575-thread-no-unread-newest")
        assertTrue(
            "the newest message spans ${card.top}..${card.bottom}, outside the list ${list.top}..${list.bottom}",
            card.top >= list.top && card.top < list.bottom,
        )
        assertTrue(
            "the oldest message is still in view; the thread opened at the top",
            compose.onAllNodesWithTag("message-${thread.first().id}").fetchSemanticsNodes().isEmpty(),
        )
        backToInbox()
    }

    /** Delivers [read] + [unread] messages in one conversation and marks the first [read] seen. */
    private fun seedThread(tag: String, read: Int, unread: Int): List<Email> {
        runBlocking {
            grantNotificationPermission()
            app.signInAsDevInstancePrincipal()
            app.container.session.value!!.syncEngine.syncAll()
        }
        compose.waitUntil(TIMEOUT_MS) {
            compose.onAllNodesWithTag("inbox-list").fetchSemanticsNodes().isNotEmpty()
        }
        val subject = "$tag ${System.currentTimeMillis()}"
        val rootId = "first-unread-root-" + System.nanoTime() + "@acceptance.test"
        val total = read + unread
        repeat(total) { index ->
            DevInstance.deliverMail(
                subject = if (index == 0) subject else "Re: $subject",
                from = "Bob Example <bob@example.local>",
                body = "Message number $index of the conversation.",
                messageId = if (index == 0) rootId else "first-unread-$index-" + System.nanoTime() + "@acceptance.test",
                headers = (if (index == 0) "" else "In-Reply-To: <$rootId>\r\nReferences: <$rootId>\r\n") +
                    "Date: Mon, 02 Nov 2026 10:%02d:00 +0000\r\n".format(index),
            )
        }
        val thread = runBlocking {
            var found: List<Email> = emptyList()
            repeat(POLL_ATTEMPTS) {
                if (found.size < total) {
                    app.container.session.value!!.syncEngine.syncAll()
                    val root = app.container.store.emailList().firstOrNull { it.subject == subject }
                    if (root != null) {
                        found = app.container.store.threadEmailList(root.accountId, root.threadId)
                    }
                    if (found.size < total) Thread.sleep(POLL_MS)
                }
            }
            check(found.size == total) { "the conversation held ${found.size} of $total messages" }
            val actions = app.container.session.value!!.actions
            actions.setSeen(found.take(read), true)
            actions.setSeen(found.drop(read), false)
            app.container.store.threadEmailList(found.first().accountId, found.first().threadId)
        }
        assertEquals(unread, thread.count { it.isUnread })
        return thread
    }

    private fun openThread(threadId: String) {
        backToInbox()
        compose.onNodeWithTag("inbox-list").performScrollToNode(hasTestTag("thread-row-$threadId"))
        compose.onNodeWithTag("thread-row-$threadId").performClick()
        compose.waitUntil(TIMEOUT_MS) {
            compose.onAllNodesWithTag("thread-messages").fetchSemanticsNodes().isNotEmpty()
        }
    }

    private fun backToInbox() {
        while (compose.onAllNodesWithTag("inbox-list").fetchSemanticsNodes().isEmpty()) {
            androidx.test.espresso.Espresso.pressBack()
            compose.waitForIdle()
        }
    }

    private companion object {
        const val READ = 16
        const val UNREAD = 3
        const val TIMEOUT_MS = 30_000L
        const val POLL_MS = 500L
        const val POLL_ATTEMPTS = 60
    }
}
