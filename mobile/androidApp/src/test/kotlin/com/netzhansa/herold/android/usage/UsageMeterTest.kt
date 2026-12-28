package com.netzhansa.herold.android.usage

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** REQ-AND-SYS-55: who gets reports, and what counts as time in use. */
class UsageMeterTest {
    private var ids = 0
    private val meter = UsageMeter { "use-${++ids}" }

    @Test
    fun reportsGoToTheOneServerThatKeepsStatistics() {
        assertEquals("https://mail.netzhansa.com/_stats/use", usageReportUrl("https://mail.netzhansa.com"))
        assertEquals("https://mail.netzhansa.com/_stats/use", usageReportUrl("https://mail.netzhansa.com:443/"))
        listOf(
            "https://mail.example.org",
            "https://mail.netzhansa.com.example.org",
            "https://example.org/mail.netzhansa.com",
            "https://mail.netzhansa.com@example.org",
            "https://mail.netzhansa.com:8443",
            "http://mail.netzhansa.com",
            "http://10.0.2.2:8080",
            "not a url",
            "",
        ).forEach { assertNull(usageReportUrl(it), it) }
    }

    @Test
    fun onlyTimeOnTheScreenCounts() {
        assertTrue(meter.started(1_000))
        assertEquals(4, meter.activeSeconds(5_000))
        assertTrue(meter.stopped(11_000))
        assertEquals(10, meter.activeSeconds(500_000))
        assertTrue(meter.started(600_000))
        assertEquals(15, meter.activeSeconds(605_000))
        assertEquals("use-1", meter.id)
    }

    @Test
    fun anotherActivityOfTheAppGoesOnWithTheUse() {
        assertTrue(meter.started(0))
        assertFalse(meter.started(10_000))
        assertFalse(meter.stopped(10_500))
        assertEquals(20, meter.activeSeconds(20_000))
        assertTrue(meter.stopped(30_000))
    }

    @Test
    fun halfAnHourAwayBeginsANewUse() {
        meter.started(0)
        meter.stopped(60_000)
        meter.started(60_000 + 30 * 60_000)
        assertEquals("use-1", meter.id)
        meter.stopped(61_000 + 30 * 60_000)
        meter.started(62_000 + 60 * 60_000)
        assertEquals("use-2", meter.id)
        assertEquals(0, meter.activeSeconds(62_000 + 60 * 60_000))
    }
}
