package dev.notdone.mytunes.data

import android.content.Context
import android.os.Build
import android.provider.Settings
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import java.util.UUID

/**
 * Who this device is to the user's other devices (docs/API.md §12).
 *
 * The id is generated once and kept with the app's data, not taken from the
 * hardware: a reinstall showing up as a new device is correct, because its
 * queue and position really are new.
 */
class DeviceIdentity(context: Context) {
    private val prefs = context.getSharedPreferences("device", Context.MODE_PRIVATE)

    val id: String = prefs.getString(KEY, null)?.takeIf { it.isNotEmpty() }
        ?: UUID.randomUUID().toString().also { prefs.edit().putString(KEY, it).apply() }

    /** The name the user gave the phone, as the other devices' pickers show it. */
    val name: String = runCatching { Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME) }
        .getOrNull()?.takeIf { it.isNotBlank() }
        ?: listOf(Build.MANUFACTURER.replaceFirstChar { it.uppercase() }, Build.MODEL)
            .distinct().joinToString(" ").trim().ifEmpty { "Android" }

    val kind: String = "android"

    private companion object { const val KEY = "playback_device_id" }
}

/** This device's own settings, read synchronously by the playback service. */
class Preferences(context: Context) {
    private val prefs = context.getSharedPreferences("settings", Context.MODE_PRIVATE)

    private val _volumeEqualization = MutableStateFlow(prefs.getBoolean(EQ, false))
    /** Off until turned on, as on the iPhone. */
    val volumeEqualization: StateFlow<Boolean> = _volumeEqualization

    fun setVolumeEqualization(on: Boolean) {
        prefs.edit().putBoolean(EQ, on).apply()
        _volumeEqualization.value = on
    }

    private val _musicVideos = MutableStateFlow(MusicVideos.entries.firstOrNull { it.name == prefs.getString(VIDEOS, null) } ?: MusicVideos.WifiOnly)
    /** When a song's music video may play in place of its audio. */
    val musicVideos: StateFlow<MusicVideos> = _musicVideos

    fun setMusicVideos(value: MusicVideos) {
        prefs.edit().putString(VIDEOS, value.name).apply()
        _musicVideos.value = value
    }

    private companion object {
        const val EQ = "volume_equalization"
        const val VIDEOS = "music_videos"
    }
}

/**
 * Settings › Music Videos. Wi-Fi only by default, as on the big streaming
 * services: a video is many times the data of its song.
 */
enum class MusicVideos(val label: String) {
    WifiOnly("Wi-Fi Only"),
    WifiAndCellular("Wi-Fi and Cellular"),
    Off("Off"),
}
