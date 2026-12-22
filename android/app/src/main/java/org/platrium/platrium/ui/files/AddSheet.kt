package org.platrium.platrium.ui.files

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts.OpenDocumentTree
import androidx.activity.result.contract.ActivityResultContracts.OpenMultipleDocuments
import androidx.activity.result.contract.ActivityResultContracts.PickMultipleVisualMedia
import androidx.activity.result.contract.ActivityResultContracts.PickVisualMedia
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.AddPhotoAlternate
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.DriveFolderUpload
import androidx.compose.material.icons.outlined.UploadFile
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.core.transfer.PickedContent
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.navigation.LocalAppChrome

/** What can be added to a folder. Stays in the composition while closed, to receive what a picker returns. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AddSheet(session: AccountSession, folder: DriveItem, visible: Boolean, onDismiss: () -> Unit) {
    val container = rememberContainer()
    val app = LocalContext.current.applicationContext
    val chrome = LocalAppChrome.current
    var naming by rememberSaveable { mutableStateOf(false) }

    fun upload(uris: List<Uri>, isFolder: Boolean = false) {
        if (uris.isEmpty()) return
        chrome.askForNotifications()
        // Access has to be taken right away, while the picker's answer is being handled.
        val picked = PickedContent(app, container.uriAccess, uris, isFolder)
        container.scope.launch(Dispatchers.IO) {
            container.transfers.upload(session.transferContext, folder.id, picked.names(), picked)
        }
    }

    val pickFiles = rememberLauncherForActivityResult(OpenMultipleDocuments()) { upload(it) }
    val pickFolder = rememberLauncherForActivityResult(OpenDocumentTree()) { uri -> uri?.let { upload(listOf(it), isFolder = true) } }
    val pickPhotos = rememberLauncherForActivityResult(PickMultipleVisualMedia()) { upload(it) }

    if (visible) {
        ModalBottomSheet(onDismiss) {
            Column(Modifier.padding(bottom = 16.dp)) {
                SheetRow(stringResource(R.string.new_folder), Icons.Outlined.CreateNewFolder) { onDismiss(); naming = true }
                SheetRow(stringResource(R.string.upload_files), Icons.Outlined.UploadFile) { onDismiss(); pickFiles.launch(arrayOf("*/*")) }
                SheetRow(stringResource(R.string.upload_folder), Icons.Outlined.DriveFolderUpload) { onDismiss(); pickFolder.launch(null) }
                SheetRow(stringResource(R.string.upload_photos), Icons.Outlined.AddPhotoAlternate) {
                    onDismiss()
                    pickPhotos.launch(PickVisualMediaRequest(PickVisualMedia.ImageAndVideo))
                }
            }
        }
    }
    if (naming) {
        NameDialog(
            title = stringResource(R.string.new_folder), initial = "", confirmLabel = stringResource(R.string.create),
            onConfirm = { naming = false; chrome.createFolder(folder.id, it) }, onDismiss = { naming = false },
        )
    }
}
