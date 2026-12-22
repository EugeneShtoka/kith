//go:build gio && android

package main

/*
#include <jni.h>
#include <stdlib.h>

char *failed(JNIEnv *env);

// deviceKey is the shell's org.kith.shell.DeviceKey, through the app's class loader:
// FindClass on a thread Go attached sees only Android's own classes.
static jclass deviceKey(JNIEnv *env, jobject ctx) {
	jobject loader = (*env)->CallObjectMethod(env, ctx,
		(*env)->GetMethodID(env, (*env)->GetObjectClass(env, ctx), "getClassLoader", "()Ljava/lang/ClassLoader;"));
	jclass lc = (*env)->FindClass(env, "java/lang/ClassLoader");
	return (jclass)(*env)->CallObjectMethod(env, loader,
		(*env)->GetMethodID(env, lc, "loadClass", "(Ljava/lang/String;)Ljava/lang/Class;"),
		(*env)->NewStringUTF(env, "org.kith.shell.DeviceKey"));
}

// bytesOut copies a's bytes into *out, which the caller frees, *n of them.
static void bytesOut(JNIEnv *env, jbyteArray a, void **out, jsize *n) {
	*n = (*env)->GetArrayLength(env, a);
	*out = malloc(*n > 0 ? *n : 1);
	(*env)->GetByteArrayRegion(env, a, 0, *n, *out);
}

// dkPublic is DeviceKey.publicKey(alias) in *out.
static char *dkPublic(JNIEnv *env, jobject ctx, const char *alias, void **out, jsize *n) {
	jclass c = deviceKey(env, ctx);
	char *err = failed(env);
	if (err != NULL) return err;
	jbyteArray a = (*env)->CallStaticObjectMethod(env, c,
		(*env)->GetStaticMethodID(env, c, "publicKey", "(Ljava/lang/String;)[B"), (*env)->NewStringUTF(env, alias));
	if ((err = failed(env)) != NULL) return err;
	bytesOut(env, a, out, n);
	return NULL;
}

// dkSign is DeviceKey.sign(alias, digest) in *out.
static char *dkSign(JNIEnv *env, jobject ctx, const char *alias, const void *digest, jsize dn, void **out, jsize *n) {
	jclass c = deviceKey(env, ctx);
	char *err = failed(env);
	if (err != NULL) return err;
	jbyteArray d = (*env)->NewByteArray(env, dn);
	(*env)->SetByteArrayRegion(env, d, 0, dn, digest);
	jbyteArray a = (*env)->CallStaticObjectMethod(env, c,
		(*env)->GetStaticMethodID(env, c, "sign", "(Ljava/lang/String;[B)[B"), (*env)->NewStringUTF(env, alias), d);
	if ((err = failed(env)) != NULL) return err;
	bytesOut(env, a, out, n);
	return NULL;
}
*/
import "C"

import (
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"unsafe"

	"gioui.org/app"

	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keystore"
)

// clientKey is this phone's device key as a client of a bridge: in Android Keystore,
// made on first use (design-android.md, step 2). A phone that paired with a file key
// before keeps it, so its pairing holds.
// shortcut: that file key stays until the app's data is cleared and the phone pairs again;
// importing it into Keystore would keep the pairing and drop the file.
func clientKey(storage domain.Storage, _ bool) (crypto.Signer, error) {
	text, found, err := keystore.ReadOwnerOnly(storage.DeviceKeyFile("client-device"), "a device key")
	if err != nil {
		return nil, err
	}
	if found {
		key, err := devicekey.Parse(text)
		if err != nil {
			return nil, err
		}
		return key, nil
	}
	return newKeystoreKey("client-device")
}

// keystoreKey is a key Android Keystore holds (the shell's DeviceKey), which signs for
// Go's TLS and certificates over JNI.
type keystoreKey struct {
	alias string
	pub   crypto.PublicKey
}

// newKeystoreKey is the Keystore key named alias, made on first use.
func newKeystoreKey(alias string) (*keystoreKey, error) {
	der, err := deviceKeyCall(alias, func(env *C.JNIEnv, ctx C.jobject, a *C.char, out *unsafe.Pointer, n *C.jsize) *C.char {
		return C.dkPublic(env, ctx, a, out, n)
	})
	if err != nil {
		return nil, fmt.Errorf("the Keystore device key: %w", err)
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("the Keystore device key: %w", err)
	}
	return &keystoreKey{alias: alias, pub: pub}, nil
}

func (k *keystoreKey) Public() crypto.PublicKey { return k.pub }

// Sign signs digest, which opts says was hashed, as ASN.1 DER, as an *ecdsa.PrivateKey does.
func (k *keystoreKey) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if opts == nil || opts.HashFunc() == 0 || len(digest) != opts.HashFunc().Size() {
		return nil, errors.New("the Keystore device key signs only a digest")
	}
	sig, err := deviceKeyCall(k.alias, func(env *C.JNIEnv, ctx C.jobject, a *C.char, out *unsafe.Pointer, n *C.jsize) *C.char {
		return C.dkSign(env, ctx, a, unsafe.Pointer(&digest[0]), C.jsize(len(digest)), out, n)
	})
	if err != nil {
		return nil, fmt.Errorf("the Keystore device key: %w", err)
	}
	return sig, nil
}

// deviceKeyCall runs f, a DeviceKey call for alias, and returns the bytes it put in out.
func deviceKeyCall(alias string, f func(env *C.JNIEnv, ctx C.jobject, alias *C.char, out *unsafe.Pointer, n *C.jsize) *C.char) ([]byte, error) {
	a := C.CString(alias)
	defer C.free(unsafe.Pointer(a))
	var out unsafe.Pointer
	var n C.jsize
	err := jvm(func(env *C.JNIEnv) *C.char {
		return f(env, C.jobject(app.AppContext()), a, &out, &n)
	})
	if err != nil {
		return nil, err
	}
	defer C.free(out)
	return C.GoBytes(out, C.int(n)), nil
}
