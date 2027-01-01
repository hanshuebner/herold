package com.netzhansa.herold.shared.sync

import com.netzhansa.herold.shared.auth.BearerCalls
import com.netzhansa.herold.shared.auth.FakeHttp
import com.netzhansa.herold.shared.auth.TokenProvider
import com.netzhansa.herold.shared.auth.respondJson
import com.netzhansa.herold.shared.externalaccount.ExternalAccountKind
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import com.netzhansa.herold.shared.fake.FakeLocalStore
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.request.HttpResponseData
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs

/** What one pass over `GET /api/v1/me/external-accounts` leaves in the store (issue #603). */
class ExternalAccountSyncTest {

    private val store = FakeLocalStore()
    private var answer: MockRequestHandleScope.() -> HttpResponseData = { respondJson(REFUSED) }

    private object Tokens : TokenProvider {
        override suspend fun accessToken(): String = "bearer-1"
        override suspend fun refreshAfterUnauthorized(staleToken: String): String? = null
    }

    private fun sync(): ExternalAccountSync {
        val http = FakeHttp.client { request ->
            assertEquals("https://mail.example/api/v1/me/external-accounts", request.url.toString())
            assertEquals("Bearer bearer-1", request.headers[HttpHeaders.Authorization])
            answer()
        }
        return ExternalAccountSync(http, "https://mail.example/", BearerCalls(Tokens), store)
    }

    private suspend fun held() = store.refusedExternalAccounts().first()

    @Test
    fun aRefusalIsStoredAndARecoveryClearsIt() = runTest {
        val sync = sync()
        assertEquals(SyncStatus.Idle, sync.pass())
        assertEquals(listOf(ACCOUNT), held())

        answer = { respondJson(REFUSED.replace("refused", "ok")) }
        assertEquals(SyncStatus.Idle, sync.pass())
        assertEquals(emptyList(), held())
    }

    @Test
    fun aFailedFetchKeepsWhatIsKnown() = runTest {
        val sync = sync()
        val failures = listOf<MockRequestHandleScope.() -> HttpResponseData>(
            { respondJson("{}", HttpStatusCode.ServiceUnavailable) },
            { respondJson("{}", HttpStatusCode.Forbidden) },
            { respondJson("<html></html>") },
            { error("connection reset") },
        )
        failures.forEach {
            answer = it
            assertIs<SyncStatus.Failed>(sync.pass())
            assertEquals(emptyList(), held(), "a failure raises no notice")
        }

        answer = { respondJson(REFUSED) }
        sync.pass()
        failures.forEach {
            answer = it
            assertIs<SyncStatus.Failed>(sync.pass())
            assertEquals(listOf(ACCOUNT), held(), "a failure keeps the notice")
        }
    }

    @Test
    fun aServerWithoutTheEndpointShowsNothing() = runTest {
        store.replaceRefusedExternalAccounts(listOf(ACCOUNT))
        answer = { respondJson("{}", HttpStatusCode.NotFound) }
        assertEquals(SyncStatus.Idle, sync().pass())
        assertEquals(emptyList(), held())
    }

    private companion object {
        val ACCOUNT = RefusedExternalAccount(ExternalAccountKind.SMTP, "800002", "me@work.example")
        const val REFUSED = """{"items":[{"kind":"smtp","id":"800002","account":"me@work.example",
            "auth":"password","state":"refused","since":"2027-01-01T08:00:00Z"}]}"""
    }
}
