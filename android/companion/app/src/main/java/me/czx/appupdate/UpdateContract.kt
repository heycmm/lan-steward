package me.czx.appupdate

import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.io.InterruptedIOException
import java.net.URI
import java.nio.ByteBuffer
import java.nio.charset.CodingErrorAction
import java.security.MessageDigest
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
import javax.net.ssl.HttpsURLConnection

class UpdateRejected(message:String):IOException(message)
data class UpdateIdentity(val packageName:String,val versionCode:Long,val versionName:String,val signerSha256:String)
data class UpdateRelease(
    val packageName:String,val channel:String,val versionCode:Long,val versionName:String,
    val apkSize:Long,val apkSha256:String,val signerSha256:String,val releaseNotes:String
)
sealed class UpdateCheck {
    data class Available(val release:UpdateRelease):UpdateCheck()
    object UpToDate:UpdateCheck()
}

class UpdateCancel {
    private val stopped=AtomicBoolean()
    private val link=AtomicReference<HttpsURLConnection?>()
    fun check(){if(stopped.get()||Thread.currentThread().isInterrupted)throw InterruptedIOException("已取消更新")}
    internal fun attach(con:HttpsURLConnection) {
        link.set(con)
        try{check()}catch(e:InterruptedIOException){link.compareAndSet(con,null);con.disconnect();throw e}
    }
    internal fun detach(con: HttpsURLConnection){link.compareAndSet(con,null)}
    fun cancel(disconnect:(()->Unit)->Unit) {
        stopped.set(true)
        link.getAndSet(null)?.let{con->disconnect{runCatching{con.disconnect()}}}
    }
}

class UpdateClient(
    base:String,
    private val packageName:String,
    private val channel:String,
    private val connect:(URI)->HttpsURLConnection={it.toURL().openConnection() as HttpsURLConnection}
){
    companion object {
        private const val ManifestLimit=32*1024L
        const val ApkLimit=128L*1024*1024
        private val Package=Regex("[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z][A-Za-z0-9_]*){1,12}")
        private val Channel=Regex("[a-z][a-z0-9-]{0,30}")
        private val Digest=Regex("[0-9a-f]{64}")
        fun sha256(bytes:ByteArray)=digestHex(MessageDigest.getInstance("SHA-256").digest(bytes))
        fun digestHex(bytes:ByteArray):String{
            val h="0123456789abcdef"
            return buildString(bytes.size*2){for(b in bytes){val n=b.toInt() and 255;append(h[n shr 4]);append(h[n and 15])}}
        }
        fun verifyArchive(release:UpdateRelease,installed:UpdateIdentity,archive:UpdateIdentity){
            if(release.packageName!=installed.packageName||archive.packageName!=installed.packageName)
                throw UpdateRejected("安装包与本应用不符")
            if(archive.versionCode!=release.versionCode||archive.versionCode<=installed.versionCode||archive.versionName!=release.versionName)
                throw UpdateRejected("安装包版本与发布记录不符")
            if(!Digest.matches(installed.signerSha256)||release.signerSha256!=installed.signerSha256||archive.signerSha256!=installed.signerSha256)
                throw UpdateRejected("安装包签名与已安装版本不符")
        }
    }
    private val root=URI(base.removeSuffix("/"))
    init{
        require(root.scheme=="https"&&root.host!=null&&root.rawUserInfo==null&&root.rawQuery==null&&root.rawFragment==null&&
                root.port in -1..65535&&root.port!=0&&root.rawPath.matches(Regex("(/[A-Za-z0-9_.-]+)*"))&&
                root.rawPath.split('/').none{it=="."||it==".."}){"更新服务地址无效"}
        require(Package.matches(packageName)&&Channel.matches(channel))
    }
    private val prefix=root.toASCIIString()+"/v1/"+packageName+"/"+channel+"/"

    private fun open(name:String,cancel:UpdateCancel,accept:String):HttpsURLConnection {
        cancel.check()
        val uri=URI(prefix+name)
        if(uri.scheme!=root.scheme||uri.rawAuthority!=root.rawAuthority||uri.rawUserInfo!=null||uri.rawQuery!=null||uri.rawFragment!=null)
            throw UpdateRejected("更新地址不符合发布源")
        val con=connect(uri)
        cancel.attach(con)
        try{
            con.instanceFollowRedirects=false
            con.connectTimeout=8000;con.readTimeout=15000;con.useCaches=false;con.requestMethod="GET"
            con.setRequestProperty("Accept",accept);con.setRequestProperty("Accept-Encoding","identity")
            con.setRequestProperty("Cookie","")
            val status=con.responseCode
            if(status in 300..399)throw UpdateRejected("更新服务发生跳转，已拒绝")
            if(status != 200)throw UpdateRejected("更新服务返回 HTTP "+status)
            if(!con.getHeaderField("Content-Encoding").orEmpty().matches(Regex("(?i)^(|identity)$")))
                throw UpdateRejected("更新服务返回了未允许的编码")
            return con
        }catch(e:Exception){close(con,cancel);throw e}
    }
    private fun close(con:HttpsURLConnection,cancel:UpdateCancel){cancel.detach(con);con.disconnect()}
    fun check(installed:UpdateIdentity,cancel:UpdateCancel):UpdateCheck {
        require(installed.packageName==packageName&&installed.versionCode>0&&Digest.matches(installed.signerSha256))
        val con=open("latest.json",cancel,"application/json")
        val release=try{
            if(con.contentLengthLong>ManifestLimit)throw UpdateRejected("更新清单过大")
            if(!con.contentType.orEmpty().substringBefore(';').trim().equals("application/json",true))
                throw UpdateRejected("更新源没有返回 JSON 清单")
            val bytes=ByteArrayOutputStream()
            con.inputStream.use{input->
                val b=ByteArray(4096)
                while(true){cancel.check();val n=input.read(b);if(n<0)break
                    if(bytes.size().toLong()+n>ManifestLimit)throw UpdateRejected("更新清单过大")
                    bytes.write(b,0,n)
                }
            }
            val value=Charsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT).decode(ByteBuffer.wrap(bytes.toByteArray())).toString()
            parse(value)
        } finally{close(con,cancel)}
        cancel.check()
        if(release.signerSha256!=installed.signerSha256)throw UpdateRejected("更新清单指向其他应用签名")
        if(release.versionCode<installed.versionCode)throw UpdateRejected("更新源试图降级，已拒绝")
        if(release.versionCode==installed.versionCode)return UpdateCheck.UpToDate
        return UpdateCheck.Available(release)
    }
    private fun parse(s:String):UpdateRelease {
        try{
            val j=ManifestValues(s).read()
            fun str(k:String)=j[k] as? String?:throw UpdateRejected("更新清单缺少 "+k)
            fun int(k:String)=j[k] as? Long?:throw UpdateRejected("更新清单整数无效")
            val pkg=str("packageName");val lane=str("channel")
            if(int("schemaVersion")!=1L||pkg!=packageName||lane!=channel)throw UpdateRejected("更新清单与本应用渠道不符")
            val version=int("versionCode")
            val name=str("versionName")
            val size=int("apkSize")
            val sha=str("apkSha256");val signer=str("signerSha256");val file=str("apkFile")
            val notes=str("releaseNotes")
            if(version<1||name.isBlank()||name.length>100||name.any{it<' '||it=='\u007f'}||
                size !in 1L..ApkLimit||!Digest.matches(signer)||!Digest.matches(sha)||file!=sha+".apk"||
                notes.length>8000||notes.any{it<' '&&it !in listOf('\n','\r','\t')})
                throw UpdateRejected("更新清单字段不合规")
            return UpdateRelease(pkg,lane,version,name,size,sha,signer,notes)
        }catch(e:UpdateRejected){throw e}catch(e:Exception){throw UpdateRejected("更新清单无法读取")}
    }
    fun download(release:UpdateRelease,privateDir:File,cancel:UpdateCancel,progress:(Long,Long)->Unit={_,_->}):File {
        require(privateDir.name=="apk-updates"&&release.packageName==packageName&&release.channel==channel&&
                Digest.matches(release.apkSha256)&&release.apkSize in 1L..ApkLimit)
        cancel.check()
        if(!privateDir.isDirectory&&!privateDir.mkdirs())throw IOException("不能建立下载缓存")
        val target=File(privateDir,release.apkSha256+".apk")
        val tmp=File.createTempFile("baseport-update-", ".part",privateDir)
        try{
            val con=open(release.apkSha256+".apk",cancel,"application/vnd.android.package-archive, application/octet-stream")
            try{
                val len=con.contentLengthLong
                val type=con.contentType.orEmpty().substringBefore(';').trim().lowercase()
                if(type !in setOf("application/vnd.android.package-archive","application/octet-stream"))
                    throw UpdateRejected("更新服务器没有返回 APK")
                if(len>=0&&len!=release.apkSize)throw UpdateRejected("安装包大小与清单不符")
                val md=MessageDigest.getInstance("SHA-256")
                var total=0L
                var report=0L
                con.inputStream.use { input->tmp.outputStream().use { out->
                    val buf=ByteArray(65536)
                    while(true){cancel.check();val n=input.read(buf);if(n<0)break;total+=n
                        if(total>release.apkSize)throw UpdateRejected("安装包大小与清单不符")
                        md.update(buf,0,n);out.write(buf,0,n)
                        if(total-report>=524288L){progress(total,release.apkSize);report=total}
                    }
                }}
                cancel.check()
                if(total!=release.apkSize)throw UpdateRejected("安装包下载不完整")
                if(digestHex(md.digest())!=release.apkSha256)throw UpdateRejected("安装包校验失败")
                progress(total,release.apkSize)
                if(!tmp.renameTo(target))throw IOException("写入安装包缓存失败")
                return target
            }finally{close(con,cancel)}
        }finally{tmp.delete()}
    }
}

/** Schema v1 contains only a flat object of strings and nonnegative JSON integers. */
private class ManifestValues(private val text:String) {
    private var at=0
    private fun malformed():Nothing=throw UpdateRejected("更新清单 JSON 格式错误")
    private fun ws(){while(at<text.length && text[at] in listOf(' ',9.toChar(),10.toChar(),13.toChar()))at++}
    private fun accept(c:Char):Boolean {
        ws()
        if(at>=text.length||text[at]!=c)return false
        at++
        return true
    }
    private fun quote():String {
        if(!accept('"'))malformed()
        val out=StringBuilder()
        while(at<text.length){
            val ch=text[at++]
            when {
                ch=='"'->return out.toString()
                ch.code<32->malformed()
                ch.code!=92->out.append(ch)
                at==text.length->malformed()
                else->{
                    val escape=text[at++]
                    when(escape){
                        '"','/',92.toChar()->out.append(escape)
                        'b'->out.append(8.toChar())
                        'f'->out.append(12.toChar())
                        'n'->out.append(10.toChar())
                        'r'->out.append(13.toChar())
                        't'->out.append(9.toChar())
                        'u'->{
                            if(at+4>text.length)malformed()
                            var decoded=0
                            repeat(4){
                                val h=text[at++]
                                val n=when(h){in '0'..'9'->h-'0';in 'a'..'f'->10+(h-'a');in 'A'..'F'->10+(h-'A');else->malformed()}
                                decoded=16*decoded+n
                            }
                            out.append(decoded.toChar())
                        }
                        else->malformed()
                    }
                }
            }
        }
        malformed()
    }
    fun read():Map<String,Any> {
        if(!accept('{'))malformed()
        val result=mutableMapOf<String,Any>()
        if(!accept('}')){
            do{
                val key=quote()
                if(result.containsKey(key)||result.size>=16||!accept(':'))malformed()
                ws()
                val begin=at
                val value:Any=if(at<text.length&&text[at]=='"')quote() else {
                    while(at<text.length&&text[at] in '0'..'9')at++
                    if(at==begin||at-begin>19||(at-begin>1&&text[begin]=='0'))malformed()
                    text.substring(begin,at).toLongOrNull()?:malformed()
                }
                result[key]=value
            }while(accept(','))
            if(!accept('}'))malformed()
        }
        ws()
        if(at!=text.length)malformed()
        return result
    }
}
