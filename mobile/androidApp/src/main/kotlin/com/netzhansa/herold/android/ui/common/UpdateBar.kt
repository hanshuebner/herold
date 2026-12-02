package com.netzhansa.herold.android.ui.common

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import com.netzhansa.herold.android.update.AppUpdates
import com.netzhansa.herold.android.update.UpdateInstallState

/**
 * "Update available: X.Y.Z" with its Install button (REQ-AND-UPD-10..12),
 * shown while the account server distributes a build newer than the
 * installed one. It composes to nothing otherwise.
 */
@Composable
fun UpdateBar(updates: AppUpdates, modifier: Modifier = Modifier) {
    val update by updates.available.collectAsStateSafely(null)
    val install by updates.install.collectAsStateSafely(UpdateInstallState.Idle)
    val offered = update ?: return
    Surface(
        color = MaterialTheme.colorScheme.secondaryContainer,
        modifier = modifier.fillMaxWidth().testTag("update-bar"),
    ) {
        Column(modifier = Modifier.padding(start = 16.dp, end = 8.dp, top = 4.dp, bottom = 4.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = "Update available: ${offered.versionName}",
                    style = MaterialTheme.typography.bodyMedium,
                    modifier = Modifier.weight(1f).testTag("update-bar-text"),
                )
                when (install) {
                    UpdateInstallState.Downloading, UpdateInstallState.Installing ->
                        CircularProgressIndicator(
                            strokeWidth = 2.dp,
                            modifier = Modifier.padding(12.dp).size(20.dp).testTag("update-bar-progress"),
                        )
                    else -> TextButton(
                        onClick = { updates.startInstall() },
                        modifier = Modifier.testTag("update-bar-install"),
                    ) { Text("Install") }
                }
            }
            when (val state = install) {
                UpdateInstallState.NeedsPermission -> Text(
                    text = "Allow installs from herold, then tap Install again.",
                    style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.padding(bottom = 4.dp).testTag("update-bar-permission"),
                )
                is UpdateInstallState.Failed -> Text(
                    text = state.message,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.error,
                    modifier = Modifier.padding(bottom = 4.dp).testTag("update-bar-error"),
                )
                else -> Unit
            }
        }
    }
}
