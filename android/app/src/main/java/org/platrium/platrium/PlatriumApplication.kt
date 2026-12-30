package org.platrium.platrium

import android.app.Application
import android.os.Build
import android.util.Log
import com.apollographql.cache.normalized.sql.SqlNormalizedCacheFactory
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import org.platrium.platrium.core.account.AccountRepository
import org.platrium.platrium.core.account.AccountStatus
import org.platrium.platrium.core.account.AccountStore
import org.platrium.platrium.core.account.AppDatabase
import org.platrium.platrium.core.auth.CustomTabAuthenticator
import org.platrium.platrium.core.auth.DeviceDescriptor
import org.platrium.platrium.core.auth.KeystoreTokenVault
import org.platrium.platrium.core.auth.SignInService
import org.platrium.platrium.core.network.ClientFactory
import org.platrium.platrium.core.push.PushService
import org.platrium.platrium.core.push.PushTargets
import org.platrium.platrium.core.transfer.KeptFiles
import org.platrium.platrium.core.transfer.LocalCopies
import org.platrium.platrium.core.transfer.PickedContent
import org.platrium.platrium.core.transfer.PreviewCache
import org.platrium.platrium.core.transfer.TransferManager
import org.platrium.platrium.core.transfer.TransferService
import org.platrium.platrium.core.transfer.UriAccess
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.documents.CreatedFileClients
import org.platrium.platrium.documents.CreatedFileUploads
import org.platrium.platrium.documents.CreatedFiles
import org.platrium.platrium.documents.PlatriumDocumentsProvider
import org.platrium.platrium.ui.common.ListPreferences

class PlatriumApplication : Application() {
    /** Built on first use: the system can ask the documents provider for files before [onCreate] has run. */
    val container: AppContainer by lazy { AppContainer(this) }

    override fun onCreate() {
        super.onCreate()
        container.start()
    }
}

/** The app's long-lived objects, built once per process. */
class AppContainer(private val app: Application) {
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)

    private val repository = AccountRepository(AppDatabase.open(app).accounts())
    private val vault = KeystoreTokenVault(app)

    val changes = FileChanges()
    val kept = KeptFiles(File(app.filesDir, "kept"))
    val previews = PreviewCache(File(app.cacheDir, "previews"))
    private val thumbnails = File(app.cacheDir, "thumbnails")
    val copies = LocalCopies(kept, previews)
    val uriAccess = UriAccess(app.contentResolver)
    val transfers = TransferManager(scope, onActive = { TransferService.start(app) }, onUploaded = changes::changed)
    val created = CreatedFiles(File(app.filesDir, "created"))
    val lists = ListPreferences(app)
    val authenticator = CustomTabAuthenticator(app)

    val device = DeviceDescriptor(
        name = Build.MODEL,
        appVersion = BuildConfig.VERSION_NAME,
    )

    val accounts = AccountStore(
        repository = repository,
        clients = ClientFactory(
            vault = vault,
            thumbnails = thumbnails,
            // The server turned the token down (revoked or expired): ask the user to sign in again.
            onUnauthorized = { accountId -> scope.launch { repository.setStatus(accountId, AccountStatus.NEEDS_REAUTH) } },
            onSdkCreated = transfers::attach,
            savedLists = { accountId -> SqlNormalizedCacheFactory(app, savedLists(accountId)) },
        ),
        signIn = SignInService(repository, vault, device),
        authenticator = authenticator,
        vault = vault,
        scope = scope,
        onRemoved = { accountId ->
            kept.removeAccount(accountId)
            created.removeAccount(accountId)
            app.deleteDatabase(savedLists(accountId))
            // They don't say whose files they hold, and they are only caches.
            previews.prune(0)
            PreviewCache(thumbnails).prune(0)
        },
    )

    private val pushTargets = PushTargets(vault)
    private val pushToken = MutableStateFlow<String?>(null)

    val createdUploads = CreatedFileUploads(created, transfers) { accountId ->
        accounts.sessionFor(accountId)?.let { CreatedFileClients(it.files, it.transfers) }
    }

    /** Housekeeping at launch. */
    fun start() {
        scope.launch {
            PickedContent.clearCopies(app)
            PlatriumDocumentsProvider.clearOldEdits(app)
            created.clearOldDrafts(DRAFT_AGE_MILLIS)
            kept.refresh()
            previews.prune(PREVIEW_AGE_MILLIS)
            PreviewCache(thumbnails).prune(THUMBNAIL_AGE_MILLIS)
        }
        PushService.start(app, ::pushTokenChanged)
        scope.launch {
            combine(pushToken.filterNotNull(), accounts.accounts, ::Pair)
                .collectLatest { (token, _) -> pushTargets.register(token, accounts.all()) }
        }
        // Tell the system's file picker.
        scope.launch { changes.accounts.collect { PlatriumDocumentsProvider.filesChanged(app) } }
        scope.launch {
            accounts.accounts.map { list -> list.map { it.id to it.status } }.distinctUntilChanged()
                .collect {
                    PlatriumDocumentsProvider.accountsChanged(app)
                    // At launch, and when an account signs in again.
                    createdUploads.resume()
                }
        }
    }

    fun pushTokenChanged(token: String) {
        pushToken.value = token
    }

    /** Something changed on the server for the account that is this device there. */
    suspend fun lookForChanges(deviceId: String) {
        val account = accounts.all().firstOrNull { (account, _) -> account.deviceId == deviceId }?.first ?: return
        try {
            accounts.sessionFor(account.id)?.live?.look { changes.heard(account.id, it) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            // It is noticed when the app opens.
            Log.w("AppContainer", "Could not look for changes", e)
        }
    }

    /** Tells the open lists, and other apps' file pickers, what changes on the server. Runs while the app is on screen. */
    suspend fun followServer() {
        accounts.session.collectLatest { session -> session?.live?.run { changes.heard(session.account.id, it) } }
    }

    /** The database with the lists an account last saw. */
    private fun savedLists(accountId: String) = "lists-$accountId.db"

    private companion object {
        const val DRAFT_AGE_MILLIS = 24L * 60 * 60 * 1000
        const val PREVIEW_AGE_MILLIS = 7L * 24 * 60 * 60 * 1000
        const val THUMBNAIL_AGE_MILLIS = 30L * 24 * 60 * 60 * 1000
    }
}
