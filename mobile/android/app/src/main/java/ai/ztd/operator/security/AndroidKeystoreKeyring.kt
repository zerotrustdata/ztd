// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.security

import android.content.Context
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import ztdmobile.KeyringBridge
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.nio.ByteBuffer
import java.nio.charset.StandardCharsets
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.security.KeyStore
import java.security.ProviderException
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Hardware-backed Android Keystore implementation of ztdmobile.KeyringBridge.
 *
 * Wraps the 32-byte ZTD master encryption key with an AndroidKeyStore AES-256-GCM
 * key (StrongBox preferred with TEE fallback) and stores only the versioned
 * ciphertext + IV in app-private storage. Never writes the plaintext master key
 * to disk (INV-STOR-ENC-01, INV-OP-STOR-02).
 */
class AndroidKeystoreKeyring(context: Context) : KeyringBridge {
    private val keystoreDir = File(context.filesDir, "keystore")
    private val sealedKeyFile = File(keystoreDir, "master_key.enc")
    private val lock = Any()

    override fun retrieveMasterKey(): ByteArray? = synchronized(lock) {
        if (!sealedKeyFile.exists()) {
            // Returning null signals KeyringBridge adapter -> constants.ErrKeyStoreKeyNotFound.
            return null
        }
        val blob = sealedKeyFile.readBytes()
        if (blob.size < HEADER_SIZE + GCM_TAG_BYTES) {
            throw IOException("sealed master key blob is truncated")
        }
        val buf = ByteBuffer.wrap(blob)
        val version = buf.get().toInt() and 0xFF
        if (version != BLOB_VERSION) {
            throw IOException("unsupported sealed master key version: $version")
        }
        val ivLen = buf.get().toInt() and 0xFF
        if (ivLen != GCM_IV_BYTES || blob.size < 2 + ivLen + GCM_TAG_BYTES) {
            throw IOException("malformed sealed master key IV")
        }
        val iv = ByteArray(ivLen)
        buf.get(iv)
        val ciphertext = ByteArray(buf.remaining())
        buf.get(ciphertext)

        val secretKey = loadWrappingKey()
            ?: throw IOException("Android Keystore wrapping key is missing while sealed master key exists")
        val cipher = Cipher.getInstance(CIPHER_TRANSFORMATION)
        cipher.init(Cipher.DECRYPT_MODE, secretKey, GCMParameterSpec(GCM_TAG_BITS, iv))
        cipher.updateAAD(AAD_BYTES)
        return cipher.doFinal(ciphertext)
    }

    override fun storeMasterKey(key: ByteArray?) = synchronized(lock) {
        require(key != null && key.isNotEmpty()) { "master key must not be empty" }
        if (!keystoreDir.exists() && !keystoreDir.mkdirs()) {
            throw IOException("failed to create keystore directory")
        }
        val secretKey = getOrCreateWrappingKey()
        val cipher = Cipher.getInstance(CIPHER_TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, secretKey)
        cipher.updateAAD(AAD_BYTES)
        val iv = cipher.iv
        require(iv.size == GCM_IV_BYTES) { "unexpected GCM IV length: ${iv.size}" }
        val ciphertext = cipher.doFinal(key)

        val out = ByteArrayOutputStream(2 + iv.size + ciphertext.size)
        out.write(BLOB_VERSION)
        out.write(iv.size)
        out.write(iv)
        out.write(ciphertext)

        val payload = out.toByteArray()
        val tmp = File.createTempFile("master_key.", ".tmp", keystoreDir)
        try {
            FileOutputStream(tmp).use { fos ->
                fos.write(payload)
                fos.fd.sync()
            }
            try {
                Files.move(
                    tmp.toPath(),
                    sealedKeyFile.toPath(),
                    StandardCopyOption.REPLACE_EXISTING,
                    StandardCopyOption.ATOMIC_MOVE
                )
            } catch (_: UnsupportedOperationException) {
                Files.move(tmp.toPath(), sealedKeyFile.toPath(), StandardCopyOption.REPLACE_EXISTING)
            }
            Unit
        } catch (e: Exception) {
            tmp.delete()
            throw e
        }
    }

    override fun deleteMasterKey() = synchronized(lock) {
        if (sealedKeyFile.exists() && !sealedKeyFile.delete()) {
            throw IOException("failed to delete sealed master key file")
        }
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        if (ks.containsAlias(KEY_ALIAS)) {
            ks.deleteEntry(KEY_ALIAS)
        }
    }

    override fun name(): String = "android-keystore"

    private fun loadWrappingKey(): SecretKey? {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        val entry = ks.getEntry(KEY_ALIAS, null) as? KeyStore.SecretKeyEntry
        return entry?.secretKey
    }

    private fun getOrCreateWrappingKey(): SecretKey {
        loadWrappingKey()?.let { return it }
        return generateWrappingKey(useStrongBox = Build.VERSION.SDK_INT >= Build.VERSION_CODES.P)
    }

    private fun generateWrappingKey(useStrongBox: Boolean): SecretKey {
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        val builder = KeyGenParameterSpec.Builder(
            KEY_ALIAS,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .setRandomizedEncryptionRequired(true)

        if (useStrongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            builder.setIsStrongBoxBacked(true)
        }

        return try {
            generator.init(builder.build())
            generator.generateKey()
        } catch (e: Exception) {
            val isStrongBoxUnavailable = useStrongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P &&
                (e is StrongBoxUnavailableException ||
                    (e is ProviderException && e.cause is StrongBoxUnavailableException))
            if (isStrongBoxUnavailable) {
                generateWrappingKey(useStrongBox = false)
            } else {
                throw e
            }
        }
    }

    companion object {
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val KEY_ALIAS = "ztd_operator_master_wrapping_key_v1"
        private const val CIPHER_TRANSFORMATION = "AES/GCM/NoPadding"
        private const val BLOB_VERSION = 1
        private const val GCM_IV_BYTES = 12
        private const val GCM_TAG_BYTES = 16
        private const val GCM_TAG_BITS = GCM_TAG_BYTES * 8
        private const val HEADER_SIZE = 2 + GCM_IV_BYTES
        private val AAD_BYTES = "ztd-android-keystore-v1\u0000master-key".toByteArray(StandardCharsets.UTF_8)
    }
}
