plugins {
    `kotlin-dsl`
}

gradlePlugin {
    plugins {
        create("rustBuild") {
            id = "rust"
            implementationClass = "RustBuild"
        }
    }
}

repositories {
    google()
    mavenCentral()
}

dependencies {
    compileOnly(gradleApi())
    implementation("com.android.tools.build:gradle:8.11.0")
}

