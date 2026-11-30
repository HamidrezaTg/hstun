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
rootProject.name = "PTunnel"

// -Pptunnel.desktopOnly=true (or PTUNNEL_DESKTOP_ONLY=1) leaves Android out, so the desktop app builds on a machine
// without the Android SDK (the Windows CI job, a developer's PC).
val desktopOnly = (providers.gradleProperty("ptunnel.desktopOnly").orNull ?: System.getenv("PTUNNEL_DESKTOP_ONLY")) in setOf("true", "1")
// -Pptunnel.androidOnly=true leaves the desktop app out (F-Droid's build; see FDROID.md).
val androidOnly = providers.gradleProperty("ptunnel.androidOnly").orNull == "true"
include(":shared")
if (!androidOnly) include(":desktopApp")
if (!desktopOnly) include(":androidApp")
