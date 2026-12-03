package dev.notdone.mytunes.ui

import android.app.Activity
import android.content.pm.ActivityInfo
import android.provider.Settings
import android.view.OrientationEventListener
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.MusicNote
import androidx.compose.material.icons.rounded.FastForward
import androidx.compose.material.icons.rounded.FastRewind
import androidx.compose.material.icons.rounded.FullscreenExit
import androidx.compose.material.icons.rounded.Pause
import androidx.compose.material.icons.rounded.PlayArrow
import androidx.compose.material.icons.rounded.SkipNext
import androidx.compose.material.icons.rounded.SkipPrevious
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.PointerInputScope
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import dev.notdone.mytunes.MyTunesApp
import kotlinx.coroutines.delay

/** How far a double tap on either side of a full-screen video jumps. */
private const val SKIP_MS = 10_000L

/** How long the full-screen controls stay up without a touch. */
private const val CONTROLS_MS = 3_000L

/**
 * The music video on its own, black and edge to edge, with the system bars
 * hidden until a swipe brings them back. Controls show on entry and on a
 * tap, and fade after a few seconds; a double tap on the left or right third
 * skips back or forward ten seconds; pinching out fills the screen with the
 * picture (cropping it), pinching in fits it again.
 *
 * It takes the player's surface while it is up: Now Playing, with its own
 * small view of the video, is not composed meanwhile, so only one view is
 * ever bound to the player.
 */
@Composable
fun FullScreenVideo(onClose: () -> Unit) {
    val player = LocalPlayer.current
    val app = LocalContext.current.applicationContext as MyTunesApp
    val current by player.current.collectAsState()
    val playing by player.isPlaying.collectAsState()
    val now = current ?: return

    BackHandler(onBack = onClose)
    Immersive()

    var zoomed by remember { mutableStateOf(false) }
    var controls by remember { mutableStateOf(true) }
    // Bumped by every touch, so the controls stay while someone is using them.
    var touches by remember { mutableIntStateOf(0) }
    var position by remember { mutableLongStateOf(0L) }
    var scrubbing by remember { mutableStateOf(false) }
    var scrub by remember { mutableFloatStateOf(0f) }
    var skip by remember { mutableStateOf<Skip?>(null) }

    LaunchedEffect(Unit) {
        while (true) {
            if (!scrubbing) position = player.positionMs
            delay(250)
        }
    }
    LaunchedEffect(controls, touches, scrubbing) {
        if (controls && !scrubbing) {
            delay(CONTROLS_MS)
            controls = false
        }
    }
    LaunchedEffect(skip) {
        if (skip != null) {
            delay(700)
            skip = null
        }
    }
    val duration = now.durationMs.coerceAtLeast(1)
    fun touched() { touches++ }
    fun skipBy(forward: Boolean) {
        val to = (player.positionMs + if (forward) SKIP_MS else -SKIP_MS).coerceIn(0, duration)
        player.seekTo(to)
        position = to
        // Repeated double taps on the same side add up, as the label shows.
        val last = skip
        skip = Skip(forward, if (last != null && last.forward == forward) last.seconds + 10 else 10)
        touched()
    }

    Box(Modifier.fillMaxSize().background(Color.Black)) {
        PlayerSurface(player.videoPlayer, zoomed, Modifier.fillMaxSize())
        Box(
            Modifier.fillMaxSize()
                // Keyed on the length, which a skip forward stops at: the next song's may differ.
                .pointerInput(duration) {
                    detectTapGestures(
                        onTap = { controls = !controls; touched() },
                        onDoubleTap = { at ->
                            when {
                                at.x < size.width / 3f -> skipBy(forward = false)
                                at.x > size.width * 2f / 3f -> skipBy(forward = true)
                                else -> { controls = !controls; touched() }
                            }
                        },
                    )
                }
                .pointerInput(Unit) { detectPinch { out -> zoomed = out } },
        )

        val shown = skip
        AnimatedVisibility(shown != null && !shown.forward, Modifier.align(Alignment.CenterStart), enter = fadeIn(), exit = fadeOut()) {
            SkipBadge(forward = false, seconds = shown?.seconds ?: 10)
        }
        AnimatedVisibility(shown != null && shown.forward, Modifier.align(Alignment.CenterEnd), enter = fadeIn(), exit = fadeOut()) {
            SkipBadge(forward = true, seconds = shown?.seconds ?: 10)
        }

        AnimatedVisibility(controls, Modifier.fillMaxSize(), enter = fadeIn(), exit = fadeOut()) {
            Box(
                Modifier.fillMaxSize().background(
                    Brush.verticalGradient(
                        0f to Color.Black.copy(alpha = 0.65f), 0.3f to Color.Black.copy(alpha = 0.15f),
                        0.7f to Color.Black.copy(alpha = 0.15f), 1f to Color.Black.copy(alpha = 0.65f),
                    ),
                ),
            ) {
                Column(
                    Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing).padding(horizontal = 12.dp, vertical = 8.dp),
                ) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        IconButton(onClick = onClose) {
                            Icon(Icons.Rounded.FullscreenExit, "Exit full screen", tint = Color.White, modifier = Modifier.size(30.dp))
                        }
                        Column(Modifier.weight(1f).padding(horizontal = 8.dp)) {
                            Text(
                                now.title, color = Color.White, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                            Text(
                                now.artist, color = Color.White.copy(alpha = 0.75f), style = MaterialTheme.typography.bodyMedium,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        }
                        // The same switch as Now Playing's: the song carries on
                        // as audio, and full screen closes with the video.
                        TextButton(
                            onClick = { app.videos.setVideoOn(false) },
                            modifier = Modifier.semantics { contentDescription = "Audio Only" },
                        ) {
                            Icon(Icons.Outlined.MusicNote, null, tint = Color.White, modifier = Modifier.size(20.dp))
                            Text("Audio Only", color = Color.White, modifier = Modifier.padding(start = 6.dp))
                        }
                    }
                    Row(
                        Modifier.weight(1f).fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(36.dp, Alignment.CenterHorizontally),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        IconButton(onClick = { player.previous(); touched() }, modifier = Modifier.size(60.dp)) {
                            Icon(Icons.Rounded.SkipPrevious, "Previous", tint = Color.White, modifier = Modifier.size(40.dp))
                        }
                        Box(
                            Modifier.size(76.dp).clip(CircleShape).background(Color.White.copy(alpha = 0.18f))
                                .clickable { player.toggle(); touched() },
                            contentAlignment = Alignment.Center,
                        ) {
                            Icon(
                                if (playing) Icons.Rounded.Pause else Icons.Rounded.PlayArrow, if (playing) "Pause" else "Play",
                                tint = Color.White, modifier = Modifier.size(48.dp),
                            )
                        }
                        IconButton(onClick = { player.next(); touched() }, modifier = Modifier.size(60.dp)) {
                            Icon(Icons.Rounded.SkipNext, "Next", tint = Color.White, modifier = Modifier.size(40.dp))
                        }
                    }
                    val at = if (scrubbing) (scrub * duration).toLong() else position
                    Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                        Text(formatDuration((at / 1000).toInt()), color = Color.White, style = MaterialTheme.typography.labelMedium)
                        Slider(
                            value = if (scrubbing) scrub else (position.toFloat() / duration).coerceIn(0f, 1f),
                            onValueChange = { scrubbing = true; scrub = it },
                            onValueChangeFinished = {
                                val to = (scrub * duration).toLong()
                                player.seekTo(to); position = to; scrubbing = false; touched()
                            },
                            colors = SliderDefaults.colors(
                                thumbColor = Color.White, activeTrackColor = Color.White, inactiveTrackColor = Color.White.copy(alpha = 0.3f),
                            ),
                            modifier = Modifier.weight(1f).padding(horizontal = 12.dp).semantics { contentDescription = "Position" },
                        )
                        Text("-" + formatDuration(((duration - at) / 1000).toInt()), color = Color.White, style = MaterialTheme.typography.labelMedium)
                    }
                }
            }
        }
    }
}

private data class Skip(val forward: Boolean, val seconds: Int)

/** The half-moon that answers a double tap, on the side that was tapped. */
@Composable
private fun SkipBadge(forward: Boolean, seconds: Int) {
    val shape = if (forward) RoundedCornerShape(topStartPercent = 50, bottomStartPercent = 50)
    else RoundedCornerShape(topEndPercent = 50, bottomEndPercent = 50)
    Box(
        Modifier.fillMaxHeight().width(160.dp).clip(shape).background(Color.White.copy(alpha = 0.14f)),
        contentAlignment = Alignment.Center,
    ) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            Icon(if (forward) Icons.Rounded.FastForward else Icons.Rounded.FastRewind, null, tint = Color.White, modifier = Modifier.size(36.dp))
            Text("$seconds s", color = Color.White, style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
        }
    }
}

/**
 * Calls [onPinch] once per two-finger gesture that clearly spreads (true) or
 * pinches (false). The touches are consumed, so a pinch is never also a tap.
 */
private suspend fun PointerInputScope.detectPinch(onPinch: (out: Boolean) -> Unit) {
    awaitEachGesture {
        awaitFirstDown(requireUnconsumed = false)
        var scale = 1f
        var decided = false
        do {
            val event = awaitPointerEvent()
            if (event.changes.count { it.pressed } >= 2) {
                scale *= event.calculateZoom()
                event.changes.forEach { it.consume() }
                if (!decided && (scale > 1.15f || scale < 0.87f)) {
                    decided = true
                    onPinch(scale > 1f)
                }
            }
        } while (event.changes.any { it.pressed })
    }
}

/** Hides the status and navigation bars while composed; a swipe from an edge shows them for a moment. */
@Composable
private fun Immersive() {
    val view = LocalView.current
    val activity = LocalContext.current.findActivity()
    DisposableEffect(activity, view) {
        val window = activity?.window
        val bars = window?.let { WindowCompat.getInsetsController(it, it.decorView) }
        bars?.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        bars?.hide(WindowInsetsCompat.Type.systemBars())
        // Nobody touches the screen while watching: it must not dim and lock.
        view.keepScreenOn = true
        onDispose {
            bars?.show(WindowInsetsCompat.Type.systemBars())
            view.keepScreenOn = false
        }
    }
}

private fun android.content.Context.findActivity(): Activity? {
    var c: android.content.Context? = this
    while (c is android.content.ContextWrapper) {
        if (c is Activity) return c
        c = c.baseContext
    }
    return null
}

/**
 * Which way the screen faces while a video is full screen, and after.
 *
 * Opening full screen from the button turns a wide video sideways
 * ([landscape]), whichever way the phone is held. That stays until the
 * phone has been turned sideways and then upright again: then the screen
 * goes upright and [onTurnedUpright] closes full screen.
 *
 * Closing it by hand goes back to portrait ([portraitUntilUpright]) even if
 * the phone is still sideways, and holds there until the phone is upright,
 * so the screen does not swing straight back to landscape (and full screen).
 * With auto-rotate off the hold ends as soon as the screen is upright: the
 * system keeps the last rotation an app asked for as the locked one, so
 * simply letting go would leave the screen sideways.
 */
class VideoOrientation(private val activity: Activity, private val onTurnedUpright: () -> Unit) {
    private enum class Hold { None, Landscape, PortraitUntilUpright, PortraitUntilShown }

    private var hold = Hold.None
    /** The activity's own request, put back when the hold ends. */
    private var saved: Int? = null
    private var sawSideways = false

    /** Whether the button has turned the screen sideways and it has not been let go. */
    val forcingLandscape: Boolean get() = hold == Hold.Landscape

    private val sensor = object : OrientationEventListener(activity) {
        override fun onOrientationChanged(degrees: Int) {
            if (degrees == ORIENTATION_UNKNOWN) return // flat on a table: says nothing
            val upright = degrees <= 30 || degrees >= 330
            val sideways = degrees in 60..120 || degrees in 240..300
            when (hold) {
                Hold.Landscape -> when {
                    sideways -> sawSideways = true
                    upright && sawSideways -> { portraitUntilUpright(); onTurnedUpright() }
                }
                Hold.PortraitUntilUpright -> if (upright) release()
                else -> {}
            }
        }
    }

    fun landscape() {
        sawSideways = false
        set(Hold.Landscape, ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
    }

    fun portraitUntilUpright() {
        val autoRotate = Settings.System.getInt(activity.contentResolver, Settings.System.ACCELEROMETER_ROTATION, 0) == 1
        val until = if (autoRotate && sensor.canDetectOrientation()) Hold.PortraitUntilUpright else Hold.PortraitUntilShown
        // Already upright (a tall video never turned it): nothing to wait for.
        val upright = activity.resources.configuration.orientation != android.content.res.Configuration.ORIENTATION_LANDSCAPE
        if (until == Hold.PortraitUntilShown && upright) {
            release()
            return
        }
        set(until, ActivityInfo.SCREEN_ORIENTATION_PORTRAIT)
    }

    /** Full screen closed without anyone asking (the video stopped): upright again if the button turned it. */
    fun videoStopped() {
        if (hold == Hold.Landscape) portraitUntilUpright()
    }

    /** Told of every turn of the screen, so a portrait hold with auto-rotate off can end. */
    fun shown(landscape: Boolean) {
        if (!landscape && hold == Hold.PortraitUntilShown) release()
    }

    private fun set(to: Hold, orientation: Int) {
        if (saved == null) saved = activity.requestedOrientation
        hold = to
        activity.requestedOrientation = orientation
        if (to == Hold.Landscape || to == Hold.PortraitUntilUpright) sensor.enable() else sensor.disable()
    }

    /** Back to the activity's own orientation: the phone follows the sensor again. */
    fun release() {
        sensor.disable()
        hold = Hold.None
        saved?.let { activity.requestedOrientation = it }
        saved = null
    }
}

/** The activity a composable lives in, for its window and orientation. */
@Composable
fun currentActivity(): Activity? = LocalContext.current.findActivity()
