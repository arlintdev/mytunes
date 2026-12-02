package dev.notdone.mytunes

import android.os.Bundle
import androidx.fragment.app.FragmentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.animation.Crossfade
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Surface
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import dev.notdone.mytunes.playback.PlayerConnection
import dev.notdone.mytunes.ui.LockScreen
import dev.notdone.mytunes.ui.LoginScreen
import androidx.lifecycle.lifecycleScope
import kotlinx.coroutines.launch
import dev.notdone.mytunes.ui.MainScreen
import dev.notdone.mytunes.ui.MyTunesTheme
import dev.notdone.mytunes.ui.Palette

class MainActivity : FragmentActivity() {
    private lateinit var player: PlayerConnection

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge(
            statusBarStyle = SystemBarStyle.dark(android.graphics.Color.TRANSPARENT),
            navigationBarStyle = SystemBarStyle.dark(android.graphics.Color.TRANSPARENT),
        )
        super.onCreate(savedInstanceState)
        val app = application as MyTunesApp
        player = PlayerConnection(this)
        // A fresh launch (not a rotation) asks to unlock, when the lock is on.
        if (savedInstanceState == null) app.lock.lockOnLaunch()
        setContent {
            MyTunesTheme {
                val phase by app.phase.collectAsState()
                val locked by app.lock.locked.collectAsState()
                Surface(Modifier.fillMaxSize(), color = Palette.background, contentColor = Palette.primaryText) {
                    Crossfade(phase::class, label = "phase") { kind ->
                        when (kind) {
                            Phase.SignedIn::class -> (phase as? Phase.SignedIn)?.let {
                                if (locked) {
                                    LockScreen(app.lock, onUsePassword = {
                                        player.stop()
                                        lifecycleScope.launch { app.signOut() }
                                    })
                                } else {
                                    MainScreen(it.api, player)
                                }
                            }
                            Phase.SignedOut::class -> LoginScreen()
                            else -> Box(Modifier.fillMaxSize())
                        }
                    }
                }
            }
        }
    }

    override fun onStart() {
        super.onStart()
        (application as MyTunesApp).lock.cameBack()
    }

    override fun onStop() {
        super.onStop()
        (application as MyTunesApp).lock.leftApp()
    }

    override fun onDestroy() {
        player.release()
        super.onDestroy()
    }
}
