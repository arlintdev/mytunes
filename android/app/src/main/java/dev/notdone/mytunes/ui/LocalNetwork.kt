package dev.notdone.mytunes.ui

import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.platform.LocalContext

/**
 * Android 17 blocks connections to the local network until the user allows
 * them. A myTunes server is usually at home on that network, so the app asks
 * before signing in, and again on launch if the answer was never given.
 */
object LocalNetwork {
    const val PERMISSION = "android.permission.ACCESS_LOCAL_NETWORK"

    fun needsAsking(context: Context): Boolean =
        Build.VERSION.SDK_INT >= 37 &&
            context.checkSelfPermission(PERMISSION) != PackageManager.PERMISSION_GRANTED
}

/** Returns a function that asks (when needed) and then runs `then`, whatever the answer. */
@Composable
fun rememberLocalNetworkGate(then: () -> Unit): () -> Unit {
    val context = LocalContext.current
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { then() }
    return { if (LocalNetwork.needsAsking(context)) launcher.launch(LocalNetwork.PERMISSION) else then() }
}

/** Asks once when shown, for a session restored from a previous launch. */
@Composable
fun AskForLocalNetworkOnce() {
    val context = LocalContext.current
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {}
    LaunchedEffect(Unit) { if (LocalNetwork.needsAsking(context)) launcher.launch(LocalNetwork.PERMISSION) }
}
