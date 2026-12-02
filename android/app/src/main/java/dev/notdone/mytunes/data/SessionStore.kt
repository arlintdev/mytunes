package dev.notdone.mytunes.data

import android.content.Context
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import kotlinx.coroutines.flow.first

private val Context.sessionData by preferencesDataStore(name = "session")

/** What survives a restart: the server, the token pair and who signed in. */
data class StoredSession(val serverUrl: String, val accessToken: String, val refreshToken: String, val username: String)

/**
 * Keeps the session in the app's private storage. Backups are off in the
 * manifest, so the refresh token never leaves the device.
 */
class SessionStore(private val context: Context) {
    private val server = stringPreferencesKey("server")
    private val access = stringPreferencesKey("access")
    private val refresh = stringPreferencesKey("refresh")
    private val user = stringPreferencesKey("user")

    suspend fun load(): StoredSession? {
        val p = context.sessionData.data.first()
        val s = p[server] ?: return null
        val r = p[refresh] ?: return null
        return StoredSession(s, p[access].orEmpty(), r, p[user].orEmpty())
    }

    /** The last server signed in to, kept after sign-out to prefill the form. */
    suspend fun lastServer(): String? = context.sessionData.data.first()[server]

    suspend fun save(session: StoredSession) {
        context.sessionData.edit {
            it[server] = session.serverUrl
            it[access] = session.accessToken
            it[refresh] = session.refreshToken
            it[user] = session.username
        }
    }

    suspend fun clearTokens() {
        context.sessionData.edit {
            it.remove(access)
            it.remove(refresh)
            it.remove(user)
        }
    }
}
