package dev.notdone.mytunes.ui

import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.R
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.ApiException
import kotlinx.coroutines.launch

@Composable
fun LoginScreen() {
    val app = LocalContext.current.applicationContext as MyTunesApp
    val scope = rememberCoroutineScope()
    var server by rememberSaveable { mutableStateOf("") }
    var username by rememberSaveable { mutableStateOf("") }
    var password by rememberSaveable { mutableStateOf("") }
    var busy by rememberSaveable { mutableStateOf(false) }
    var error by rememberSaveable { mutableStateOf<String?>(null) }

    LaunchedEffect(Unit) { if (server.isEmpty()) server = app.sessions.lastServer().orEmpty() }

    val context = LocalContext.current
    fun signIn() {
        val url = Api.normalizeServer(server) ?: return
        busy = true; error = null
        scope.launch {
            try {
                app.signedIn(Api.login(app.http, url, username.trim(), password))
            } catch (e: Exception) {
                error = if (e is ApiException && e.code == "transport" && LocalNetwork.needsAsking(context)) {
                    "Can't reach $url. If your server is on your home network, allow myTunes to " +
                        "connect to devices on your local network in Settings, then try again."
                } else {
                    e.message ?: "Couldn't sign in."
                }
            } finally {
                busy = false
            }
        }
    }
    val signInAfterAsking = rememberLocalNetworkGate(::signIn)

    fun submit() {
        if (Api.normalizeServer(server) == null) { error = "Enter your server's address, like 192.168.1.20:8080."; return }
        if (username.isBlank() || password.isEmpty()) { error = "Enter your username and password."; return }
        signInAfterAsking()
    }

    Column(
        Modifier.fillMaxSize().systemBarsPadding().imePadding().verticalScroll(rememberScrollState()).padding(24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        Spacer(Modifier.height(32.dp))
        Image(
            painterResource(R.drawable.app_icon), null,
            modifier = Modifier.size(96.dp).clip(RoundedCornerShape(22.dp)),
        )
        Text("myTunes", style = MaterialTheme.typography.headlineLarge, fontWeight = FontWeight.Bold, modifier = Modifier.padding(top = 16.dp))
        Text(
            "Sign in to your myTunes server.",
            color = Palette.secondaryText, textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 6.dp, bottom = 28.dp),
        )
        Column(Modifier.widthIn(max = 420.dp).fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            OutlinedTextField(
                server, { server = it }, label = { Text("Server") },
                placeholder = { Text("myserver.local:8080") },
                singleLine = true, modifier = Modifier.fillMaxWidth(),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Next, autoCorrectEnabled = false),
            )
            OutlinedTextField(
                username, { username = it }, label = { Text("Username") },
                singleLine = true, modifier = Modifier.fillMaxWidth(),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Next, autoCorrectEnabled = false),
            )
            OutlinedTextField(
                password, { password = it }, label = { Text("Password") },
                singleLine = true, modifier = Modifier.fillMaxWidth(),
                visualTransformation = PasswordVisualTransformation(),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Go),
                keyboardActions = KeyboardActions(onGo = { if (!busy) submit() }),
            )
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
            Button(onClick = ::submit, enabled = !busy, modifier = Modifier.fillMaxWidth().height(52.dp)) {
                if (busy) CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp, color = Palette.primaryText)
                else Text("Sign in")
            }
            Text(
                "No server yet? myTunes is free and open source. See github.com/arlintdev/mytunes to set one up.",
                color = Palette.tertiaryText, style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.Center,
                modifier = Modifier.fillMaxWidth().padding(top = 12.dp),
            )
        }
    }
}
