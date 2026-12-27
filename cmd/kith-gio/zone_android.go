//go:build gio && android

package main

/*
#include <jni.h>
#include <stdlib.h>
#include <string.h>

// zoneID is java.util.TimeZone.getDefault().getID(), malloc'd, or NULL when it cannot be read.
static char *zoneID(JNIEnv *env) {
	jclass tz = (*env)->FindClass(env, "java/util/TimeZone");
	if ((*env)->ExceptionCheck(env) || tz == NULL) goto failed;
	jmethodID def = (*env)->GetStaticMethodID(env, tz, "getDefault", "()Ljava/util/TimeZone;");
	jobject z = (*env)->CallStaticObjectMethod(env, tz, def);
	if ((*env)->ExceptionCheck(env) || z == NULL) goto failed;
	jmethodID getID = (*env)->GetMethodID(env, tz, "getID", "()Ljava/lang/String;");
	jstring id = (jstring)(*env)->CallObjectMethod(env, z, getID);
	if ((*env)->ExceptionCheck(env) || id == NULL) goto failed;
	const char *s = (*env)->GetStringUTFChars(env, id, NULL);
	if (s == NULL) goto failed;
	char *out = strdup(s);
	(*env)->ReleaseStringUTFChars(env, id, s);
	return out;
failed:
	(*env)->ExceptionClear(env);
	return NULL;
}
*/
import "C"

import (
	"log"
	"time"
	_ "time/tzdata" // the zone's rules wherever the phone keeps its own tzdata out of Go's reach
	"unsafe"
)

// useLocalZone sets time.Local to the phone's zone: Go on Android leaves it UTC, so every
// time the window shows would be UTC.
// shortcut: read once at start; a zone change while the app runs shows from its next start.
func useLocalZone() {
	var id string
	if err := jvm(func(env *C.JNIEnv) *C.char {
		if s := C.zoneID(env); s != nil {
			id = C.GoString(s)
			C.free(unsafe.Pointer(s))
		}
		return nil
	}); err != nil || id == "" {
		log.Printf("time zone: unreadable (%v), times stay UTC", err)
		return
	}
	loc, err := time.LoadLocation(id)
	if err != nil {
		log.Printf("time zone %q: %v, times stay UTC", id, err)
		return
	}
	time.Local = loc
}
