plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "io.lanmic.app"
    compileSdk = 35

    defaultConfig {
        applicationId = "io.lanmic.app"
        minSdk = 26
        targetSdk = 35
        versionCode = 2
        versionName = "1.1"
    }

    // 公开的共享构建签名，不用于鉴别 APK 发布者。不得复用于其他应用。
    val shared = signingConfigs.create("shared") {
        storeFile = rootProject.file("signing/shared.p12")
        storeType = "PKCS12"
        storePassword = "android"
        keyAlias = "lanmic"
        keyPassword = "android"
    }
    buildTypes {
        getByName("release") { signingConfig = shared }
        getByName("debug") {
            signingConfig = shared
            applicationIdSuffix = ".debug"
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
        viewBinding = true
    }
}

dependencies {
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("com.google.android.material:material:1.12.0")
    implementation("androidx.recyclerview:recyclerview:1.4.0")
    implementation("androidx.constraintlayout:constraintlayout:2.2.0")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
}
