package dev.notdone.mytunes.data

import android.content.Context
import android.util.Log
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.Phase
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withContext
import kotlinx.serialization.builtins.ListSerializer
import okhttp3.Request
import java.io.File
import java.io.IOException

/**
 * "Keep favourites offline", as on the iPhone: one switch in Settings, after
 * which favouriting a song means keep a copy on this phone. Unfavouriting gives
 * the space back, and turning the switch off (or signing out) deletes it all.
 *
 * Copies live in the app's private files, named by track id, and the playback
 * service plays a copy instead of the network whenever one exists. Downloads
 * run in WorkManager, so they carry on after the app is closed.
 */
class OfflineStore(private val context: Context) {
    private val prefs = context.getSharedPreferences("offline", Context.MODE_PRIVATE)
    private val dir = File(context.filesDir, "offline").apply { mkdirs() }
    private val favoritesFile = File(dir, "favorites.json")

    private val _enabled = MutableStateFlow(prefs.getBoolean(KEY, false))
    val enabled: StateFlow<Boolean> = _enabled

    private val _stored = MutableStateFlow(scan())
    /** Track ids with a complete copy on this phone. */
    val stored: StateFlow<Set<Long>> = _stored

    private val _remaining = MutableStateFlow(0)
    /** Songs still to download in the current pass. */
    val remaining: StateFlow<Int> = _remaining

    private val _lastError = MutableStateFlow<String?>(null)
    val lastError: StateFlow<String?> = _lastError

    private fun scan(): Set<Long> =
        dir.listFiles().orEmpty().filter { it.name.startsWith("t") && !it.name.endsWith(".part") }
            .mapNotNull { it.name.removePrefix("t").substringBefore('.').toLongOrNull() }.toSet()

    /** The copy of a track to play, if there is one. */
    fun fileFor(trackId: Long): File? {
        if (trackId !in _stored.value) return null
        return dir.listFiles { f -> f.name.startsWith("t$trackId.") && !f.name.endsWith(".part") }?.firstOrNull()
    }

    val bytesUsed: Long get() = dir.listFiles().orEmpty().sumOf { it.length() }

    fun setEnabled(on: Boolean) {
        prefs.edit().putBoolean(KEY, on).apply()
        _enabled.value = on
        if (on) requestSync() else clear()
    }

    /** Brings the copies in line with the favourites, in the background. */
    fun requestSync() {
        if (!_enabled.value) return
        val work = OneTimeWorkRequestBuilder<OfflineSyncWorker>()
            .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
            .build()
        // Appended, so a favourite added mid-download is picked up by the next
        // pass instead of cancelling the file in flight.
        WorkManager.getInstance(context).enqueueUniqueWork(WORK, ExistingWorkPolicy.APPEND_OR_REPLACE, work)
    }

    /** Deletes every copy. The switch keeps its setting. */
    fun clear() {
        WorkManager.getInstance(context).cancelUniqueWork(WORK)
        dir.listFiles().orEmpty().forEach { it.delete() }
        _stored.value = emptySet()
        _remaining.value = 0
        _lastError.value = null
    }

    /** The favourites as last seen, so the list still opens with no network. */
    fun cachedFavorites(): List<Track>? = runCatching {
        json.decodeFromString(ListSerializer(Track.serializer()), favoritesFile.readText())
    }.getOrNull()

    internal suspend fun sync(api: Api, http: okhttp3.OkHttpClient) = withContext(Dispatchers.IO) {
        if (!_enabled.value) return@withContext
        val favorites = api.favorites()
        favoritesFile.writeText(json.encodeToString(ListSerializer(Track.serializer()), favorites))

        // Unfavourited, or gone from the library: give the space back.
        val wanted = favorites.map { it.id }.toSet()
        dir.listFiles().orEmpty().forEach { f ->
            val id = f.name.removePrefix("t").substringBefore('.').toLongOrNull() ?: return@forEach
            if (id !in wanted) f.delete()
        }
        _stored.value = scan()

        val missing = favorites.filter { it.id !in _stored.value }
        _remaining.value = missing.size
        _lastError.value = null
        for (track in missing) {
            if (!_enabled.value) break
            try {
                download(api, http, track)
                _stored.value = _stored.value + track.id
            } catch (e: IOException) {
                _lastError.value = if (dir.usableSpace < 50L * 1024 * 1024) {
                    "There is not enough free space on this phone to keep every favourite offline."
                } else {
                    "Couldn't download “${track.title}”: ${e.message}"
                }
                Log.w("myTunes", "Offline download of ${track.id} failed", e)
            } catch (e: ApiException) {
                _lastError.value = "Couldn't download “${track.title}”: ${e.message}"
            }
            _remaining.value = (_remaining.value - 1).coerceAtLeast(0)
        }
    }

    private suspend fun download(api: Api, http: okhttp3.OkHttpClient, track: Track) {
        val ext = (track.format ?: "audio").lowercase().filter { it.isLetterOrDigit() }.ifEmpty { "audio" }
        val part = File(dir, "t${track.id}.$ext.part")
        val request = Request.Builder().url(api.downloadUrl(track)).build()
        http.newCall(request).execute().use { response ->
            if (!response.isSuccessful) throw IOException("the server answered ${response.code}")
            part.outputStream().use { out -> response.body.byteStream().copyTo(out) }
        }
        // Renamed only once complete, so a half-written file is never played.
        if (!part.renameTo(File(dir, "t${track.id}.$ext"))) throw IOException("couldn't save the file")
    }

    private companion object {
        const val KEY = "enabled"
        const val WORK = "offline-sync"
    }
}

class OfflineSyncWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    override suspend fun doWork(): Result {
        val app = applicationContext as MyTunesApp
        // A cold start reads the stored session first.
        val phase = app.phase.first { it !is Phase.Launching }
        val api = (phase as? Phase.SignedIn)?.api ?: return Result.success()
        return try {
            app.offline.sync(api, app.http)
            Result.success()
        } catch (e: ApiException) {
            if (e.status == 0) Result.retry() else Result.success()
        }
    }
}
