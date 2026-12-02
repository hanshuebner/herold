package com.netzhansa.herold.android

import androidx.compose.ui.test.junit4.ComposeTestRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo

/**
 * Picks the lane [lane] names. The tab strip scrolls once the account
 * carries more lanes than fit across the screen, and a tab outside the
 * strip takes a click at a centre that hits nothing, so the strip is
 * scrolled until the tab is inside it before the tap. The scroll goes
 * through the strip's scroll semantics, which bring the tab into view
 * wherever the strip stands.
 */
internal fun ComposeTestRule.selectLane(lane: String) {
    val tab = onNodeWithTag("inbox-tab-$lane")
    waitForIdle()
    tab.performScrollTo()
    waitForIdle()
    tab.performClick()
}
