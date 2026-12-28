//go:build gio && android

package main

/*
#include <jni.h>
#include <stdlib.h>
#include <string.h>

static jint getEnv(JavaVM *vm, JNIEnv **env) { return (*vm)->GetEnv(vm, (void **)env, JNI_VERSION_1_6); }
static jint attach(JavaVM *vm, JNIEnv **env) { return (*vm)->AttachCurrentThread(vm, env, NULL); }
static void detach(JavaVM *vm) { (*vm)->DetachCurrentThread(vm); }
static void pushFrame(JNIEnv *env) { (*env)->PushLocalFrame(env, 16); }
static void popFrame(JNIEnv *env) { (*env)->PopLocalFrame(env, NULL); }

// failed clears the pending Java exception and returns its text, for the caller to free;
// NULL when there is none. Not static: devicekey_android.go's C calls it too.
char *failed(JNIEnv *env) {
	jthrowable t = (*env)->ExceptionOccurred(env);
	if (t == NULL) return NULL;
	(*env)->ExceptionClear(env);
	jclass c = (*env)->GetObjectClass(env, t);
	jstring s = (jstring)(*env)->CallObjectMethod(env, t, (*env)->GetMethodID(env, c, "toString", "()Ljava/lang/String;"));
	if ((*env)->ExceptionCheck(env) || s == NULL) {
		(*env)->ExceptionClear(env);
		return strdup("a Java exception");
	}
	const char *u = (*env)->GetStringUTFChars(env, s, NULL);
	char *out = strdup(u);
	(*env)->ReleaseStringUTFChars(env, s, u);
	return out;
}

static jmethodID method(JNIEnv *env, const char *name, const char *sig) {
	return (*env)->GetMethodID(env, (*env)->FindClass(env, "android/media/MediaPlayer"), name, sig);
}

// mpSpeed sets mp's speed, which also starts a prepared or paused player.
static char *mpSpeed(JNIEnv *env, jobject mp, jfloat speed) {
	jclass pc = (*env)->FindClass(env, "android/media/PlaybackParams");
	jobject params = (*env)->NewObject(env, pc, (*env)->GetMethodID(env, pc, "<init>", "()V"));
	params = (*env)->CallObjectMethod(env, params, (*env)->GetMethodID(env, pc, "setSpeed", "(F)Landroid/media/PlaybackParams;"), speed);
	char *err = failed(env);
	if (err != NULL) return err;
	(*env)->CallVoidMethod(env, mp, method(env, "setPlaybackParams", "(Landroid/media/PlaybackParams;)V"), params);
	return failed(env);
}

// mpOpen plays the file at path at speed in a new MediaPlayer, kept in *out as a global ref.
static char *mpOpen(JNIEnv *env, const char *path, jfloat speed, jobject *out) {
	jclass c = (*env)->FindClass(env, "android/media/MediaPlayer");
	jobject mp = (*env)->NewObject(env, c, (*env)->GetMethodID(env, c, "<init>", "()V"));
	char *err = failed(env);
	if (err != NULL) return err;
	(*env)->CallVoidMethod(env, mp, method(env, "setDataSource", "(Ljava/lang/String;)V"), (*env)->NewStringUTF(env, path));
	if ((err = failed(env)) != NULL) goto release;
	(*env)->CallVoidMethod(env, mp, method(env, "prepare", "()V"));
	if ((err = failed(env)) != NULL) goto release;
	if ((err = mpSpeed(env, mp, speed)) != NULL) goto release;
	(*env)->CallVoidMethod(env, mp, method(env, "start", "()V"));
	if ((err = failed(env)) != NULL) goto release;
	*out = (*env)->NewGlobalRef(env, mp);
	return NULL;
release:
	(*env)->CallVoidMethod(env, mp, method(env, "release", "()V"));
	(*env)->ExceptionClear(env);
	return err;
}

// mpToggle pauses mp, or plays it, from the start again once it has played to the end;
// *paused is which.
static char *mpToggle(JNIEnv *env, jobject mp, jboolean *paused) {
	jboolean playing = (*env)->CallBooleanMethod(env, mp, method(env, "isPlaying", "()Z"));
	char *err = failed(env);
	if (err != NULL) return err;
	(*env)->CallVoidMethod(env, mp, method(env, playing ? "pause" : "start", "()V"));
	*paused = playing;
	return failed(env);
}

// mpSkip moves mp by ms, within the recording.
static char *mpSkip(JNIEnv *env, jobject mp, jint ms) {
	jint at = (*env)->CallIntMethod(env, mp, method(env, "getCurrentPosition", "()I"));
	jint end = (*env)->CallIntMethod(env, mp, method(env, "getDuration", "()I"));
	char *err = failed(env);
	if (err != NULL) return err;
	at += ms;
	if (at > end) at = end;
	if (at < 0) at = 0;
	(*env)->CallVoidMethod(env, mp, method(env, "seekTo", "(I)V"), at);
	return failed(env);
}

// mpSeek moves mp to ms, to that very frame rather than the key frame before it.
static char *mpSeek(JNIEnv *env, jobject mp, jlong ms) {
	(*env)->CallVoidMethod(env, mp, method(env, "seekTo", "(JI)V"), ms, (jint)3); // SEEK_CLOSEST
	return failed(env);
}

// mpProgress reads where mp is and how long it is, in ms, and whether it plays.
static char *mpProgress(JNIEnv *env, jobject mp, jint *at, jint *end, jboolean *playing) {
	*at = (*env)->CallIntMethod(env, mp, method(env, "getCurrentPosition", "()I"));
	char *err = failed(env);
	if (err != NULL) return err;
	*end = (*env)->CallIntMethod(env, mp, method(env, "getDuration", "()I"));
	if ((err = failed(env)) != NULL) return err;
	*playing = (*env)->CallBooleanMethod(env, mp, method(env, "isPlaying", "()Z"));
	return failed(env);
}

// mpPicture reads the size of mp's picture, 0 by 0 before it is known.
static char *mpPicture(JNIEnv *env, jobject mp, jint *w, jint *h) {
	*w = (*env)->CallIntMethod(env, mp, method(env, "getVideoWidth", "()I"));
	char *err = failed(env);
	if (err != NULL) return err;
	*h = (*env)->CallIntMethod(env, mp, method(env, "getVideoHeight", "()I"));
	return failed(env);
}

// mpVolume sets mp's volume, 0 to 1, on both sides.
static char *mpVolume(JNIEnv *env, jobject mp, jfloat v) {
	(*env)->CallVoidMethod(env, mp, method(env, "setVolume", "(FF)V"), v, v);
	return failed(env);
}

static void mpRelease(JNIEnv *env, jobject mp) {
	(*env)->CallVoidMethod(env, mp, method(env, "release", "()V"));
	(*env)->ExceptionClear(env);
	(*env)->DeleteGlobalRef(env, mp);
}

// shellClass is the shell's class named name (org.kith.shell.…), through the app's class
// loader: FindClass on a thread Go attached sees only Android's own classes. Not static:
// devicekey_android.go's C calls it too.
jclass shellClass(JNIEnv *env, jobject ctx, const char *name) {
	jobject loader = (*env)->CallObjectMethod(env, ctx,
		(*env)->GetMethodID(env, (*env)->GetObjectClass(env, ctx), "getClassLoader", "()Ljava/lang/ClassLoader;"));
	jclass lc = (*env)->FindClass(env, "java/lang/ClassLoader");
	return (jclass)(*env)->CallObjectMethod(env, loader,
		(*env)->GetMethodID(env, lc, "loadClass", "(Ljava/lang/String;)Ljava/lang/Class;"),
		(*env)->NewStringUTF(env, name));
}

// vidOpen is a new org.kith.shell.Video over view at x, y, w×h, kept in *out as a global ref.
static char *vidOpen(JNIEnv *env, jobject ctx, jobject view, jint x, jint y, jint w, jint h, jobject *out) {
	jclass c = shellClass(env, ctx, "org.kith.shell.Video");
	char *err = failed(env);
	if (err != NULL) return err;
	jobject v = (*env)->NewObject(env, c, (*env)->GetMethodID(env, c, "<init>", "(Landroid/view/View;IIII)V"), view, x, y, w, h);
	if ((err = failed(env)) != NULL) return err;
	*out = (*env)->NewGlobalRef(env, v);
	return NULL;
}

static char *vidPlay(JNIEnv *env, jobject v, jobject mp) {
	(*env)->CallVoidMethod(env, v, (*env)->GetMethodID(env, (*env)->GetObjectClass(env, v), "play", "(Landroid/media/MediaPlayer;)V"), mp);
	return failed(env);
}

static char *vidMove(JNIEnv *env, jobject v, jint x, jint y, jint w, jint h) {
	(*env)->CallVoidMethod(env, v, (*env)->GetMethodID(env, (*env)->GetObjectClass(env, v), "move", "(IIII)V"), x, y, w, h);
	return failed(env);
}

static char *vidOverlay(JNIEnv *env, jobject v, jint mode) {
	(*env)->CallVoidMethod(env, v, (*env)->GetMethodID(env, (*env)->GetObjectClass(env, v), "overlay", "(I)V"), mode);
	return failed(env);
}

static char *vidTap(JNIEnv *env, jobject v) {
	(*env)->CallVoidMethod(env, v, (*env)->GetMethodID(env, (*env)->GetObjectClass(env, v), "tap", "()V"));
	return failed(env);
}

// vidTake is what the controls asked since last, in *out for the caller to free.
static char *vidTake(JNIEnv *env, jobject v, char **out) {
	jstring s = (jstring)(*env)->CallObjectMethod(env, v, (*env)->GetMethodID(env, (*env)->GetObjectClass(env, v), "take", "()Ljava/lang/String;"));
	char *err = failed(env);
	if (err != NULL) return err;
	const char *u = (*env)->GetStringUTFChars(env, s, NULL);
	*out = strdup(u);
	(*env)->ReleaseStringUTFChars(env, s, u);
	return NULL;
}

static char *vidClose(JNIEnv *env, jobject v) {
	(*env)->CallVoidMethod(env, v, (*env)->GetMethodID(env, (*env)->GetObjectClass(env, v), "close", "()V"));
	char *err = failed(env);
	(*env)->DeleteGlobalRef(env, v);
	return err;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"gioui.org/app"
	"github.com/adrg/xdg"
)

// videoWindow: a video's picture is a SurfaceView over the Gio view (child).
const videoWindow = true

// ownControls: in its row and fullscreen, the shell lays its own controls over a video's
// picture (overlay), where Gio can't draw, so the Gio window draws no bar there.
const ownControls = true

// child is a video's picture: the shell's org.kith.shell.Video, a SurfaceView over the
// Gio view, which the MediaPlayer draws into once start hands it over.
// shortcut: a new view (the phone's night mode switched) leaves the video as sound only;
// open the picture again over the new view if that is missed.
type child struct{ video C.jobject } // a global ref

// parentView is the view a video's picture goes over: the one Android handed over last,
// which may have come while the join screen showed.
func (*ui) parentView() uintptr { return phoneView.Load() }

// openChild puts a video's picture over view, the Gio view, at r (window pixels).
func openChild(view uintptr, r image.Rectangle) (*child, error) {
	var v C.jobject
	err := jvm(func(env *C.JNIEnv) *C.char {
		return C.vidOpen(env, C.jobject(app.AppContext()), C.jobject(view),
			C.jint(r.Min.X), C.jint(r.Min.Y), C.jint(r.Dx()), C.jint(r.Dy()), &v)
	})
	if err != nil {
		return nil, fmt.Errorf("a video's picture: %w", err)
	}
	return &child{video: v}, nil
}

func (*child) id() uint64 { return 0 }

func (c *child) move(r image.Rectangle) {
	err := jvm(func(env *C.JNIEnv) *C.char {
		return C.vidMove(env, c.video, C.jint(r.Min.X), C.jint(r.Min.Y), C.jint(r.Dx()), C.jint(r.Dy()))
	})
	if err != nil {
		log.Printf("moving a video's picture: %v", err)
	}
}

// overlay lays the shell's controls over the picture as mode (overlayRow, overlayFull),
// or takes them off (overlayNone).
func (c *child) overlay(mode int) {
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.vidOverlay(env, c.video, C.jint(mode)) }); err != nil {
		log.Printf("a video's controls: %v", err)
	}
}

// tap hands the shell's controls a tap on the picture, which shows them or hides them.
func (c *child) tap() {
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.vidTap(env, c.video) }); err != nil {
		log.Printf("a video's controls: %v", err)
	}
}

// asks is what the shell's controls asked since last: "speed", "full".
func (c *child) asks() []string {
	var out *C.char
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.vidTake(env, c.video, &out) }); err != nil {
		log.Printf("a video's controls: %v", err)
		return nil
	}
	defer C.free(unsafe.Pointer(out))
	return strings.FieldsFunc(C.GoString(out), func(r rune) bool { return r == ',' })
}

func (c *child) close() {
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.vidClose(env, c.video) }); err != nil {
		log.Printf("closing a video's picture: %v", err)
	}
}

// mediaDir is where a playing attachment is kept: the app's own cache folder, which only
// it can read. Android has no runtime dir.
func mediaDir() (string, error) { return xdg.CacheHome, os.MkdirAll(xdg.CacheHome, 0o700) }

// engine is Android's MediaPlayer, over JNI: a framework class; a video's picture is the
// shell's (child).
type engine struct {
	talk sync.Mutex // one exchange with it at a time
	mp   C.jobject  // a global ref; 0 before start and after end
}

// running is whether the MediaPlayer has started.
func (p *player) running() bool { return p.mp != 0 }

// start plays the file, a video's picture in win; the arg, mpv's, does not apply.
// shortcut: prepare() reads the file's header on the frame loop; prepareAsync needs a
// Java listener, so wait for the Kotlin shell (design-android.md step 2) if it stutters.
func (p *player) start(string) error {
	path := C.CString(p.file)
	defer C.free(unsafe.Pointer(path))
	var mp C.jobject
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.mpOpen(env, path, C.jfloat(p.speed), &mp) }); err != nil {
		return fmt.Errorf("play: %w", err)
	}
	p.mp = mp
	if p.win != nil {
		if err := jvm(func(env *C.JNIEnv) *C.char { return C.vidPlay(env, p.win.video, mp) }); err != nil {
			return fmt.Errorf("show the video: %w", err)
		}
	}
	return nil
}

// control does what playerKey asks, in mpv's words, or with none pauses or plays, and keeps
// in paused whether it is. A speed asked while paused also plays (setPlaybackParams).
func (p *player) control(asked [][]any) error {
	p.talk.Lock()
	defer p.talk.Unlock()
	if p.mp == 0 {
		return errors.New("it has stopped")
	}
	return jvm(func(env *C.JNIEnv) *C.char {
		if asked == nil {
			var paused C.jboolean
			err := C.mpToggle(env, p.mp, &paused)
			if err == nil {
				p.paused.Store(paused != 0)
			}
			return err
		}
		for _, c := range asked {
			var err *C.char
			switch {
			case c[0] == "seek" && c[2] == "absolute": // {"seek", seconds, "absolute"}
				err = C.mpSeek(env, p.mp, C.jlong(c[1].(float64)*1000))
			case c[0] == "seek": // {"seek", seconds, "relative"}
				err = C.mpSkip(env, p.mp, C.jint(c[1].(float64)*1000))
			case c[0] == "set_property" && c[1] == "speed": // {"set_property", "speed", speed}
				if err = C.mpSpeed(env, p.mp, C.jfloat(c[2].(float64))); err == nil {
					p.paused.Store(false)
				}
			case c[0] == "set_property" && c[1] == "volume": // {"set_property", "volume", 0 to 100}
				err = C.mpVolume(env, p.mp, C.jfloat(c[2].(float64)/100))
			default:
				err = C.CString(fmt.Sprint(c, " is not one Android plays"))
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// progress is where it is and how long the recording is, in seconds, and keeps in paused
// whether it stands still, as it does at the end too.
func (p *player) progress() (pos, length float64, err error) {
	p.talk.Lock()
	defer p.talk.Unlock()
	if p.mp == 0 {
		return 0, 0, errors.New("it has stopped")
	}
	var at, end C.jint
	var playing C.jboolean
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.mpProgress(env, p.mp, &at, &end, &playing) }); err != nil {
		return 0, 0, err
	}
	p.paused.Store(playing == 0)
	return float64(at) / 1000, float64(end) / 1000, nil
}

// picture is the size of the video's picture, as shown.
func (p *player) picture() (image.Point, error) {
	p.talk.Lock()
	defer p.talk.Unlock()
	if p.mp == 0 {
		return image.Point{}, errors.New("it has stopped")
	}
	var w, h C.jint
	if err := jvm(func(env *C.JNIEnv) *C.char { return C.mpPicture(env, p.mp, &w, &h) }); err != nil {
		return image.Point{}, err
	}
	return image.Pt(int(w), int(h)), nil
}

// end releases the MediaPlayer, after any exchange under way.
func (p *player) end() {
	go func() {
		p.talk.Lock()
		defer p.talk.Unlock()
		if p.mp != 0 {
			_ = jvm(func(env *C.JNIEnv) *C.char { C.mpRelease(env, p.mp); return nil })
			p.mp = 0
		}
	}()
}

// jvm runs f on this thread attached to the JVM, in a local frame of its own; the text f
// returns, freed here, is the error. The device key (devicekey_android.go) calls it too.
func jvm(f func(env *C.JNIEnv) *C.char) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	vm := (*C.JavaVM)(unsafe.Pointer(app.JavaVM())) // #nosec G103 -- Gio hands the JavaVM over as a uintptr
	var env *C.JNIEnv
	if C.getEnv(vm, &env) != C.JNI_OK {
		if C.attach(vm, &env) != C.JNI_OK {
			return errors.New("attach to the JVM failed")
		}
		defer C.detach(vm)
	}
	C.pushFrame(env)
	msg := f(env)
	C.popFrame(env)
	if msg == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(msg))
	return errors.New(C.GoString(msg))
}
