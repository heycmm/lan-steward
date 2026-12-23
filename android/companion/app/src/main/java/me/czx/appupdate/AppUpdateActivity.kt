package me.czx.appupdate

import android.app.Activity
import android.app.AlertDialog
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.widget.*
import java.io.File
import java.util.concurrent.Executors

/** No credentials or platform data are sent to the VPN-only update service. */
class AppUpdateActivity : Activity() {
    companion object {
        private const val BASE = me.czx.ikuainexus.BuildConfig.UPDATE_BASE
        private val timer = Executors.newSingleThreadExecutor()
        private const val CHANNEL = "stable"
        private fun client(c:Context) = UpdateClient(BASE,c.packageName,CHANNEL)
        private fun identity(c:Context):UpdateIdentity {
            val info=c.packageManager.getPackageInfo(c.packageName,0)
            return UpdateIdentity(c.packageName,VerifiedInstaller.installedVersionCode(c),info.versionName.orEmpty(),VerifiedInstaller.installedSigner(c))
        }
        @JvmStatic fun open(a:Activity) { a.startActivity(Intent(a,AppUpdateActivity::class.java)) }
        @JvmStatic fun poll(a:Activity) {
            val c=a.applicationContext
            val prefs=c.getSharedPreferences("app_updates",0)
            val now=System.currentTimeMillis()
            if(now-prefs.getLong("lastCheck",0L) in 0..21_599_999L)return
            prefs.edit().putLong("lastCheck",now).apply()
            timer.execute{
                val update=runCatching{client(c).check(identity(c),UpdateCancel())}.getOrNull()
                if(update is UpdateCheck.Available) a.runOnUiThread{
                    if(!a.isFinishing && !a.isDestroyed && a.hasWindowFocus() && prefs.getLong("seen",0)<update.release.versionCode) {
                        prefs.edit().putLong("seen",update.release.versionCode).apply()
                        AlertDialog.Builder(a).setTitle("有新版本 "+update.release.versionName).setMessage(update.release.releaseNotes)
                            .setPositiveButton("查看更新"){_,_->open(a)}.setNegativeButton("暂不",null).show()
                    }
                }
            }
        }
    }
    private val pool=Executors.newSingleThreadExecutor()
    private var release:UpdateRelease?=null
    private var candidate:VerifiedInstaller.VerifiedCandidate?=null
    private lateinit var state:TextView
    private lateinit var action:Button
    private val cancel=UpdateCancel()
    override fun onCreate(b:Bundle?) {
        super.onCreate(b)
        val col=LinearLayout(this).apply{orientation=LinearLayout.VERTICAL;val d=(20*resources.displayMetrics.density).toInt();setPadding(d,d,d,d)}
        val ret=Button(this).apply{text="返回";setOnClickListener{finish()}}
        col.addView(ret); col.addView(TextView(this).apply{text="应用更新";textSize=24f})
        state=TextView(this).apply{textSize=16f};col.addView(state)
        action=Button(this);col.addView(action);setContentView(col);check()
    }
    private fun pending(msg:String){state.text=msg;action.isEnabled=false;action.text="请稍候"}
    private fun display(msg:String,button:String,op:()->Unit){state.text=msg;action.text=button;action.isEnabled=true;action.setOnClickListener{op()}}
    private fun <T> async(op:()->T,ok:(T)->Unit){
        pool.execute {
            try{val result=op(); runOnUiThread{if(!isFinishing&&!isDestroyed)ok(result)}}
            catch(e:Exception){runOnUiThread{if(!isFinishing&&!isDestroyed)display("未完成更新。请连内网或 VPN 后重试。\n"+(e.localizedMessage?:e.javaClass.simpleName),"重试"){check()} }}
        }
    }
    private fun check(){
        release=null;candidate=null;pending("正在检查版本…")
        async({client(this).check(identity(this),cancel)}){s->
            when(s){
                is UpdateCheck.UpToDate -> display("已是最新版本","完成"){finish()}
                is UpdateCheck.Available -> {val r=s.release;release=r;display("可更新至 "+r.versionName+"\n"+r.releaseNotes,"下载更新"){download(r)}}
            }
        }
    }
    private fun download(r:UpdateRelease){
        pending("正在下载并核对安装包…")
        async({val f=client(this).download(r,File(cacheDir,"apk-updates"),cancel)
            VerifiedInstaller.prepare(this,f,r.versionCode,r.versionName,r.apkSha256,r.signerSha256)}){c->
            candidate=c;ready()
        }
    }
    private fun ready(){
        val c=candidate?:return
        if(VerifiedInstaller.hasInstallPermission(this))display("安装包已验证。系统将确认是否覆盖安装，保留现有数据。","安装更新"){
            runCatching{VerifiedInstaller.launch(this,c)}.onFailure{display("未打开系统安装器。","重试"){ready()}}
        }
        else display("请在系统设置中允许本应用安装更新，返回后点安装。","打开系统设置"){
            runCatching{VerifiedInstaller.openPermissionSettings(this)}.onFailure{display("不能打开系统设置。","返回"){finish()}}
        }
    }
    override fun onResume(){super.onResume();if(candidate!=null)ready()}
    override fun onDestroy(){cancel.cancel{fn->Thread{fn()}.start()};pool.shutdownNow();super.onDestroy()}
}
