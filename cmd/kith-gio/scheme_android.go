//go:build gio && android

package main

/*
#include <jni.h>

// uiMode is the application's Configuration.uiMode, or -1 when it cannot be read.
static jint uiMode(JNIEnv *env, jobject ctx) {
	jmethodID res = (*env)->GetMethodID(env, (*env)->GetObjectClass(env, ctx), "getResources", "()Landroid/content/res/Resources;");
	jobject r = (*env)->CallObjectMethod(env, ctx, res);
	if ((*env)->ExceptionCheck(env) || r == NULL) goto failed;
	jmethodID conf = (*env)->GetMethodID(env, (*env)->GetObjectClass(env, r), "getConfiguration", "()Landroid/content/res/Configuration;");
	jobject c = (*env)->CallObjectMethod(env, r, conf);
	if ((*env)->ExceptionCheck(env) || c == NULL) goto failed;
	jfieldID mode = (*env)->GetFieldID(env, (*env)->GetObjectClass(env, c), "uiMode", "I");
	if ((*env)->ExceptionCheck(env)) goto failed;
	return (*env)->GetIntField(env, c, mode);
failed:
	(*env)->ExceptionClear(env);
	return -1;
}
*/
import "C"

import (
	"context"
	"log"

	"gioui.org/app"
)

// The phone's night mode is the scheme [gui.theme] mode "system" follows: read at start
// and again with each view Android hands over (takeView), since a switch of it rebuilds
// the activity rather than telling the one running.

// followScheme reads the phone's night mode; changes come as new views, not on a channel.
func followScheme(context.Context) (scheme, <-chan scheme) {
	return phoneScheme(), nil
}

// phoneScheme is the night mode's scheme: Configuration.UI_MODE_NIGHT_YES (0x20) is dark,
// _NO (0x10) light; one unknown, or unreadable, is schemeUnknown (drawn dark).
func phoneScheme() scheme {
	mode := C.jint(-1)
	if err := jvm(func(env *C.JNIEnv) *C.char {
		mode = C.uiMode(env, C.jobject(app.AppContext()))
		return nil
	}); err != nil || mode < 0 {
		log.Printf("color scheme: night mode unreadable (%v)", err)
		return schemeUnknown
	}
	switch mode & 0x30 {
	case 0x20:
		return schemeDark
	case 0x10:
		return schemeLight
	}
	return schemeUnknown
}
