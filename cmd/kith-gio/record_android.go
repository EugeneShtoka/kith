//go:build gio && android

package main

/*
#include <jni.h>
#include <stdlib.h>

char *failed(JNIEnv *env);

static void recCall(JNIEnv *env, jobject r, const char *name, const char *sig, jint arg) {
	jmethodID m = (*env)->GetMethodID(env, (*env)->GetObjectClass(env, r), name, sig);
	if (sig[1] == 'I') (*env)->CallVoidMethod(env, r, m, arg);
	else (*env)->CallVoidMethod(env, r, m);
}

// recOpen records into path, mono Opus in Ogg, with a new MediaRecorder kept in *out as
// a global ref.
static char *recOpen(JNIEnv *env, const char *path, jobject *out) {
	jclass c = (*env)->FindClass(env, "android/media/MediaRecorder");
	jobject r = (*env)->NewObject(env, c, (*env)->GetMethodID(env, c, "<init>", "()V"));
	char *err = failed(env);
	if (err != NULL) return err;
	recCall(env, r, "setAudioSource", "(I)V", 1);          // MIC
	recCall(env, r, "setOutputFormat", "(I)V", 11);        // OGG
	recCall(env, r, "setAudioEncoder", "(I)V", 7);         // OPUS
	recCall(env, r, "setAudioChannels", "(I)V", 1);
	recCall(env, r, "setAudioSamplingRate", "(I)V", 48000);
	recCall(env, r, "setAudioEncodingBitRate", "(I)V", 32000);
	if ((err = failed(env)) != NULL) goto release;
	(*env)->CallVoidMethod(env, r, (*env)->GetMethodID(env, c, "setOutputFile", "(Ljava/lang/String;)V"), (*env)->NewStringUTF(env, path));
	recCall(env, r, "prepare", "()V", 0);
	if ((err = failed(env)) != NULL) goto release;
	recCall(env, r, "start", "()V", 0);
	if ((err = failed(env)) != NULL) goto release;
	*out = (*env)->NewGlobalRef(env, r);
	return NULL;
release:
	recCall(env, r, "release", "()V", 0);
	(*env)->ExceptionClear(env);
	return err;
}

// recEnd stops r and releases it; the stop's failure (nothing recorded) is returned
// only when keep, the file wanted.
static char *recEnd(JNIEnv *env, jobject r, jboolean keep) {
	recCall(env, r, "stop", "()V", 0);
	char *err = failed(env);
	recCall(env, r, "release", "()V", 0);
	(*env)->ExceptionClear(env);
	(*env)->DeleteGlobalRef(env, r);
	if (!keep && err != NULL) {
		free(err);
		return NULL;
	}
	return err;
}

// micHas sets *granted: whether view's activity may use the microphone.
static char *micHas(JNIEnv *env, jobject view, jboolean *granted) {
	jobject act = (*env)->CallObjectMethod(env, view,
		(*env)->GetMethodID(env, (*env)->GetObjectClass(env, view), "getContext", "()Landroid/content/Context;"));
	char *err = failed(env);
	if (err != NULL) return err;
	jstring perm = (*env)->NewStringUTF(env, "android.permission.RECORD_AUDIO");
	jint has = (*env)->CallIntMethod(env, act,
		(*env)->GetMethodID(env, (*env)->GetObjectClass(env, act), "checkSelfPermission", "(Ljava/lang/String;)I"), perm);
	*granted = has == 0; // PERMISSION_GRANTED
	return failed(env);
}

// micAsk asks, over view's activity, for the microphone.
static char *micAsk(JNIEnv *env, jobject view) {
	jobject act = (*env)->CallObjectMethod(env, view,
		(*env)->GetMethodID(env, (*env)->GetObjectClass(env, view), "getContext", "()Landroid/content/Context;"));
	char *err = failed(env);
	if (err != NULL) return err;
	jstring perm = (*env)->NewStringUTF(env, "android.permission.RECORD_AUDIO");
	jobjectArray perms = (*env)->NewObjectArray(env, 1, (*env)->FindClass(env, "java/lang/String"), perm);
	(*env)->CallVoidMethod(env, act,
		(*env)->GetMethodID(env, (*env)->GetObjectClass(env, act), "requestPermissions", "([Ljava/lang/String;I)V"), perms, 2);
	return failed(env);
}
*/
import "C"

import (
	"context"
	"fmt"
	"log"
	"os"
	"unsafe"
)

// recorder is a voice note being recorded: Android's MediaRecorder, from the microphone,
// mono Opus in Ogg, as networks take voice notes.
type recorder struct {
	r    C.jobject // a global ref
	path string
}

// micAllowed is whether the app may use the microphone; when not, Android is asked,
// over the activity, and a hold once it is allowed records.
func (u *ui) micAllowed() bool {
	view := phoneView.Load()
	if view == 0 {
		return false
	}
	var granted C.jboolean
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.micHas(env, C.jobject(view), &granted) }); err != nil {
		log.Printf("the microphone: %v", err)
		return false
	}
	if granted != 0 {
		return true
	}
	go u.w.Run(func() { // over the activity, on its thread
		if err := jvm(func(env *C.JNIEnv) *C.char { return C.micAsk(env, C.jobject(view)) }); err != nil {
			log.Printf("asking for the microphone: %v", err)
		}
	})
	return false
}

// startRecording starts recording into path, until stopped; ctx, the desktop's, does
// not apply.
func startRecording(_ context.Context, path string) (*recorder, error) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	var r C.jobject
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.recOpen(env, p, &r) }); err != nil {
		return nil, fmt.Errorf("record: %w", err)
	}
	return &recorder{r: r, path: path}, nil
}

// stop ends the recording, its file complete and as WhatsApp plays it.
func (r *recorder) stop() error {
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.recEnd(env, r.r, 1) }); err != nil {
		return fmt.Errorf("end the recording: %w", err)
	}
	return repackVoice(r.path)
}

// repackVoice packs the recording at path again, in place.
func repackVoice(path string) error {
	data, err := os.ReadFile(path) // #nosec G304 -- the window's own recording
	if err != nil {
		return fmt.Errorf("read the recording: %w", err)
	}
	if data, err = repackOpus(data); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write the recording: %w", err)
	}
	return nil
}

// cancel ends the recording and removes its file.
func (r *recorder) cancel() {
	_ = jvm(func(env *C.JNIEnv) *C.char { return C.recEnd(env, r.r, 0) })
	_ = os.Remove(r.path)
}
