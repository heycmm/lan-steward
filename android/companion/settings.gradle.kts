pluginManagement {
    repositories {
        val offline = System.getenv("MCP_MAVEN_DIRS")
        if (!offline.isNullOrBlank()) offline.split(java.io.File.pathSeparator).forEach { maven { url = uri(it) } }
        else { google(); mavenCentral(); gradlePluginPortal() }
    }
}
dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        val offline = System.getenv("MCP_MAVEN_DIRS")
        if (!offline.isNullOrBlank()) offline.split(java.io.File.pathSeparator).forEach { maven { url = uri(it) } }
        else { google(); mavenCentral() }
    }
}
rootProject.name = "LanStewardAndroid"
include(":app")
