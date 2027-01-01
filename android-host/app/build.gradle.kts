plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

val releaseKeystorePath = System.getenv("ANDROID_KEYSTORE_PATH")?.trim().orEmpty()
val releaseKeystoreFile = releaseKeystorePath.takeIf { it.isNotEmpty() }?.let { raw ->
    val direct = file(raw)
    if (direct.isFile) direct else rootProject.file(raw)
}
val releaseStorePassword = (System.getenv("ANDROID_STORE_PASSWORD") ?: System.getenv("NSGO_KEYSTORE_PASSWORD"))?.trim().orEmpty()
val releaseKeyAlias = (System.getenv("ANDROID_KEY_ALIAS") ?: System.getenv("NSGO_KEY_ALIAS"))?.trim().orEmpty()
val releaseKeyPassword = (System.getenv("ANDROID_KEY_PASSWORD") ?: System.getenv("NSGO_KEY_PASSWORD") ?: releaseStorePassword).trim()
val requireReleaseSigning = System.getenv("AMADEUS_REQUIRE_RELEASE_SIGNING") == "1"
val hasReleaseSigning = releaseKeystoreFile?.isFile == true &&
    releaseStorePassword.isNotEmpty() &&
    releaseKeyAlias.isNotEmpty() &&
    releaseKeyPassword.isNotEmpty()

if (requireReleaseSigning && !hasReleaseSigning) {
    throw GradleException(
        "AMADEUS_REQUIRE_RELEASE_SIGNING=1 requires valid ANDROID_KEYSTORE_PATH, ANDROID_STORE_PASSWORD, ANDROID_KEY_ALIAS, and ANDROID_KEY_PASSWORD"
    )
}

android {
    namespace = "dev.amadeus.host"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.amadeus.system"
        minSdk = 28
        targetSdk = 35
        versionCode = 205
        versionName = "2.0.0-alpha-6"

        ndk {
            abiFilters += listOf("arm64-v8a")
        }
    }

    signingConfigs {
        if (hasReleaseSigning) {
            create("release") {
                storeFile = releaseKeystoreFile
                storePassword = releaseStorePassword
                keyAlias = releaseKeyAlias
                keyPassword = releaseKeyPassword
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            if (hasReleaseSigning) {
                signingConfig = signingConfigs.getByName("release")
            }
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    // Required by NSGo embedded AAR so libnsgo.so stays extracted for dlopen.
    packaging {
        jniLibs {
            useLegacyPackaging = true
        }
    }
}

dependencies {
    implementation(files("libs/Amadeus.aar"))
    implementation("com.google.code.gson:gson:2.10.1")
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.appcompat:appcompat:1.7.0")
    testImplementation("junit:junit:4.13.2")
}

// Package only wire contracts. Fixtures remain JVM test inputs.
val bridgeContracts = tasks.register<Sync>("bridgeContracts") {
    from(rootProject.file("../contracts")) {
        include("bridge.ops.v2.json", "bridge.envelope.v2.schema.json")
    }
    into(layout.buildDirectory.dir("generated/bridgeContracts"))
}
android.sourceSets["main"].assets.srcDir(layout.buildDirectory.dir("generated/bridgeContracts"))
tasks.named("preBuild") { dependsOn(bridgeContracts) }
