//go:build gio && android

package main

/*
#include <jni.h>
#include <stdarg.h>
#include <stdlib.h>
#include <string.h>

// noteFailed clears the pending Java exception and returns its text, for the caller to
// free; NULL when there is none.
static char *noteFailed(JNIEnv *env) {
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

// The calls below do nothing once a call before them threw, or on a null object, so a
// chain of them is checked once, at its end, by noteFailed.

static jmethodID noteMethod(JNIEnv *env, jobject o, const char *name, const char *sig) {
	if (o == NULL || (*env)->ExceptionCheck(env)) return NULL;
	return (*env)->GetMethodID(env, (*env)->GetObjectClass(env, o), name, sig);
}

static jobject noteObj(JNIEnv *env, jobject o, const char *name, const char *sig, ...) {
	jmethodID m = noteMethod(env, o, name, sig);
	if (m == NULL) return NULL;
	va_list ap;
	va_start(ap, sig);
	jobject r = (*env)->CallObjectMethodV(env, o, m, ap);
	va_end(ap);
	return r;
}

static void noteVoid(JNIEnv *env, jobject o, const char *name, const char *sig, ...) {
	jmethodID m = noteMethod(env, o, name, sig);
	if (m == NULL) return;
	va_list ap;
	va_start(ap, sig);
	(*env)->CallVoidMethodV(env, o, m, ap);
	va_end(ap);
}

static jobject noteNew(JNIEnv *env, const char *class, const char *sig, ...) {
	if ((*env)->ExceptionCheck(env)) return NULL;
	jclass c = (*env)->FindClass(env, class);
	if (c == NULL) return NULL;
	jmethodID m = (*env)->GetMethodID(env, c, "<init>", sig);
	if (m == NULL) return NULL;
	va_list ap;
	va_start(ap, sig);
	jobject r = (*env)->NewObjectV(env, c, m, ap);
	va_end(ap);
	return r;
}

// noteString is s, UTF-16, as a Java string: NewStringUTF takes modified UTF-8, which
// has no four-byte form for an emoji.
static jstring noteString(JNIEnv *env, const jchar *s, jsize n) {
	if ((*env)->ExceptionCheck(env)) return NULL;
	return (*env)->NewString(env, s, n);
}

#define BUILDER "Landroid/app/Notification$Builder;"

// notePost posts title and body on channel (made first, at importance) under tag, which
// replaces what was posted under it before; a tap opens the app.
static char *notePost(JNIEnv *env, jobject ctx, jstring channel, jstring channelName, jint importance,
		jstring tag, jstring title, jstring body, jlong when) {
	jobject nm = noteObj(env, ctx, "getSystemService", "(Ljava/lang/String;)Ljava/lang/Object;", (*env)->NewStringUTF(env, "notification"));
	jobject ch = noteNew(env, "android/app/NotificationChannel", "(Ljava/lang/String;Ljava/lang/CharSequence;I)V", channel, channelName, importance);
	noteVoid(env, nm, "createNotificationChannel", "(Landroid/app/NotificationChannel;)V", ch);
	jobject b = noteNew(env, "android/app/Notification$Builder", "(Landroid/content/Context;Ljava/lang/String;)V", ctx, channel);
	char *err = noteFailed(env);
	if (err != NULL) return err;
	// The status bar draws a small icon by its alpha alone: Android's own chat bubble,
	// where the app's full-color icon would be a blank square.
	jclass r = (*env)->FindClass(env, "android/R$drawable");
	jint icon = (*env)->GetStaticIntField(env, r, (*env)->GetStaticFieldID(env, r, "sym_action_chat", "I"));
	noteObj(env, b, "setSmallIcon", "(I)" BUILDER, icon);
	noteObj(env, b, "setContentTitle", "(Ljava/lang/CharSequence;)" BUILDER, title);
	noteObj(env, b, "setContentText", "(Ljava/lang/CharSequence;)" BUILDER, body);
	jobject style = noteNew(env, "android/app/Notification$BigTextStyle", "()V");
	noteObj(env, style, "bigText", "(Ljava/lang/CharSequence;)Landroid/app/Notification$BigTextStyle;", body);
	noteObj(env, b, "setStyle", "(Landroid/app/Notification$Style;)" BUILDER, style);
	noteObj(env, b, "setWhen", "(J)" BUILDER, when);
	noteObj(env, b, "setShowWhen", "(Z)" BUILDER, JNI_TRUE);
	noteObj(env, b, "setAutoCancel", "(Z)" BUILDER, JNI_TRUE);
	jobject pm = noteObj(env, ctx, "getPackageManager", "()Landroid/content/pm/PackageManager;");
	jobject pkg = noteObj(env, ctx, "getPackageName", "()Ljava/lang/String;");
	jobject open = noteObj(env, pm, "getLaunchIntentForPackage", "(Ljava/lang/String;)Landroid/content/Intent;", pkg);
	if ((err = noteFailed(env)) != NULL) return err;
	if (open != NULL) {
		jclass pic = (*env)->FindClass(env, "android/app/PendingIntent");
		jmethodID get = (*env)->GetStaticMethodID(env, pic, "getActivity", "(Landroid/content/Context;ILandroid/content/Intent;I)Landroid/app/PendingIntent;");
		jobject tap = (*env)->CallStaticObjectMethod(env, pic, get, ctx, 0, open, 0x04000000); // FLAG_IMMUTABLE
		noteObj(env, b, "setContentIntent", "(Landroid/app/PendingIntent;)" BUILDER, tap);
	}
	jobject n = noteObj(env, b, "build", "()Landroid/app/Notification;");
	noteVoid(env, nm, "notify", "(Ljava/lang/String;ILandroid/app/Notification;)V", tag, 0, n);
	return noteFailed(env);
}

// noteSettings opens, from ctx, the application's context, Android's settings for the
// app's notifications (Settings.ACTION_APP_NOTIFICATION_SETTINGS).
static char *noteSettings(JNIEnv *env, jobject ctx) {
	jobject intent = noteNew(env, "android/content/Intent", "(Ljava/lang/String;)V",
		(*env)->NewStringUTF(env, "android.settings.APP_NOTIFICATION_SETTINGS"));
	jobject pkg = noteObj(env, ctx, "getPackageName", "()Ljava/lang/String;");
	noteObj(env, intent, "putExtra", "(Ljava/lang/String;Ljava/lang/String;)Landroid/content/Intent;",
		(*env)->NewStringUTF(env, "android.provider.extra.APP_PACKAGE"), pkg);
	noteObj(env, intent, "addFlags", "(I)Landroid/content/Intent;", 0x10000000); // FLAG_ACTIVITY_NEW_TASK: ctx is no Activity
	noteVoid(env, ctx, "startActivity", "(Landroid/content/Intent;)V", intent);
	return noteFailed(env);
}

// noteAsk asks, on Android 13 and later, for the permission to post notifications, over
// view's activity, unless the app has it.
static char *noteAsk(JNIEnv *env, jobject view) {
	jclass v = (*env)->FindClass(env, "android/os/Build$VERSION");
	if ((*env)->GetStaticIntField(env, v, (*env)->GetStaticFieldID(env, v, "SDK_INT", "I")) < 33) return noteFailed(env);
	jobject act = noteObj(env, view, "getContext", "()Landroid/content/Context;");
	jstring perm = (*env)->NewStringUTF(env, "android.permission.POST_NOTIFICATIONS");
	jmethodID check = noteMethod(env, act, "checkSelfPermission", "(Ljava/lang/String;)I");
	char *err = noteFailed(env);
	if (err != NULL || check == NULL) return err;
	if ((*env)->CallIntMethod(env, act, check, perm) == 0) return noteFailed(env); // PERMISSION_GRANTED
	jobjectArray perms = (*env)->NewObjectArray(env, 1, (*env)->FindClass(env, "java/lang/String"), perm);
	noteVoid(env, act, "requestPermissions", "([Ljava/lang/String;I)V", perms, 1);
	return noteFailed(env);
}
*/
import "C"

import (
	"cmp"
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"

	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// phoneView is the view Android handed over last, which the permission to post
// notifications is asked over; 0 while there is none.
var phoneView atomic.Uintptr

// keepView keeps the view e hands over, if it is one.
func keepView(e event.Event) {
	if v, ok := e.(app.AndroidViewEvent); ok {
		phoneView.Store(v.View)
	}
}

// askedToNotify is whether this run asked for the permission to post notifications.
var askedToNotify atomic.Bool

// background holds the app's process running while its window is not in front; stop is
// nil while nothing does.
var background struct {
	mu   sync.Mutex
	stop func()
}

// runInBackground keeps the app running, and so posting notifications, once its window
// is left or closed, or no longer does: Android otherwise freezes it within moments.
// Android shows a notice of its own while it does, and lets it start only from the front.
// shortcut: nothing starts the app again after a reboot, or once Android ends it for
// memory; a UnifiedPush wake does in design-android.md step 7.
func runInBackground(on bool) {
	background.mu.Lock()
	defer background.mu.Unlock()
	if on == (background.stop != nil) {
		return
	}
	if !on {
		background.stop()
		background.stop = nil
		return
	}
	stop, err := app.StartForeground(app.ForegroundOptions{Title: "kith", Text: "Connected for notifications"})
	if err != nil {
		log.Printf("running in the background: %v", err)
		return
	}
	background.stop = stop
}

// askAtStart asks for the permission to post notifications once a run, and keeps the app
// running in the background, with notifications.enabled on. The profile opening, a view
// arriving and the window coming to the front all call it, as any may come first.
func (u *ui) askAtStart() {
	u.mu.Lock()
	on := u.device.Notifications.Enabled
	u.mu.Unlock()
	if on {
		runInBackground(true)
	}
	if on && phoneView.Load() != 0 && !askedToNotify.Swap(true) {
		u.askToNotify()
	}
}

// askToNotify asks Android for the permission to post notifications, over the view it
// handed over last; Android shows nothing once it is granted, or refused twice.
func (u *ui) askToNotify() {
	askedToNotify.Store(true)
	u.w.Run(func() { // over the activity, on its thread, where the view is not let go of meanwhile
		view := phoneView.Load()
		if view == 0 {
			return
		}
		err := jvm(func(env *C.JNIEnv) *C.char { return C.noteAsk(env, C.jobject(view)) })
		if err != nil {
			log.Printf("asking to post notifications: %v", err)
		}
	})
}

// notifyHere posts the profile's notifications while the app runs, as kith-notify does
// on a desktop, listening again whenever the stream ends, until ctx does. Only with
// device.toml's notifications.enabled on, as kith-notify, and the phone's own settings
// for the app allowing them. What was published while the phone had no connection comes
// once it has one again.
func (u *ui) notifyHere(ctx context.Context) {
	u.askAtStart()
	wait := time.Second
	var heard daemon.Heard
	for {
		err := u.backend.ResumeNotifications(ctx, &heard, func() { wait = time.Second }, u.post)
		if ctx.Err() != nil {
			return
		}
		log.Printf("notifications: %v; listening again in %v", err, wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, time.Minute)
	}
}

// openNotificationSettings opens Android's settings for the app's notifications: its
// channels, one per named rule, each with its own sound and vibration.
func openNotificationSettings() error {
	return jvm(func(env *C.JNIEnv) *C.char { return C.noteSettings(env, C.jobject(app.AppContext())) })
}

// post shows n in the phone's notifications, rendered by the device's templates: a
// silent one on a channel of its own, since only Android 12 can silence one alone.
func (u *ui) post(n daemon.Notice) {
	u.mu.Lock()
	notifs := u.device.Notifications
	u.mu.Unlock()
	if !notifs.Enabled {
		return // turned off in Settings since the stream opened
	}
	tpl := setup.Templates(notifs)
	channel, name, importance := "messages", "Messages", C.jint(4) // IMPORTANCE_HIGH
	if len(n.Alert.Rules) > 0 {
		// The most specific named rule's channel, whose sound Android's settings choose, as
		// [notifications.sounds] does on a desktop.
		// shortcut: a renamed or removed rule's channel stays in Android's list until the
		// app's data is cleared; delete those against config.toml's rules if they pile up.
		channel, name = "rule:"+n.Alert.Rules[0], n.Alert.Rules[0]
	}
	if n.Alert.Silent {
		channel, name, importance = "quiet", "Quiet messages", 2 // IMPORTANCE_LOW
	}
	when := n.Alert.Sent
	if when.IsZero() {
		when = time.Now()
	}
	err := jvm(func(env *C.JNIEnv) *C.char {
		return C.notePost(env, C.jobject(app.AppContext()), javaString(env, channel), javaString(env, name), importance,
			javaString(env, cmp.Or(n.Alert.Replaces, n.ID)), javaString(env, n.Alert.Render(tpl.Title)),
			javaString(env, n.Alert.Render(tpl.Body)), C.jlong(when.UnixMilli()))
	})
	if err != nil {
		log.Printf("posting a notification: %v", err)
	}
}

// javaString is s as a Java string, a local reference in env's frame.
func javaString(env *C.JNIEnv, s string) C.jstring {
	u := utf16.Encode([]rune(s))
	if len(u) == 0 {
		return C.noteString(env, nil, 0)
	}
	return C.noteString(env, (*C.jchar)(unsafe.Pointer(&u[0])), C.jsize(len(u))) // #nosec G103 -- JNI copies the UTF-16
}
