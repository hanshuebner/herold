package com.netzhansa.herold.shared.store

import app.cash.sqldelight.driver.jdbc.sqlite.JdbcSqliteDriver
import com.netzhansa.herold.shared.externalaccount.ExternalAccountKind
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlin.test.Test
import kotlin.test.assertEquals

/** The refused external accounts in the store the app ships (issue #603). */
class SqlDelightLocalStoreExternalAccountTest {

    @Test
    fun aReplacementIsWholeAndKeepsItsOrderAndSignOutClearsIt() = runBlocking {
        val driver = JdbcSqliteDriver(JdbcSqliteDriver.IN_MEMORY)
        HeroldDatabase.Schema.create(driver)
        val store = SqlDelightLocalStore(HeroldDatabase(driver), InMemoryBlobFileStore())
        val smtp = RefusedExternalAccount(ExternalAccountKind.SMTP, "1", "z@example.org")
        val imap = RefusedExternalAccount(ExternalAccountKind.IMAP, "1", "a@example.org")
        val calendar = RefusedExternalAccount(ExternalAccountKind.CALENDAR, "google", "m@example.org")

        store.replaceRefusedExternalAccounts(listOf(smtp, imap))
        assertEquals(listOf(smtp, imap), store.refusedExternalAccounts().first())

        store.replaceRefusedExternalAccounts(listOf(calendar, smtp))
        assertEquals(listOf(calendar, smtp), store.refusedExternalAccounts().first())

        store.clearAll()
        assertEquals(emptyList(), store.refusedExternalAccounts().first())
    }
}
