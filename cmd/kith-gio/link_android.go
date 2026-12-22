//go:build gio && android

package main

/*
#include <jni.h>
#include <stdlib.h>

// thrown clears a pending Java exception and says whether there was one.
static int thrown(JNIEnv *env) {
	if (!(*env)->ExceptionCheck(env)) return 0;
	(*env)->ExceptionClear(env);
	return 1;
}

// viewURI asks Android for the app that views href (Intent.ACTION_VIEW), started from
// ctx, the application's context, so as a task of its own; 1 when none takes it (no
// browser or mail app: ActivityNotFoundException), 0 when one does.
static int viewURI(JNIEnv *env, jobject ctx, const char *href) {
	jclass uriClass = (*env)->FindClass(env, "android/net/Uri");
	if (thrown(env)) return 1;
	jmethodID parse = (*env)->GetStaticMethodID(env, uriClass, "parse", "(Ljava/lang/String;)Landroid/net/Uri;");
	jobject uri = (*env)->CallStaticObjectMethod(env, uriClass, parse, (*env)->NewStringUTF(env, href));
	if (thrown(env)) return 1;
	jclass intentClass = (*env)->FindClass(env, "android/content/Intent");
	if (thrown(env)) return 1;
	jmethodID make = (*env)->GetMethodID(env, intentClass, "<init>", "(Ljava/lang/String;Landroid/net/Uri;)V");
	jobject intent = (*env)->NewObject(env, intentClass, make, (*env)->NewStringUTF(env, "android.intent.action.VIEW"), uri);
	if (thrown(env)) return 1;
	jmethodID addFlags = (*env)->GetMethodID(env, intentClass, "addFlags", "(I)Landroid/content/Intent;");
	(*env)->CallObjectMethod(env, intent, addFlags, 0x10000000); // FLAG_ACTIVITY_NEW_TASK: ctx is no Activity
	if (thrown(env)) return 1;
	jmethodID start = (*env)->GetMethodID(env, (*env)->GetObjectClass(env, ctx), "startActivity", "(Landroid/content/Intent;)V");
	(*env)->CallVoidMethod(env, ctx, start, intent);
	return thrown(env);
}
*/
import "C"

import (
	"errors"
	"unsafe"

	"gioui.org/app"
)

// openURI hands href to the app Android views it in: the browser, or a mail app.
func openURI(href string) error {
	return jvm(func(env *C.JNIEnv) *C.char {
		s := C.CString(href)
		defer C.free(unsafe.Pointer(s))
		if C.viewURI(env, C.jobject(app.AppContext()), s) != 0 {
			return C.CString(errNoViewer.Error())
		}
		return nil
	})
}

var errNoViewer = errors.New("no app on this phone opens it")
