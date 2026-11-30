plugins {
    id("com.android.application") version "8.7.3" apply false
    id("com.android.library") version "8.7.3" apply false
    id("org.jetbrains.kotlin.android") version "2.1.0" apply false
    id("org.jetbrains.kotlin.multiplatform") version "2.1.0" apply false
    id("org.jetbrains.kotlin.jvm") version "2.1.0" apply false
    id("org.jetbrains.kotlin.plugin.compose") version "2.1.0" apply false
    id("org.jetbrains.compose") version "1.7.3" apply false
}

/** The one version of PTunnel (Android and desktop): versionName in androidApp/build.gradle.kts, or PTUNNEL_VERSION_NAME. */
val ptunnelVersion: String = System.getenv("PTUNNEL_VERSION_NAME")
    ?: Regex("""versionName = System.getenv\("PTUNNEL_VERSION_NAME"\) \?: "([0-9.]+)"""")
        .find(file("androidApp/build.gradle.kts").readText())!!.groupValues[1]
extra["ptunnelVersion"] = ptunnelVersion
