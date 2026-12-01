plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

// Release signing comes from the environment (CI secrets); without it the release APK stays unsigned.
val keystorePath: String? = System.getenv("PTUNNEL_KEYSTORE")

// -Pptunnel.fdroid=true (F-Droid's build, see ../FDROID.md): no in-app updater (F-Droid forbids self-updating apps) and no
// REQUEST_INSTALL_PACKAGES permission.
val fdroid = providers.gradleProperty("ptunnel.fdroid").orNull == "true"

android {
    namespace = "org.ptunnel.android"
    compileSdk = 35

    defaultConfig {
        applicationId = "org.ptunnel.android"
        minSdk = 24
        targetSdk = 35
        // bump both for every release; the tag ptunnel-X.Y.Z must match versionName (checked by the release
        // workflow). A pre-release tag (ptunnel-X.Y.Z-test2) only changes the displayed name.
        versionCode = 8
        versionName = System.getenv("PTUNNEL_VERSION_NAME") ?: "0.6.0"
        buildConfigField("boolean", "FDROID", fdroid.toString())
        // The manifest's install permission. The F-Droid build puts a permission there that AndroidX Core adds to every app
        // anyway (the same element then merges into one), so the merged manifest has no REQUEST_INSTALL_PACKAGES.
        manifestPlaceholders["installPermission"] =
            if (fdroid) "org.ptunnel.android.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION" else "android.permission.REQUEST_INSTALL_PACKAGES"
        manifestPlaceholders["updaterEnabled"] = (!fdroid).toString()
    }

    signingConfigs {
        if (keystorePath != null && file(keystorePath).exists()) {
            create("release") {
                storeFile = file(keystorePath)
                storePassword = System.getenv("PTUNNEL_KEYSTORE_PASSWORD")
                keyAlias = System.getenv("PTUNNEL_KEY_ALIAS")
                keyPassword = System.getenv("PTUNNEL_KEY_PASSWORD")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfigs.findByName("release")?.let { signingConfig = it }
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
    splits {
        abi {
            isEnable = true
            reset()
            include("arm64-v8a", "armeabi-v7a", "x86_64")
            isUniversalApk = true
        }
    }
    dependenciesInfo {
        // no signing-block metadata blob: F-Droid and reproducible builds reject it
        includeInApk = false
        includeInBundle = false
    }
}

dependencies {
    // the hstun Go core, built by `gomobile bind` (see android/README.md); not committed
    implementation(files("libs/hstun-core.aar"))
    // the screens, the profile model and the store logic, shared with the desktop app
    implementation(project(":shared"))

    implementation(platform("androidx.compose:compose-bom:2024.12.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material:material-icons-core")
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.lifecycle:lifecycle-runtime-ktx:2.8.7")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")
    implementation("com.google.zxing:core:3.5.3")
    debugImplementation("androidx.compose.ui:ui-tooling")
}
