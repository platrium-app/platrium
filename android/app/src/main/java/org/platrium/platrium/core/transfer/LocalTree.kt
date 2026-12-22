package org.platrium.platrium.core.transfer

import org.platrium.platrium.data.files.Names

/** A file or folder on this device, picked for an upload. */
interface LocalNode {
    val name: String
    val isFolder: Boolean
    val size: Long

    /** What the file is opened by when its turn comes. */
    val token: String
    fun children(): List<LocalNode>
}

/** Files and folders picked on this device, as the SDK wants them for an upload. */
data class LocalTree(val files: List<File> = emptyList(), val folders: List<String> = emptyList()) {
    /** [path] is where it goes, relative to the folder uploaded into: "Photos/Trip/a.jpg". */
    data class File(val path: String, val token: String, val size: Long)

    val isEmpty: Boolean get() = files.isEmpty() && folders.isEmpty()
    val bytes: Long get() = files.sumOf { it.size }

    /**
     * What an upload of this tree left behind: the items at the [failed] paths, each in the
     * folder it belongs in. [created] has the ids of the folders the upload did make, by
     * path, so trying again doesn't make them twice.
     */
    fun leftover(failed: Set<String>, created: Map<String, String>, parentId: String): List<UploadJob> {
        val jobs = linkedMapOf<String, LocalTree>()
        fun place(path: String, add: LocalTree.(String) -> LocalTree) {
            val parts = path.split('/')
            val depth = (parts.size - 1 downTo 1).firstOrNull { created.containsKey(parts.take(it).joinToString("/")) } ?: 0
            val target = if (depth == 0) parentId else created.getValue(parts.take(depth).joinToString("/"))
            jobs[target] = jobs.getOrElse(target) { LocalTree() }.add(parts.drop(depth).joinToString("/"))
        }
        folders.filter { it in failed }.forEach { path -> place(path) { copy(folders = folders + it) } }
        files.filter { it.path in failed }.forEach { file -> place(file.path) { copy(files = files + file.copy(path = it)) } }
        return jobs.map { (id, tree) -> UploadJob(id, tree) }
    }

    companion object {
        /** Walks the folders among [nodes]. This reads the disk, so call it off the main thread. */
        fun of(nodes: List<LocalNode>): LocalTree {
            val files = mutableListOf<File>()
            val folders = mutableListOf<String>()
            fun add(siblings: List<LocalNode>, prefix: String) {
                // Two picked items can have the same name; inside the upload a path must be unique.
                val taken = mutableSetOf<String>()
                for (node in siblings) {
                    val name = Names.unique(node.name.replace('/', '_'), taken)
                    taken += name
                    if (node.isFolder) {
                        folders += prefix + name
                        add(node.children(), "$prefix$name/")
                    } else {
                        files += File(prefix + name, node.token, node.size)
                    }
                }
            }
            add(nodes, "")
            return LocalTree(files, folders)
        }
    }
}

/** A tree and the folder it goes into. */
data class UploadJob(val parentId: String, val tree: LocalTree)
