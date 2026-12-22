package org.kith.shell

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import java.security.spec.ECGenParameterSpec

/**
 * The phone's device key, which the Go client signs with over JNI
 * (cmd/kith-gio/devicekey_android.go): P-256, for signing only, made in Android Keystore
 * and never leaving it; in StrongBox when the phone has one that signs as Go asks.
 */
object DeviceKey {
    private const val STORE = "AndroidKeyStore"

    /** The public key named [alias], as X.509 SubjectPublicKeyInfo DER; the key is made on first use. */
    @JvmStatic
    @Synchronized
    fun publicKey(alias: String): ByteArray {
        val keys = keystore()
        if (!keys.containsAlias(alias) && !make(alias, strongBox = true)) {
            make(alias, strongBox = false)
        }
        return keys.getCertificate(alias).publicKey.encoded
    }

    /**
     * [digest], hashed already, signed with the key named [alias]: an ASN.1 DER ECDSA
     * signature, as Go's crypto.Signer returns one.
     */
    @JvmStatic
    fun sign(alias: String, digest: ByteArray): ByteArray =
        Signature.getInstance("NONEwithECDSA").run {
            initSign(keystore().getKey(alias, null) as PrivateKey)
            update(digest)
            sign()
        }

    // make makes the key named alias. Go hands over a digest it hashed, so the key signs
    // with no digest of its own (DIGEST_NONE). False when StrongBox was asked and cannot
    // hold such a key, or holds one that does not sign: that one is deleted.
    private fun make(alias: String, strongBox: Boolean): Boolean {
        val spec = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_NONE)
            .setIsStrongBoxBacked(strongBox)
            .build()
        try {
            KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, STORE).apply { initialize(spec) }.generateKeyPair()
            if (strongBox) sign(alias, ByteArray(32))
            return true
        } catch (e: Exception) {
            if (!strongBox) throw e
            keystore().deleteEntry(alias)
            return false
        }
    }

    private fun keystore(): KeyStore = KeyStore.getInstance(STORE).apply { load(null) }
}
