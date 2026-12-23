import java.net.URI
plugins { id("com.android.application") }
val appUpdateBase = providers.gradleProperty("appUpdateBase").orNull ?: error("Set appUpdateBase in private Gradle properties.")
val appUpdateBaseUri = URI(appUpdateBase).also { u -> require(u.scheme == "https" && u.host != null && u.host.matches(Regex("[A-Za-z0-9.-]+")) && u.userInfo == null && u.query == null && u.fragment == null && (u.port == -1 || u.port in 1..65535) && u.normalize() == u && u.toASCIIString().matches(Regex("https://[A-Za-z0-9.:-]+(/[A-Za-z0-9._/-]*)?"))) { "Invalid appUpdateBase" } }
val lanConsoleOrigin = providers.gradleProperty("lanConsoleOrigin").orNull ?: error("Set lanConsoleOrigin in private Gradle properties.")
val lanConsoleOriginUri = URI(lanConsoleOrigin).also { u -> require(u.scheme == "http" && u.host != null && u.host.matches(Regex("[A-Za-z0-9.-]+")) && u.userInfo == null && u.query == null && u.fragment == null && (u.port == -1 || u.port in 1..65535) && u.normalize() == u && u.toASCIIString().matches(Regex("http://[A-Za-z0-9.:-]+(/[A-Za-z0-9._/-]*)?")) && u.path.isEmpty()) { "Invalid lanConsoleOrigin" } }
val lanConsoleCookieName = providers.gradleProperty("lanConsoleCookieName").orNull ?: error("Set lanConsoleCookieName in private Gradle properties.")
require(lanConsoleCookieName.matches(Regex("[A-Za-z0-9_-]{1,100}"))) { "Invalid cookie name" }

abstract class GenerateLanPolicy : DefaultTask() {
    @get:Input abstract val host: Property<String>
    @get:OutputDirectory abstract val output: DirectoryProperty
    @TaskAction fun generate() {
        val xml = output.get().file("xml/network_security_config.xml").asFile
        xml.parentFile.mkdirs()
        xml.writeText("""<network-security-config><base-config cleartextTrafficPermitted="false"/><domain-config cleartextTrafficPermitted="true"><domain includeSubdomains="false">""" + host.get() + """</domain></domain-config></network-security-config>""")
    }
}
android {
    buildFeatures { buildConfig = true }
    namespace = "me.czx.ikuainexus"
    compileSdk = 36
    compileOptions { sourceCompatibility=JavaVersion.VERSION_17;targetCompatibility=JavaVersion.VERSION_17 }
    defaultConfig {
        buildConfigField("String", "CONSOLE_COOKIE_NAME", "\"" + lanConsoleCookieName + "\"")
        buildConfigField("String", "CONSOLE_AUTHORITY", "\"" + lanConsoleOriginUri.rawAuthority + "\"")
        buildConfigField("String", "UPDATE_BASE", "\"" + appUpdateBaseUri.toASCIIString().trimEnd('/') + "\"")
        applicationId = "me.czx.ikuainexus"
        minSdk = 26
        targetSdk = 35
        versionCode = 7
        versionName = "1.1.4"
    }
}

dependencies { implementation("androidx.core:core:1.13.1") }

dependencies { constraints { implementation("androidx.collection:collection:1.2.0"); implementation("androidx.lifecycle:lifecycle-runtime:2.7.0"); implementation("androidx.annotation:annotation:1.8.1"); implementation("androidx.annotation:annotation-jvm:1.8.1") } }
dependencies { constraints { implementation("androidx.tracing:tracing:1.2.0") } }

androidComponents.onVariants { variant ->
    val job = tasks.register<GenerateLanPolicy>("generate" + variant.name.replaceFirstChar { it.uppercase() } + "LanPolicy") {
        host.set(lanConsoleOriginUri.host)
    }
    variant.sources.res?.addGeneratedSourceDirectory(job, GenerateLanPolicy::output)
}
