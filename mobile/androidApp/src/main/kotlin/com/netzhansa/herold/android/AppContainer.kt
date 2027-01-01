package com.netzhansa.herold.android

import android.content.Context
import com.netzhansa.herold.android.diag.DiagLog
import com.netzhansa.herold.android.diag.CrashStore
import com.netzhansa.herold.android.diag.PendingReportStore
import com.netzhansa.herold.shared.actions.CategoryActions
import com.netzhansa.herold.shared.actions.FilterActions
import com.netzhansa.herold.shared.actions.MailActions
import com.netzhansa.herold.shared.actions.UndoActions
import com.netzhansa.herold.shared.actions.UndoCenter
import com.netzhansa.herold.shared.actions.UndoMessages
import com.netzhansa.herold.shared.compose.AddressBook
import com.netzhansa.herold.shared.compose.Composer
import com.netzhansa.herold.shared.compose.Drafts
import com.netzhansa.herold.android.auth.UnlockController
import com.netzhansa.herold.shared.auth.AppPasswordClient
import com.netzhansa.herold.shared.auth.AuthClient
import com.netzhansa.herold.shared.auth.BearerCalls
import com.netzhansa.herold.shared.auth.Credential
import com.netzhansa.herold.shared.auth.CredentialsClient
import com.netzhansa.herold.shared.auth.KeystoreTokenStore
import com.netzhansa.herold.shared.auth.OAuthClient
import com.netzhansa.herold.shared.auth.OAuthClientConfig
import com.netzhansa.herold.shared.auth.OAuthSignIn
import com.netzhansa.herold.shared.auth.OAuthSignInResult
import com.netzhansa.herold.shared.auth.SessionAuthenticator
import com.netzhansa.herold.shared.auth.SignInResult
import com.netzhansa.herold.shared.auth.StepUpClient
import com.netzhansa.herold.shared.auth.StepUpCoordinator
import com.netzhansa.herold.shared.createHttpClient
import com.netzhansa.herold.shared.diag.BugReportSender
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import com.netzhansa.herold.shared.jmap.EventSourceClient
import com.netzhansa.herold.shared.jmap.ImageProxyClient
import com.netzhansa.herold.android.push.ExternalAccountNotifier
import com.netzhansa.herold.android.push.PushController
import com.netzhansa.herold.android.push.ShadeNotifications
import com.netzhansa.herold.android.work.OutboxWorker
import com.netzhansa.herold.shared.jmap.JmapClient
import com.netzhansa.herold.shared.links.ComposePrefill
import com.netzhansa.herold.shared.llm.Transparency
import com.netzhansa.herold.shared.outbox.ComposePayload
import com.netzhansa.herold.shared.outbox.FileBlobSpool
import com.netzhansa.herold.shared.outbox.Outbox
import com.netzhansa.herold.shared.outbox.OutboxKind
import com.netzhansa.herold.shared.outbox.OutboxDrainer
import com.netzhansa.herold.shared.outbox.OutboxEntry
import com.netzhansa.herold.shared.push.PushRegistrar
import com.netzhansa.herold.shared.mail.UnsubscribeClient
import com.netzhansa.herold.shared.search.MailSearch
import com.netzhansa.herold.shared.store.LocalStore
import com.netzhansa.herold.shared.sync.ExternalAccountSync
import com.netzhansa.herold.shared.update.AppUpdateClient
import com.netzhansa.herold.android.update.AppUpdates
import com.netzhansa.herold.shared.store.FileBlobFileStore
import com.netzhansa.herold.shared.store.SqlDelightLocalStore
import com.netzhansa.herold.shared.store.Tombstones
import com.netzhansa.herold.shared.store.createDatabase
import com.netzhansa.herold.shared.store.DatabaseDriverFactory
import com.netzhansa.herold.shared.sync.AndroidConnectivityMonitor
import com.netzhansa.herold.shared.sync.SyncEngine
import com.netzhansa.herold.shared.sync.SyncScheduler
import com.netzhansa.herold.shared.sync.SyncStatus
import com.netzhansa.herold.shared.sync.Reachability
import com.netzhansa.herold.shared.sync.ReachabilityCoordinator
import com.netzhansa.herold.shared.sync.offlineIndication
import io.ktor.client.HttpClient
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/** The default herold deployment; editable on the sign-in screen. */
const val DEFAULT_BASE_URL = "https://mail.netzhansa.com"

/** How long sign-out waits for the push subscription to be dropped. */
private const val PUSH_UNREGISTER_TIMEOUT_MS = 5_000L

/** Where the drain's transport failures go: the log, never the screen. */
private const val OUTBOX_TAG = "HeroldOutbox"

/** What the reconciler is doing, in the diagnostic ring. */
private const val SYNC_TAG = "herold.sync"

/** What the session is doing, in the diagnostic ring. */
private const val AUTH_TAG = "herold.auth"

/** What the phone's network and the client's own traffic say. */
private const val NET_TAG = "herold.net"

/**
 * Everything a signed-in session owns. It exists only while a bearer token
 * does; signing out drops it along with the local database's contents
 * (REQ-AND-AUTH-21).
 */
class SessionScope(
    val baseUrl: String,
    val client: JmapClient,
    val syncEngine: SyncEngine,
    /**
     * The loop that keeps the store level with the server while the
     * shell holds the foreground, and the forced pass a refresh, a push
     * and a return to the foreground ask for (issue #436).
     */
    val syncScheduler: SyncScheduler,
    /**
     * The loop that keeps the refused external accounts level with the
     * server while the shell holds the foreground (REQ-AND-NAV-61).
     */
    val externalAccounts: SyncScheduler,
    /**
     * One pass over the refused external accounts, which also takes the
     * notifications of repaired ones out of the shade (REQ-AND-PUSH-15).
     */
    val syncExternalAccounts: suspend () -> SyncStatus,
    /** The outbox's submitter; the shell watches its failures. */
    val drainer: OutboxDrainer,
    /**
     * Asks for a drain of the outbox, off any screen's lifetime. The
     * delay is how long the first attempt waits, which is what holds a
     * send inside its undo window (issue #354).
     */
    val requestDrain: (delayMs: Long) -> Unit,
    val actions: MailActions,
    /** What a saved draft is discarded through (issue #371). */
    val drafts: Drafts,
    /** Filter-rule writes: the filters screen, mute and block (suite REQ-FLT-20). */
    val filters: FilterActions,
    /** Category settings: a label's disposition and the pinned order (suite REQ-CAT-04/05/11). */
    val categories: CategoryActions,
    /** The RFC 8058 one-click POST, off the session's own client (REQ-UNS-20). */
    val unsubscribe: UnsubscribeClient,
    /** The prompts, the models and the per-message classifier detail (suite G7). */
    val transparency: Transparency,
    val eventSource: EventSourceClient,
    val imageProxy: ImageProxyClient,
    val pushRegistrar: PushRegistrar,
    val composer: Composer,
    val addressBook: AddressBook,
    val search: MailSearch,
    /** The account's active sessions and grants (REQ-AND-AUTH-22). */
    val credentials: CredentialsClient,
    /** App passwords for other mail clients; minting one needs a step-up. */
    val appPasswords: AppPasswordClient,
    /** The six-digit sheet an elevated operation waits on (REQ-AND-AUTH-20). */
    val stepUp: StepUpCoordinator,
    /** The server's newest Android release and its APK (REQ-AND-UPD-10..12). */
    val updates: AppUpdateClient,
)

/**

 * A compose a share, a `mailto:` link, an unsubscribe or a shortcut asked
 * for (REQ-AND-SYS-01/03/22, REQ-UNS-22), waiting for the shell to open
 * the composer on it. [attachments] are the shared files' content URIs;
 * they go up the composer's own attachment path once it is on screen.
 */
data class ComposeHandoff(
    val prefill: ComposePrefill,
    val attachments: List<String> = emptyList(),
)

/**
 * The message "Create filter from this message" was invoked on, waiting
 * for the editor to open on it (suite REQ-FLT-32).
 */
data class FilterSeed(val accountId: String, val fromEmail: String, val subject: String)

/** Where the sign-in screen is in the authorization-code flow. */
sealed interface SignInState {
    data object Idle : SignInState

    /** The Custom Tab has the foreground; the app is waiting for the redirect. */
    data object AwaitingBrowser : SignInState

    /** The callback arrived; the code is being exchanged for tokens. */
    data object Exchanging : SignInState

    data class Failed(val message: String) : SignInState
}

/**
 * The app's object graph. The local store outlives a session so the inbox
 * renders from it before the first network call (REQ-AND-SYNC-03); the JMAP
 * client and the sync engine are rebuilt per sign-in because the base URL is
 * chosen there.
 */
class AppContainer(context: Context) {

    private val appContext: Context = context.applicationContext

    private val httpClient: HttpClient = createHttpClient()

    /**
     * The scope work outlives a screen in: an outbox drain runs here, so
     * navigating away from the screen that started an action does not
     * cancel the change the user already saw applied (issue #345).
     */
    private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    /** Undo offers an action parks for the list that shows them (issue #345). */
    val undo = UndoCenter { System.currentTimeMillis() }

    val tokenStore = KeystoreTokenStore(context)

    /**
     * The rows a discard or a server-side destroy took away, held
     * against the fetches that were already in flight (issue #371).
     */
    private val tombstones = Tombstones({ System.currentTimeMillis() })

    val store: LocalStore = SqlDelightLocalStore(
        database = createDatabase(DatabaseDriverFactory(context)),
        // Cached blob bytes are files under the cache directory; the row
        // holds the metadata and the file's path (issue #420).
        blobFiles = FileBlobFileStore(context),
        dispatcher = Dispatchers.IO,
        now = { System.currentTimeMillis() },
        tombstones = tombstones,
    )

    /** Attachment bytes a queued send still has to upload (REQ-AND-SYNC-21). */
    val spool = FileBlobSpool(context.applicationContext)

    /** The durable queue of pending mutations (REQ-AND-SYNC-20..25). */
    val outbox = Outbox(store) { System.currentTimeMillis() }

    /** The bug reporter's send path: the bug-reports API through the outbox (REQ-AND-SYS-53). */
    val bugReports = BugReportSender(outbox, spool)

    /**
     * The report the maintainer is still adding screens to, kept in app
     * storage so the captures outlive the process (issue #424).
     */
    val pendingBugReport = PendingReportStore(context)
    /**
     * The trace of a crash, waiting for the next report to carry it
     * (issue #420). It also tells the shell that the last run ended
     * abnormally, which is what keeps a restore off the screen the app
     * died on.
     */
    val crashRecords = CrashStore(context)


    /**
     * True while a "Report a problem" or a shake is waiting for the
     * shell to take its capture (REQ-AND-SYS-50/51). It is held here
     * because the menu items that raise it are on several screens and
     * the capture belongs to the one host that can read the window.
     */
    val bugReportRequested = MutableStateFlow(false)

    /** Asks the shell for a bug report, from a menu item or a shake. */
    fun requestBugReport() {
        bugReportRequested.value = true
    }

    /**
     * A compose the user took back within its undo window, waiting for
     * the shell to reopen the composer on it (issue #354).
     */
    val composeResume = MutableStateFlow<ComposePayload?>(null)

    /**
     * What a share, a mailto: link, an unsubscribe or a shortcut opens
     * the composer on (REQ-AND-SYS-01/03, REQ-UNS-22).
     */
    val composeHandoff = MutableStateFlow<ComposeHandoff?>(null)

    /** What the filter editor opens with when a message seeded it. */
    val filterSeed = MutableStateFlow<FilterSeed?>(null)

    /** The platform's connectivity, which drives the drain and the chip. */
    private val connectivity = AndroidConnectivityMonitor(context.applicationContext, appScope)

    /**
     * What the client's own requests say about reaching the server. The
     * platform reports a validated network for a moment after the radio
     * has gone, so a send in that window fails on the wire; the chip says
     * "offline" because of this, not only because of the radio
     * (issue #370).
     */
    private val reachability = Reachability()

    /**
     * Ties what the transport meets into the platform reading (issue
     * #479): a resolution recovery clears a stale "down" reading
     * without waiting on a platform callback nothing here prompts, and
     * a run of failures asks the platform to revalidate the network it
     * still calls up.
     */
    private val reachabilityCoordinator = ReachabilityCoordinator(reachability, connectivity, appScope)

    /**
     * Whether the shell says the phone is offline. It lags the radio by
     * the grace period, so a drop the user would not have noticed does
     * not flash a chip at them (REQ-AND-SYNC-30).
     */
    val offline: StateFlow<Boolean> =
        combine(connectivity.online, reachability.reachable) { up, reached -> up && reached }
            .offlineIndication()
            .stateIn(appScope, SharingStarted.Eagerly, false)

    /** What the notice on the main screens shows (REQ-AND-NAV-60). */
    val refusedExternalAccounts: StateFlow<List<RefusedExternalAccount>> =
        store.refusedExternalAccounts().stateIn(appScope, SharingStarted.Eagerly, emptyList())

    private val authClient = AuthClient(httpClient, tokenStore)

    /** The unlock the token release waits on when the user turned it on. */
    val unlock = UnlockController(context)

    private val oauthConfig = OAuthClientConfig.DEFAULT

    private val oauthClient = OAuthClient(httpClient, oauthConfig)

    /** The authorization-code flow's two halves, either side of the browser. */
    private val oauthSignIn = OAuthSignIn(
        oauth = oauthClient,
        tokens = tokenStore,
        pending = tokenStore,
        config = oauthConfig,
        now = { System.currentTimeMillis() },
    )

    private val _signInState = MutableStateFlow<SignInState>(SignInState.Idle)
    val signInState: StateFlow<SignInState> = _signInState.asStateFlow()

    /** Push registration and the memory of a declined permission (REQ-AND-PUSH-01/03). */
    val push: PushController = PushController(context.applicationContext, this)

    /**
     * Keeps the choice on the device and sends it to herold, off the
     * settings screen's lifetime (REQ-AND-PUSH-16). A change made without
     * a connection reaches herold with the next foreground.
     */
    fun setExternalAccountNotices(enabled: Boolean) {
        push.externalAccountNotices = enabled
        appScope.launch { push.registerCurrentTransport() }
    }

    /**
     * Serialises the three writers of the session: the restore of a
     * stored token, a sign-in and a sign-out. They race on a cold start
     * where the user signs out while the restore is still reading the
     * token, which leaves a session behind whose token is already gone.
     */
    private val sessionMutex = Mutex()
    private val _session = MutableStateFlow<SessionScope?>(null)
    val session: StateFlow<SessionScope?> = _session.asStateFlow()

    /**
     * The update check, the bar's offer and the install it starts
     * (REQ-AND-UPD-10..12). It outlives a screen so a download keeps going
     * while the user reads mail.
     */
    val updates = AppUpdates(appContext, { _session.value }, appScope)

    /**
     * The account the shell is scoped to, null for the combined view
     * (suite REQ-MAIL-SUB-02). It is held here because compose and search
     * are scoped by it as well, not only the message list.
     */
    val accountScope = MutableStateFlow<String?>(null)

    /** True once [restore] has run, so the shell does not flash the sign-in screen. */
    private val _restored = MutableStateFlow(false)
    val restored: StateFlow<Boolean> = _restored.asStateFlow()

    init {
        // A connection returning is what the queue has been waiting for
        // (REQ-AND-SYNC-22); the drain follows it without the user
        // having to open anything.
        appScope.launch {
            connectivity.online.collect { up ->
                if (!up) return@collect
                // The radio is back; what the last failed request said
                // about reaching the server no longer holds, and the
                // drain that follows is what decides again.
                reachability.reached()
                session.value?.requestDrain?.invoke(0)
            }
        }
        // What the reconciler last did is the first thing a report of
        // "nothing arrives" has to answer, so it goes in the ring.
        appScope.launch {
            session.collectLatest { current ->
                current?.syncEngine?.status?.collect { status ->
                    DiagLog.i(SYNC_TAG, "sync $status")
                }
            }
        }
        // Why the indicator says what it says: the platform's network
        // and what the client's own requests met, which are the two
        // halves of the offline indication (REQ-AND-SYNC-30).
        appScope.launch {
            combine(connectivity.online, reachability.reachable) { up, reached -> up to reached }
                .distinctUntilChanged()
                .collect { (up, reached) ->
                    DiagLog.i(NET_TAG, "network up=$up serverReached=$reached")
                }
        }
        // A refusal the drain met is recorded rather than flashed: the
        // entry stays in the outbox with its reason, the status
        // indicator turns, and the line is in the ring the diagnostics
        // screen shows (REQ-AND-SYNC-23/30, issue #421).
        appScope.launch {
            session.collectLatest { current ->
                current?.drainer?.failures?.collect { failure ->
                    DiagLog.w(OUTBOX_TAG, "${failure.label} failed: ${failure.message}")
                    // A discard the server would not take is the one
                    // failure the user is told about as it happens: the
                    // draft they threw away is back, and nothing else
                    // on screen says so (issue #371).
                    if (failure.kind == OutboxKind.DESTROY) {
                        undo.offer(
                            message = UndoMessages.DISCARD_FAILED + ": " + failure.message,
                            windowMs = null,
                            actionLabel = UndoActions.DISMISS,
                        ) {}
                    }
                }
            }
        }
    }

    /**
     * The account whose cached mail holds [threadId]. A link that carries
     * only the Suite's thread id - an App Link, a shared thread URL - does
     * not name an account, and the store is what knows which one it is.
     * With nothing cached the first account answers, and its sync engine
     * fetches the thread when the screen opens (issue #339).
     */
    suspend fun accountHolding(threadId: String): String? {
        val accounts = store.accountList()
        accounts.forEach { account ->
            if (store.threadEmailList(account.id, threadId).isNotEmpty()) return account.id
        }
        return accounts.firstOrNull()?.id
    }

    /** The server the last sign-in was against, offered again on the sign-in screen. */
    suspend fun rememberedBaseUrl(): String? = tokenStore.baseUrl()

    /** Re-opens the session a stored token already authorises (token survives process death). */
    suspend fun restore() = sessionMutex.withLock {
        if (_session.value == null) {
            val token = tokenStore.currentToken()
            val baseUrl = tokenStore.baseUrl()
            if (!token.isNullOrBlank() && !baseUrl.isNullOrBlank()) {
                unlock.lockIfEnabled()
                _session.value = buildSession(baseUrl)
            }
        }
        _restored.value = true
    }

    /**
     * Mints an authorization request against [baseUrl] and returns the
     * URL for the Custom Tab (REQ-AND-AUTH-01). The PKCE verifier is in
     * Keystore-backed storage before the browser opens, so the exchange
     * survives this process being killed behind it.
     */
    suspend fun beginSignIn(baseUrl: String): String {
        val normalised = baseUrl.trim().trimEnd('/')
        val url = oauthSignIn.begin(normalised)
        _signInState.value = SignInState.AwaitingBrowser
        return url
    }

    /**
     * Takes the redirect the browser came back on and finishes the
     * exchange (REQ-AND-AUTH-02). Runs on the container's scope so the
     * callback activity can finish immediately.
     */
    fun completeSignIn(callbackUri: String) {
        _signInState.value = SignInState.Exchanging
        appScope.launch {
            when (val result = oauthSignIn.complete(callbackUri)) {
                is OAuthSignInResult.Success -> openSession(result.baseUrl)
                is OAuthSignInResult.Failed -> _signInState.value = SignInState.Failed(result.message)
            }
        }
    }

    /** The user left the Custom Tab without authorising. */
    suspend fun abandonSignIn() {
        oauthSignIn.abandon()
        _signInState.value = SignInState.Idle
    }

    /** Clears a message the sign-in screen has shown. */
    fun clearSignInError() {
        if (_signInState.value is SignInState.Failed) _signInState.value = SignInState.Idle
    }

    /**
     * The debug-build fallback onto the device-token grant, for the
     * emulator harness and for a device with no browser. The release
     * sign-in is the Custom Tab flow above.
     */
    suspend fun signInWithPassword(
        baseUrl: String,
        email: String,
        password: String,
        totpCode: String?,
    ): SignInResult {
        val normalised = baseUrl.trim().trimEnd('/')
        val result = authClient.signIn(normalised, email.trim(), password, totpCode)
        if (result is SignInResult.Success) openSession(normalised)
        return result
    }

    /**
     * Opens the session the freshly stored token authorises: notes which
     * principal it belongs to, drops another principal's cached mail,
     * and records this device's own grant so the sessions screen can
     * mark and revoke it (REQ-AND-AUTH-21/22).
     */
    private suspend fun openSession(baseUrl: String) = sessionMutex.withLock {
        tokenStore.setBaseUrl(baseUrl)
        val session = buildSession(baseUrl)
        val username = runCatching { session.client.session().username }.getOrNull()
        val previous = tokenStore.principal()
        if (!username.isNullOrBlank() && !previous.isNullOrBlank() && previous != username) {
            // A different account on the same install: the cached mail
            // of the previous one does not carry over (REQ-AND-AUTH-21).
            announceDropped(store.clearAll(), "another principal signed in on this install")
            ExternalAccountNotifier.withdrawRepaired(appContext, emptyList())
        }
        if (!username.isNullOrBlank()) tokenStore.setPrincipal(username)
        tokenStore.setGrantId(
            runCatching { session.credentials.currentGrantId() }.getOrNull(),
        )
        DiagLog.i(AUTH_TAG, "session opened against $baseUrl")
        _signInState.value = SignInState.Idle
        _session.value = session
    }

    /**
     * The session ended server-side - the grant revoked, the refresh
     * token reused or expired. The credential is already gone; the
     * cached mail stays until a different principal signs in
     * (REQ-AND-AUTH-04/20).
     */
    private suspend fun sessionLost() {
        DiagLog.w(AUTH_TAG, "the session ended server-side")
        _session.value = null
        accountScope.value = null
        tokenStore.setGrantId(null)
        _signInState.value = SignInState.Failed("Your session ended. Sign in again.")
    }

    /** Revokes this device's grant server-side and clears the account's local rows. */
    suspend fun signOut() = sessionMutex.withLock {
        val current = _session.value
        // Drop the push subscription first: it is bound to the principal
        // whose token is about to be forgotten (REQ-AND-PUSH-02). It is
        // bounded: signing out must not wait on the push transport,
        // which on a cold process is still bringing itself up.
        runCatching { withTimeoutOrNull(PUSH_UNREGISTER_TIMEOUT_MS) { push.unregister() } }
        // Then the grant itself, which is what makes the token stop
        // working everywhere rather than only on this device
        // (REQ-AND-AUTH-21).
        val grantId = tokenStore.grantId()
        if (current != null && grantId != null) {
            runCatching { current.credentials.revoke(Credential.KIND_OAUTH2_GRANT, grantId) }
        }
        _session.value = null
        accountScope.value = null
        tokenStore.setGrantId(null)
        tokenStore.setPrincipal(null)
        authClient.signOut()
        oauthSignIn.abandon()
        unlock.unlocked()
        DiagLog.i(AUTH_TAG, "signed out; the account's local rows are dropped")
        _signInState.value = SignInState.Idle
        // An unsent report belongs to the account that would have sent
        // it (REQ-AND-SYS-53), so it goes with the account's rows.
        pendingBugReport.clear()
        announceDropped(store.clearAll(), "the account signed out")
        ExternalAccountNotifier.withdrawRepaired(appContext, emptyList())
    }

    /**
     * Says what unsent work went with the account's rows
     * (REQ-AND-SYNC-28, issue #420). An outbox entry is a write the user
     * made and a queued bug report is the evidence for its own defect,
     * so neither leaves without a line naming it: the ring carries it
     * into the next report and logcat has it on the device.
     */
    private fun announceDropped(dropped: List<OutboxEntry>, reason: String) {
        if (dropped.isEmpty()) return
        DiagLog.w(
            OUTBOX_TAG,
            "${dropped.size} unsent outbox ${if (dropped.size == 1) "entry is" else "entries are"} " +
                "dropped because $reason",
        )
        dropped.forEach { entry ->
            DiagLog.w(
                OUTBOX_TAG,
                "dropped ${entry.kind} \"${entry.label}\" (${entry.state}, " +
                    "${entry.attempts} attempts${entry.lastError?.let { ", last error: $it" }.orEmpty()})",
            )
        }
    }

    /**
     * Drains the outbox and, when something reached the server, folds the
     * result back in: the Sent copy of a message the drain submitted is
     * what the user expects to see next.
     */
    private fun drain(syncEngine: SyncEngine, delayMs: Long) {
        // The background job covers what this pass cannot: the app being
        // closed or killed before the queue is empty (REQ-AND-SYNC-31).
        OutboxWorker.schedule(appContext, delayMs)
        appScope.launch {
            if (delayMs > 0) delay(delayMs)
            val outcome = syncEngine.drainOutbox()
            if (outcome.submitted > 0) syncEngine.syncAll()
        }
        Unit
    }

    private fun buildSession(baseUrl: String): SessionScope {
        // Every network caller takes its token from here, so one
        // refresh serves them all and a refused refresh ends the
        // session once (REQ-AND-AUTH-04).
        val authenticator = SessionAuthenticator(
            store = tokenStore,
            oauth = oauthClient,
            baseUrl = baseUrl,
            now = { System.currentTimeMillis() },
            unlockGate = unlock,
            onSessionLost = { sessionLost() },
        )
        // The TOTP sheet an elevated self-service call raises, and the
        // recovery every REST caller of the account shares
        // (REQ-AND-AUTH-20).
        val stepUp = StepUpCoordinator(
            client = StepUpClient(httpClient, baseUrl, authenticator),
            now = { System.currentTimeMillis() },
        )
        val calls = BearerCalls(authenticator, stepUp)
        // The transport reports what its requests met, so a request
        // that got through clears the offline indication whether or not
        // the pass it belonged to ran to the end (issue #433).
        val client = JmapClient(httpClient, baseUrl, authenticator, reachability)
        val composer = Composer(client, outbox, spool, { System.currentTimeMillis() })
        val drainer = OutboxDrainer(
            api = client,
            store = store,
            outbox = outbox,
            spool = spool,
            composer = composer,
            bugReports = client,
            tombstones = tombstones,
            reachability = reachability,
            log = { message -> DiagLog.i(OUTBOX_TAG, message) },
            now = { System.currentTimeMillis() },
        )
        val syncEngine = SyncEngine(
            api = client,
            store = store,
            outbox = outbox,
            drainer = drainer,
            reachability = reachability,
            // A message read, filed away or deleted on another client
            // reaches the device as a fold, which is where its
            // notification is withdrawn (issue #481).
            notifications = ShadeNotifications(appContext),
            now = { System.currentTimeMillis() },
            log = { message -> DiagLog.i(SYNC_TAG, message) },
        )
        val requestDrain: (Long) -> Unit = { delayMs -> drain(syncEngine, delayMs) }
        // What runs a pass when the event stream has nothing to say: a
        // bounded retry after a failure and a floor under the stream
        // while it is quiet (issue #436).
        val scheduler = SyncScheduler(
            pass = { syncEngine.syncAll() },
            now = { System.currentTimeMillis() },
            log = { message -> DiagLog.i(SYNC_TAG, message) },
        )
        // Apart from the mail pass, so neither waits for nor fails the
        // other. Its calls carry no step-up: nobody asked for them.
        val externalAccountSync =
            ExternalAccountSync(httpClient, baseUrl, BearerCalls(authenticator), store)
        val syncExternalAccounts: suspend () -> SyncStatus = {
            externalAccountSync.pass().also { status ->
                if (status == SyncStatus.Idle) {
                    ExternalAccountNotifier.withdrawRepaired(appContext, store.refusedExternalAccounts().first())
                }
            }
        }
        return SessionScope(
            baseUrl = baseUrl,
            client = client,
            syncEngine = syncEngine,
            syncScheduler = scheduler,
            externalAccounts = SyncScheduler(
                pass = syncExternalAccounts,
                log = { message -> DiagLog.i(SYNC_TAG, "external accounts: $message") },
            ),
            syncExternalAccounts = syncExternalAccounts,
            drainer = drainer,
            requestDrain = requestDrain,
            actions = MailActions(store, outbox) { requestDrain(0) },
            drafts = Drafts(store, outbox) { requestDrain(0) },
            filters = FilterActions(store, outbox) { requestDrain(0) },
            categories = CategoryActions(store, outbox) { requestDrain(0) },
            // The unsubscribe POST goes out on the plain client: no auth
            // plugin, no cookie storage, nothing of the account on it.
            unsubscribe = UnsubscribeClient(httpClient),
            transparency = Transparency(client),
            eventSource = EventSourceClient(httpClient, client, reachability),
            imageProxy = ImageProxyClient(httpClient, client),
            pushRegistrar = PushRegistrar(
                api = client,
                store = store,
                now = { System.currentTimeMillis() },
                newDeviceClientId = { "herold-android-" + java.util.UUID.randomUUID() },
            ),
            composer = composer,
            addressBook = AddressBook(client),
            search = MailSearch(client, store),
            credentials = CredentialsClient(httpClient, baseUrl, calls),
            appPasswords = AppPasswordClient(httpClient, baseUrl, calls),
            stepUp = stepUp,
            updates = AppUpdateClient(httpClient, baseUrl, authenticator, calls),
        )
    }
}
