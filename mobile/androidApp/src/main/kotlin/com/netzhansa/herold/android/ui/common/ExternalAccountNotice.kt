package com.netzhansa.herold.android.ui.common

import android.widget.Toast
import androidx.annotation.StringRes
import androidx.compose.foundation.gestures.animateScrollBy
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.KeyboardArrowDown
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.netzhansa.herold.android.AppContainer
import com.netzhansa.herold.android.R
import com.netzhansa.herold.android.SessionScope
import com.netzhansa.herold.android.links.ExternalBrowser
import com.netzhansa.herold.shared.externalaccount.ExternalAccountKind
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import kotlinx.coroutines.launch

/**
 * The external accounts whose sign-in is refused (REQ-AND-NAV-60), one
 * line each: what has stopped, and a button to the page of the Suite's
 * settings that repairs it. It stands until the server reports the
 * sign-in as working and composes to nothing otherwise. The lines scroll
 * within a part of the screen's height, which leaves the content under
 * the notice usable however many accounts are refused; a button under
 * them says that more follow and moves on to those.
 */
@Composable
fun ExternalAccountNotice(container: AppContainer, session: SessionScope) {
    val refused by container.refusedExternalAccounts.collectAsState()
    if (refused.isEmpty()) return
    val context = LocalContext.current
    val scroll = rememberScrollState()
    val scope = rememberCoroutineScope()
    val noBrowser = stringResource(R.string.external_account_no_browser)
    Surface(
        color = MaterialTheme.colorScheme.errorContainer,
        contentColor = MaterialTheme.colorScheme.onErrorContainer,
        modifier = Modifier.fillMaxWidth().testTag("external-account-notice"),
    ) {
        Column(modifier = Modifier.padding(start = 16.dp, end = 8.dp, top = 6.dp)) {
            Text(
                text = pluralStringResource(R.plurals.external_account_title, refused.size, refused.size),
                style = MaterialTheme.typography.titleSmall,
                modifier = Modifier
                    .semantics {
                        heading()
                        liveRegion = LiveRegionMode.Polite
                    }
                    .testTag("external-account-title"),
            )
            Column(
                modifier = Modifier
                    .heightIn(max = (LocalConfiguration.current.screenHeightDp * MAX_SCREEN_SHARE).dp)
                    .verticalScroll(scroll),
            ) {
                refused.forEach { account ->
                    AccountLine(account) {
                        if (!ExternalBrowser.openSuite(context, account.repairUrl(session.baseUrl))) {
                            Toast.makeText(context, noBrowser, Toast.LENGTH_LONG).show()
                        }
                    }
                }
            }
            if (scroll.canScrollForward) {
                TextButton(
                    onClick = { scope.launch { scroll.animateScrollBy(scroll.viewportSize * PAGE_SHARE) } },
                    colors = ButtonDefaults.textButtonColors(
                        contentColor = MaterialTheme.colorScheme.onErrorContainer,
                    ),
                    modifier = Modifier.align(Alignment.CenterHorizontally).testTag("external-account-more"),
                ) {
                    Icon(Icons.Filled.KeyboardArrowDown, contentDescription = null)
                    Text(stringResource(R.string.external_account_more))
                }
            }
        }
    }
}

@Composable
private fun AccountLine(account: RefusedExternalAccount, onRepair: () -> Unit) {
    val tag = "${account.kind.wire}-${account.id}"
    val repairLabel = stringResource(R.string.external_account_repair_label, account.account)
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(
            text = stringResource(account.kind.stoppedText, account.account),
            style = MaterialTheme.typography.bodySmall,
            modifier = Modifier.weight(1f).testTag("external-account-text-$tag"),
        )
        TextButton(
            onClick = onRepair,
            colors = ButtonDefaults.textButtonColors(
                contentColor = MaterialTheme.colorScheme.onErrorContainer,
            ),
            modifier = Modifier
                .semantics { contentDescription = repairLabel }
                .testTag("external-account-repair-$tag"),
        ) { Text(stringResource(R.string.external_account_repair)) }
    }
}

/** The sentence that says what has stopped; its argument is the account's name. */
val ExternalAccountKind.stoppedText: Int
    @StringRes get() = when (this) {
        ExternalAccountKind.CALENDAR -> R.string.external_account_calendar
        ExternalAccountKind.SMTP -> R.string.external_account_smtp
        ExternalAccountKind.IMAP -> R.string.external_account_imap
    }

/** The part of the screen's height the accounts take before they scroll. */
private const val MAX_SCREEN_SHARE = 0.25f

/** How far one press moves: most of what is shown, so a line cut at the edge stays in view. */
private const val PAGE_SHARE = 0.75f
