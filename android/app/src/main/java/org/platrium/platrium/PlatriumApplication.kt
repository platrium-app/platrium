package org.platrium.platrium

import android.app.Application
import android.os.Build
import com.apollographql.cache.normalized.sql.SqlNormalizedCacheFactory
import java.io.File
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.distinctUntilChanged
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
            // It doesn't say whose files it holds, and it is only a cache.
            previews.prune(0)
        },
    )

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

    /** Tells the open lists, and other apps' file pickers, what changes on the server. Runs while the app is on screen. */
    suspend fun followServer() {
        accounts.session.collectLatest { session -> session?.live?.run { changes.heard(session.account.id, it) } }
    }

    /** The database with the lists an account last saw. */
    private fun savedLists(accountId: String) = "lists-$accountId.db"

    private companion object {
        const val DRAFT_AGE_MILLIS = 24L * 60 * 60 * 1000
        const val PREVIEW_AGE_MILLIS = 7L * 24 * 60 * 60 * 1000
    }
}
