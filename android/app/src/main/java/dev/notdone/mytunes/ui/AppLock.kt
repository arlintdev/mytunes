package dev.notdone.mytunes.ui

import android.content.Context
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_WEAK
import androidx.biometric.BiometricManager.Authenticators.DEVICE_CREDENTIAL
import androidx.biometric.BiometricPrompt
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Fingerprint
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.activity.compose.LocalActivity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow

/**
 * The app lock: fingerprint, face or the phone's screen lock before the
 * library opens, at launch and after five minutes away. Off until turned on.
 *
 * It is a lock on the app, not on the stored sign-in: the playback service
 * needs the tokens to keep music going while the app is locked, so they stay
 * in the app's private storage as before. The password is never stored.
 */
class AppLock(context: Context) {
    private val appContext = context.applicationContext
    private val prefs = appContext.getSharedPreferences("lock", Context.MODE_PRIVATE)

    private val _enabled = MutableStateFlow(prefs.getBoolean(KEY, false))
    val enabled: StateFlow<Boolean> = _enabled

    private val _locked = MutableStateFlow(false)
    val locked: StateFlow<Boolean> = _locked

    private var leftAt = 0L

    enum class Method { Biometric, ScreenLock, Unavailable }

    val method: Method
        get() {
            val m = BiometricManager.from(appContext)
            return when {
                m.canAuthenticate(BIOMETRIC_WEAK) == BiometricManager.BIOMETRIC_SUCCESS -> Method.Biometric
                m.canAuthenticate(DEVICE_CREDENTIAL) == BiometricManager.BIOMETRIC_SUCCESS -> Method.ScreenLock
                else -> Method.Unavailable
            }
        }

    fun setEnabled(on: Boolean) {
        prefs.edit().putBoolean(KEY, on).apply()
        _enabled.value = on
        if (!on) _locked.value = false
    }

    fun lockOnLaunch() { if (_enabled.value) _locked.value = true }
    fun lockNow() { if (_enabled.value) _locked.value = true }
    fun unlocked() { _locked.value = false }

    fun leftApp() { leftAt = System.currentTimeMillis() }
    fun cameBack() {
        if (_enabled.value && leftAt > 0 && System.currentTimeMillis() - leftAt >= AWAY_MS) _locked.value = true
        leftAt = 0
    }

    /** Shows the system prompt; `done(true)` once the person is verified. */
    fun authenticate(activity: FragmentActivity, title: String, done: (Boolean, String?) -> Unit) {
        val prompt = BiometricPrompt(activity, ContextCompat.getMainExecutor(activity), object : BiometricPrompt.AuthenticationCallback() {
            override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) = done(true, null)
            override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                val cancelled = errorCode == BiometricPrompt.ERROR_USER_CANCELED || errorCode == BiometricPrompt.ERROR_CANCELED ||
                    errorCode == BiometricPrompt.ERROR_NEGATIVE_BUTTON
                done(false, if (cancelled) null else errString.toString())
            }
        })
        prompt.authenticate(
            BiometricPrompt.PromptInfo.Builder()
                .setTitle(title)
                .setAllowedAuthenticators(BIOMETRIC_WEAK or DEVICE_CREDENTIAL)
                .build(),
        )
    }

    private companion object {
        const val KEY = "enabled"
        const val AWAY_MS = 5 * 60_000L
    }
}

@Composable
fun LockScreen(lock: AppLock, onUsePassword: () -> Unit) {
    val activity = LocalActivity.current as FragmentActivity
    var message by remember { mutableStateOf<String?>(null) }
    val method = remember { lock.method }
    fun unlock() {
        message = null
        lock.authenticate(activity, "Unlock myTunes") { ok, error ->
            if (ok) lock.unlocked() else message = error
        }
    }
    // Ask straight away: opening the app is the intent to unlock it.
    LaunchedEffect(Unit) { if (method != AppLock.Method.Unavailable) unlock() }

    Column(
        Modifier.fillMaxSize().padding(32.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp, Alignment.CenterVertically),
    ) {
        Spacer(Modifier.weight(1f))
        Icon(
            if (method == AppLock.Method.Biometric) Icons.Outlined.Fingerprint else Icons.Outlined.Lock, null,
            tint = Palette.accent, modifier = Modifier.size(72.dp),
        )
        Text("myTunes is locked", style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold)
        Text(
            when (method) {
                AppLock.Method.Biometric -> "Unlock with your fingerprint, face or screen lock to carry on where you left off."
                AppLock.Method.ScreenLock -> "Unlock with this phone's screen lock to carry on where you left off."
                AppLock.Method.Unavailable -> "This phone can no longer verify who you are, so myTunes needs your password to sign in again."
            },
            color = Palette.secondaryText, textAlign = TextAlign.Center,
        )
        message?.let { Text(it, color = Palette.accent, textAlign = TextAlign.Center, style = MaterialTheme.typography.bodySmall) }
        Spacer(Modifier.weight(1f))
        if (method != AppLock.Method.Unavailable) {
            Button(
                onClick = ::unlock, modifier = Modifier.fillMaxWidth().height(52.dp),
                colors = ButtonDefaults.buttonColors(containerColor = Palette.accent),
            ) { Text("Unlock", fontWeight = FontWeight.SemiBold) }
        }
        TextButton(onClick = onUsePassword) { Text("Use Password Instead", color = Palette.secondaryText) }
    }
}
