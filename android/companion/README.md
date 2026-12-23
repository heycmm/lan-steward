# LAN Steward Android 1.1.5 (code 8)

本工程从实际交付 1.1.3/code 6 的 Android v113 主程序源恢复，未修改原网络控制台、计时、认证或 WebView 访问规则。连接界面「检查应用更新」以及管理台原下载确认框里的「应用内更新」进入 Android 更新页，旧的另存为动作仍可用。更新服务只走内网或 VPN，不复用控制台凭据。生产包不能用其他签名代替。

构建前在本地 Gradle 属性设置 appUpdateBase（HTTPS 更新地址）、lanConsoleOrigin（HTTP 控制台 origin，不带路径）和 lanConsoleCookieName（服务端会话 Cookie 的名称，不是值）。未配置会拒绝构建。明文例外只限指定控制台主机，更新仅走 HTTPS。运行 gradle :app:assembleRelease 获取未签名包。

ci/Jenkinsfile.verify 是已发行 APK 的只读核验模板，不编译、签名或发布。管理员在作业中指定 ANDROID_RELEASE_AUDIT_NODE、ANDROID_RELEASE_UPDATE_BASE（HTTPS）和 ANDROID_RELEASE_SIGNER_SHA256（公开证书指纹）。无需签名密钥。

历史 Android 控制台代码保留 ikuai-cli contributors 的 [MIT 版权声明](notices/ikuai-cli-LICENSE.txt)。

修正 Android 缓存根目录别名导致的「更新文件位置无效」；仍按包名、版本、签名和 SHA-256 验证安装包。
