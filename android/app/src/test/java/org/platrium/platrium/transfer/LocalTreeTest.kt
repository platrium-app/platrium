package org.platrium.platrium.transfer

import org.junit.Assert.assertEquals
import org.junit.Test
import org.platrium.platrium.core.transfer.LocalNode
import org.platrium.platrium.core.transfer.LocalTree
import org.platrium.platrium.core.transfer.UploadJob

private fun node(name: String, vararg children: LocalNode, size: Long = 0, folder: Boolean = children.isNotEmpty()) = object : LocalNode {
    override val name = name
    override val isFolder = folder
    override val size = size
    override val token = "token-$name"
    override fun children() = children.toList()
}

class LocalTreeTest {
    @Test
    fun walksFoldersIncludingEmptyOnes() {
        val tree = LocalTree.of(listOf(node("Photos", node("a.jpg", size = 3), node("Empty", folder = true)), node("b.txt", size = 4)))
        assertEquals(listOf("Photos", "Photos/Empty"), tree.folders)
        assertEquals(listOf("Photos/a.jpg", "b.txt"), tree.files.map { it.path })
        assertEquals(7, tree.bytes)
    }

    @Test
    fun twoFilesWithOneNameGetDifferentPaths() {
        val tree = LocalTree.of(listOf(node("a.jpg"), node("a.jpg"), node("x/y")))
        assertEquals(listOf("a.jpg", "a 2.jpg", "x_y"), tree.files.map { it.path })
    }

    @Test
    fun tryingAgainUsesTheFoldersThatWereMade() {
        fun file(path: String) = LocalTree.File(path, path, 1)
        val tree = LocalTree(listOf(file("P/a"), file("P/Q/b"), file("c"), file("d")), listOf("P", "P/Q"))
        val left = tree.leftover(setOf("P/Q", "P/Q/b", "c"), mapOf("P" to "id-p"), "root")
        assertEquals(
            listOf(
                UploadJob("id-p", LocalTree(listOf(LocalTree.File("Q/b", "P/Q/b", 1)), listOf("Q"))),
                UploadJob("root", LocalTree(listOf(file("c")))),
            ),
            left,
        )
    }
}
