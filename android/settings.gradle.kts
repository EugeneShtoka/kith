// The Android app's shell (planning/design-android.md, step 2): the Gio window and kith's Go
// client, built by gogio into app/libs/kith.aar, inside what Android asks for in Java and
// XML. `make apk` builds both.
pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "kith"
include(":app")
