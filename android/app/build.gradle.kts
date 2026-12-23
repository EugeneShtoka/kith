plugins {
    id("com.android.application")
}

android {
    // The AAR's manifest holds org.kith.android (gogio's -appid); a namespace names only the
    // R class, and the app's ID stays org.kith.android.
    namespace = "org.kith.shell"
    compileSdk = 36

    defaultConfig {
        applicationId = "org.kith.android"
        minSdk = 29
        targetSdk = 35
        // Above the gogio-built APK's 1, so this one installs over it.
        versionCode = 2
        versionName = "0.1"
    }

    // The key `make apk` signs with (APK_SIGNKEY), the one the gogio-built APK had, so a
    // new build updates an installed app.
    signingConfigs {
        create("kith") {
            storeFile = providers.gradleProperty("kith.signkey").map { file(it) }.orNull
            storePassword = "android"
            keyAlias = "kith"
            keyPassword = "android"
        }
    }

    buildTypes {
        release {
            signingConfig = signingConfigs.getByName("kith")
        }
    }

    // Deflate libgio.so, as gogio did: the APK is sent around to be sideloaded, and it is
    // a quarter of the size.
    packaging.jniLibs.useLegacyPackaging = true

    // The launcher icon: cmd/kith-gio/appicon.png, copied here by `make apk`.
    sourceSets.getByName("main").res.srcDir("build/icon")
}

dependencies {
    // kith.aar and the jars of the Go packages in it, which `make apk` copies beside it.
    implementation(fileTree("libs") { include("*.aar", "*.jar") })
}
