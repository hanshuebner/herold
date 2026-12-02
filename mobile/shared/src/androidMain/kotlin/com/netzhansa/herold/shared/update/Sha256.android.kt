package com.netzhansa.herold.shared.update

import java.security.MessageDigest

actual fun newSha256(): StreamingDigest = object : StreamingDigest {
    private val digest = MessageDigest.getInstance("SHA-256")

    override fun update(bytes: ByteArray, offset: Int, length: Int) = digest.update(bytes, offset, length)

    override fun finish(): ByteArray = digest.digest()
}
