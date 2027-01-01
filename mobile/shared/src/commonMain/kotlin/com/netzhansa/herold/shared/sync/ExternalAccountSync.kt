package com.netzhansa.herold.shared.sync

import com.netzhansa.herold.shared.auth.BearerCalls
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import com.netzhansa.herold.shared.store.LocalStore
import io.ktor.client.HttpClient
import io.ktor.client.request.get
import io.ktor.client.request.header
import io.ktor.http.HttpHeaders
import kotlinx.coroutines.CancellationException

/**
 * Keeps the store's refused external accounts level with herold's
 * `GET /api/v1/me/external-accounts` (REQ-AND-NAV-61). The endpoint is a
 * plain list with no delta, so a pass replaces what the store holds.
 *
 * [pass] is run by a [SyncScheduler], which starts with the foreground,
 * repeats a failed pass on its backoff and is woken by a [STATE_TYPE]
 * state change.
 */
class ExternalAccountSync(
    private val httpClient: HttpClient,
    private val baseUrl: String,
    private val calls: BearerCalls,
    private val store: LocalStore,
) {
    /**
     * Asks the server once. A failure leaves the store as it is. A 404 is
     * a server without the endpoint, which has nothing to report.
     */
    suspend fun pass(): SyncStatus = try {
        val answered = calls.call { token ->
            httpClient.get("${baseUrl.trimEnd('/')}$PATH") {
                header(HttpHeaders.Authorization, "Bearer $token")
            }
        }
        when {
            answered.isSuccess -> {
                store.replaceRefusedExternalAccounts(RefusedExternalAccount.parse(answered.body))
                SyncStatus.Idle
            }
            answered.status == NOT_FOUND -> {
                store.replaceRefusedExternalAccounts(emptyList())
                SyncStatus.Idle
            }
            else -> SyncStatus.Failed("the external accounts list failed (${answered.status})")
        }
    } catch (c: CancellationException) {
        throw c
    } catch (t: Throwable) {
        SyncStatus.Failed(t.message ?: "the external accounts list failed")
    }

    companion object {
        const val PATH = "/api/v1/me/external-accounts"

        /** The state type that moves when an account is refused or recovers. */
        const val STATE_TYPE = "ExternalAccount"

        private const val NOT_FOUND = 404
    }
}
