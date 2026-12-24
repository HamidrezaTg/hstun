import org.jetbrains.kotlin.gradle.dsl.JvmTarget

// The UI, the profile model and the store logic of PTunnel, shared by the Android app and the desktop (Windows) app
// through Compose Multiplatform. Android is left out with -Pptunnel.desktopOnly=true (see settings.gradle.kts).
plugins {
    id("org.jetbrains.kotlin.multiplatform")
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.compose")
}

val withAndroid = findProject(":androidApp") != null
if (withAndroid) {
    apply(plugin = "com.android.library")
}

kotlin {
    if (withAndroid) {
        androidTarget {
            compilerOptions { jvmTarget.set(JvmTarget.JVM_17) }
        }
    }
    jvm("desktop") {
        compilerOptions { jvmTarget.set(JvmTarget.JVM_17) }
    }
    sourceSets {
        commonMain.dependencies {
            implementation(compose.runtime)
            implementation(compose.foundation)
            implementation(compose.animation)
            implementation(compose.material3)
            implementation(compose.ui)
            implementation("org.jetbrains.compose.material:material-icons-core:1.7.3")
            // the setting rows' icons beyond the core set live in ui/icons (copied from material-icons-extended 1.7.3, Apache-2.0):
            // the whole extended library made the Windows installer about 100 MB bigger
            api("org.jetbrains.kotlinx:kotlinx-coroutines-core:1.9.0")
            api("org.jetbrains.kotlinx:kotlinx-serialization-json:1.7.3")
        }
        // plain-JVM code (the updater's HTTPS client) compiled into both targets
        val desktopMain by getting { kotlin.srcDir("src/jvmCommon/kotlin") }
        if (withAndroid) {
            val androidMain by getting { kotlin.srcDir("src/jvmCommon/kotlin") }
        }
        val desktopTest by getting {
            dependencies {
                implementation(kotlin("test"))
            }
        }
    }
}

if (withAndroid) {
    extensions.configure<com.android.build.gradle.LibraryExtension>("android") {
        namespace = "org.ptunnel.shared"
        compileSdk = 35
        defaultConfig { minSdk = 24 }
        compileOptions {
            sourceCompatibility = JavaVersion.VERSION_17
            targetCompatibility = JavaVersion.VERSION_17
        }
    }
}
