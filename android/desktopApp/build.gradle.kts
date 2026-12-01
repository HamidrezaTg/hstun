import org.jetbrains.compose.desktop.application.dsl.TargetFormat
import org.jetbrains.kotlin.gradle.dsl.JvmTarget

// PTunnel for Windows (and Linux, for development): the shared screens on Compose for Desktop, the Go core as
// ptunnel-core.dll through JNA. The DLLs are not committed: CI (job windows) builds them into native/windows-x64
// (ptunnel-core.dll from ../../desktop/cdll, wintun.dll from wintun.net); see android/README.md.
plugins {
    id("org.jetbrains.kotlin.jvm")
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.compose")
}

val ptunnelVersion = rootProject.extra["ptunnelVersion"] as String

kotlin {
    compilerOptions { jvmTarget.set(JvmTarget.JVM_17) }
}
java {
    sourceCompatibility = JavaVersion.VERSION_17
    targetCompatibility = JavaVersion.VERSION_17
}

dependencies {
    implementation(project(":shared"))
    implementation(compose.desktop.currentOs)
    implementation(compose.material3)
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-swing:1.9.0")
    // JNA is dual licensed (LGPL-2.1-or-later or Apache-2.0); PTunnel uses it under Apache-2.0
    implementation("net.java.dev.jna:jna:5.15.0")
    implementation("net.java.dev.jna:jna-platform:5.15.0")
    // QR codes from picture files (core only: no javase helpers needed)
    implementation("com.google.zxing:core:3.5.3")
    testImplementation(kotlin("test"))
}

// The shared screens' strings are the Android app's resources; copy them in so there is one set of translations.
val androidStrings = tasks.register<Copy>("androidStrings") {
    from(rootProject.file("androidApp/src/main/res")) {
        include("values/strings.xml", "values-fa/strings.xml", "values-ar/strings.xml", "values-tr/strings.xml", "values-ru/strings.xml", "values-zh-rCN/strings.xml")
        into("strings/android")
    }
    into(layout.buildDirectory.dir("generated/strings"))
}
sourceSets.main {
    resources.srcDir(androidStrings)
}

compose.desktop {
    application {
        mainClass = "org.ptunnel.desktop.MainKt"
        jvmArgs += listOf("-Dptunnel.version=$ptunnelVersion")
        nativeDistributions {
            targetFormats(TargetFormat.Msi)
            packageName = "PTunnel"
            // MSI versions are numbers only: 0.4.0-test1 is packaged as 0.4.0
            packageVersion = ptunnelVersion.substringBefore('-')
            description = "PTunnel: the hstun client for Windows"
            vendor = "PTunnel"
            licenseFile.set(rootProject.file("../LICENSE"))
            // ptunnel-core.dll and wintun.dll; at run time in System.getProperty("compose.application.resources.dir")
            appResourcesRootDir.set(project.layout.projectDirectory.dir("native"))
            // the whole Java runtime: bigger, but nothing (XML, JNA, crypto) can be missing at run time
            includeAllModules = true
            windows {
                menuGroup = "PTunnel"
                shortcut = true
                dirChooser = true
                perUserInstall = false
                // a fixed id lets a newer MSI replace an older one
                upgradeUuid = "5b0d7f0e-8f53-4b8e-9a51-2f7c4f1e6a3d"
            }
        }
    }
}
