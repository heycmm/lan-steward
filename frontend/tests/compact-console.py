#!/usr/bin/env python3
"""Browser-level QA against the built real console, with synthetic same-origin APIs only.
Run: npm run build && python3 tests/compact-console.py (Playwright + Chromium installed).
No production data, authentication, or mutating API calls are used.
"""
import argparse
import copy
import functools
import http.server
import json
import os
import pathlib
import shutil
import threading
import time
from urllib.parse import parse_qs, urlparse
from playwright.sync_api import sync_playwright, expect

HERE = pathlib.Path(__file__).resolve().parents[1]
NOW = int(time.time())
APPS = [f"测试应用-{i:02d}-很长的应用名称" for i in range(60)]
APPS[9] = "YouTube"
APPS[39] = "Bilibili"
IPS = ["192.0.2.1", "192.0.2.2", "192.0.2.3"]
DEVICES = [
    dict(ip=ip, name=name, mac=f"02:00:00:00:00:{i:02x}", source="synthetic", managed=True, online=True, seen=NOW)
    for i, (ip, name) in enumerate(zip(IPS, ["客厅平板", "学习手机", "家庭电视"]))
]
def rule(ident, ip, apps, native=None, conflict=False, enabled=True):
    value = dict(
        policy=dict(id=ident, clients=[ip], apps=apps, enabled=enabled, clock="traffic",
            daily_seconds=10800, session_seconds=2100, rest_seconds=900, threshold_bps=1024),
        state=dict(day=time.strftime("%Y-%m-%d",time.gmtime(NOW+8*3600)), used=600, session_used=600, last_sample=NOW,
            last_charged=NOW, deadline=0, rest_until=0, gap=False, frozen=False, gaps=0,
            pending=False, estimated_today=17, estimated_session=17),
        activity=dict(at=NOW, bytes=1500, apps=[dict(name=apps[0], bytes=1500, source="connection")],
            history="-"*20+"0"*20+"1"*20, last_at=NOW, last_apps=apps),
        confirmed=not conflict, reason="", conflict=conflict, flows=1
    )
    if native:
        value["native"] = native
    return value

NATIVE = dict(ready=True, online=True, confirmed=True, enabled=False, status="规则已读回",
    last_sample=NOW, rule_id=12, protocols=APPS[:10], groups=["学习应用组", "尚未核对组"],
    group_details=[dict(name="学习应用组", members=APPS[10:40])])
PLAN = dict(mode="gateway", meter="packet", healthy=True, error="", last_sample=NOW,
    server_time=NOW, sample_seconds=1, clients=IPS, apps=APPS,
    policies=[rule("scope-0", IPS[0], APPS[:30]), rule("scope-1", IPS[0], APPS[30:]),
        rule("native-0", IPS[1], APPS[:40], native=NATIVE),
        rule("conflict-0", IPS[2], APPS[:50], conflict=True)])
PLAN["policies"][1]["state"].update(used=1350)
PLAN["policies"][2]["state"].update(used=3120)
CATALOG = dict(entries=[dict(name=a, category="测试") for a in APPS], ikuai=dict(groups=[]))
STATE = dict(client=IPS[0], clients=IPS, native_clients=[IPS[1]], lan_access=True,
    upstream="192.0.2.254", dns="192.0.2.253", rows=[dict(category="学习", queries=7, refused=0, until=0)],
    warning="", demo=False, preview=False, revision=1, blocked=[], mapped=len(APPS))
INVENTORY = dict(gateway="192.0.2.250", captured=NOW, devices=DEVICES)
RELEASE = dict(version="2.1.1", size=18961905, sha256="a"*64, notes=["测试用安装包元数据"])
VERSION = dict(gateway_revision="0123456789abcdef0123456789abcdef01234567",
    console_revision="abcdef0123456789abcdef0123456789abcdef01",
    gateway_status="healthy", server_time=1800000000, sample_age_seconds=1, clients=["private"])
class Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *args): pass

def mock(page, mutations, plan):
    def handler(route):
        request = route.request
        url = urlparse(request.url)
        path = url.path
        if request.method != "GET":
            mutations.append((path, request.post_data))
            route.fulfill(status=409, json=dict(error="QA 拒绝实际写入"))
            return
        data = {
            "/auth/session":dict(authenticated=True, username="QA", expires=NOW+3600, download=True),
            "/api/quotas":plan, "/api/catalog":CATALOG, "/api/version":VERSION,
            "/admin/devices":INVENTORY, "/admin/android":RELEASE,
            "/admin/logs":dict(lines=[]),
        }
        if path == "/api/state":
            value=copy.deepcopy(STATE); value["client"]=parse_qs(url.query).get("client",[IPS[0]])[0]
        elif path in data: value=data[path]
        elif path.startswith(("/api/", "/admin/", "/auth/")):
            route.fulfill(status=404, json=dict(error="QA fixture 非声明接口")); return
        else: route.continue_(); return
        route.fulfill(status=200, json=value)
    page.route("**/*", handler)

def visible_width(page):
    return page.evaluate("({body:document.documentElement.scrollWidth, viewport:innerWidth})")
def assert_layout(page):
    dims=visible_width(page)
    assert dims["body"]<=dims["viewport"]+1, dims
    assert page.locator(".compact-time strong").evaluate_all(
        "items=>items.every(e=>e.clientHeight<=parseFloat(getComputedStyle(e).lineHeight)+1 && e.scrollWidth<=e.clientWidth+1)"
    ), "A usage reading wrapped or was clipped"

def run(args):
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0),
        functools.partial(Quiet, directory=str(HERE/"dist")))
    threading.Thread(target=server.serve_forever, daemon=True).start()
    origin=f"http://127.0.0.1:{server.server_address[1]}"
    with sync_playwright() as p:
        executable=os.environ.get("CHROMIUM_PATH") or shutil.which("chromium") or shutil.which("google-chrome")
        if not executable and pathlib.Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome").is_file():
            executable="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
        assert executable, "Chromium required"
        browser=p.chromium.launch(executable_path=executable, args=["--no-sandbox","--disable-dev-shm-usage"])
        sizes=[320,360,1280]
        for width in sizes:
            context=browser.new_context(viewport=dict(width=width,height=850 if width<600 else 900),
                is_mobile=width<600,has_touch=width<600,device_scale_factor=1,reduced_motion="reduce")
            page=context.new_page()
            page.set_default_timeout(5000)
            # No system clipboard access; verify exactly what the product attempted to copy.
            page.add_init_script("""Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{window.qaCopied=text}},configurable:true});""")
            mutations=[]
            errors=[]
            page.on("pageerror",lambda error:errors.append(str(error)))
            mock(page,mutations,copy.deepcopy(PLAN))
            page.goto(origin+"/#quotas")
            card=page.locator('[data-policy="scope-0"]')
            card.wait_for()
            h=card.bounding_box()["height"]
            print(json.dumps(dict(width=width,cardHeight=round(h,1),layout=visible_width(page)),ensure_ascii=False))
            if args.screenshots:
                page.screenshot(path=str(pathlib.Path(args.screenshots)/f"quota-{width}.png"))
            if not args.baseline:
                verify_compact(page,origin,card,width,mutations,errors,args.screenshots)
                verify_reward_search(context.new_page(),origin)
                verify_penalty(context.new_page(),origin,width,args.screenshots)
                verify_balances(context.new_page(),origin,width,args.screenshots)
                verify_rule_actions(context.new_page(),origin,width,args.screenshots)
                verify_maintenance(context.new_page(),origin,width,args.screenshots)
            context.close()
        if not args.baseline:
            observe=copy.deepcopy(PLAN)
            observe["observe_only"]=True
            for item in observe["policies"]:
                item["policy"].update(daily_seconds=0,session_seconds=0,rest_seconds=0)
            context=browser.new_context(viewport=dict(width=320,height=850),is_mobile=True,has_touch=True)
            page=context.new_page(); mutations=[]
            mock(page,mutations,observe)
            page.goto(origin+"/#overview")
            card=page.locator('[data-policy="scope-0"]')
            card.wait_for()
            assert "共享观察" in card.inner_text() and "剩余" not in card.inner_text()
            assert "今日网络活跃" in card.inner_text()
            expect(page.locator("nav a")).to_have_text(["今日","设备","管理"])
            expect(page.get_by_role("button",name="新增观察")).to_be_visible()
            expect(page.get_by_role("button",name="添加限制")).to_have_count(0)
            card.get_by_role("button",name="客厅平板 · 更多操作 1/2").click()
            assert page.get_by_role("dialog").get_by_text("提前休息").count()==0
            page.get_by_role("dialog").get_by_role("button",name="关闭").click()
            assert_layout(page)
            assert not mutations
            print("observe: PASS")
            verify_readings(context.new_page(),origin)
            verify_live(context.new_page(),origin,args.screenshots)
            context.close()
        browser.close()
    server.shutdown()

def verify_maintenance(page,origin,width,screenshots):
    writes=[];errors=[]
    page.on("pageerror",lambda error:errors.append(str(error)))
    mock(page,writes,copy.deepcopy(PLAN))
    queue=dict(source="gateway",pending=[],approved=[],paused={},expires="")
    job=dict(ready=True,enabled=True,status="idle",time="07:30",running=False,lastAt="",nextAt="")
    tasks=dict(source="本地规则",revision=5,managed=True,jobs=[
        dict(job,id="subscribe"),dict(job,id="collect"),
        dict(job,id="publish",enabled=False,ready=False,reason="未配置发布签名"),
    ])
    def panel(route):
        assert route.request.method=="GET"
        route.fulfill(json=tasks if route.request.url.endswith("/updates") else queue)
    page.route("**/api/reviews",panel)
    page.route("**/api/updates",panel)
    page.goto(origin+"/#maintenance")
    load=page.get_by_role("button",name="从爱快读取")
    expect(load).to_be_visible()
    page.get_by_role("button",name="已批准 · 0").click()
    expect(page.get_by_text("尚未批准映射")).to_be_visible()
    if screenshots:page.screenshot(path=pathlib.Path(screenshots)/f"approved-{width}.png")
    expect(load).to_have_count(0)
    expect(page.get_by_role("searchbox")).to_have_count(0)
    expect(page.get_by_role("button",name="刷新审阅状态")).to_have_count(1)
    page.get_by_role("button",name="规则更新").click()
    publish=page.locator('[data-job="publish"]')
    expect(publish).to_contain_text("未配置发布签名")
    expect(publish.locator("input,button")).to_have_count(0)
    expect(page.get_by_role("button",name="立即运行")).to_have_count(2)
    assert_layout(page)
    if screenshots:
        publish.screenshot(path=pathlib.Path(screenshots)/f"publish-{width}.png")
    refresh=page.get_by_role("button",name="刷新状态")
    tasks["jobs"][0]["running"]=True
    tasks["jobs"][2]["enabled"]=True
    refresh.click()
    publish.get_by_role("switch").click()
    expect(page.locator('[data-job="subscribe"]').get_by_role("button",name="立即运行")).to_have_count(0)
    expect(page.locator('[data-job="collect"]').get_by_role("button",name="立即运行")).to_be_disabled()
    expect(publish.get_by_role("button",name="保存设置")).to_be_enabled()
    expect(publish.get_by_role("button",name="立即运行")).to_have_count(0)
    tasks["managed"]=False
    refresh.click()
    expect(page.get_by_text("当前模式仅供查看",exact=False)).to_be_visible()
    expect(page.locator(".lsm-job input,.lsm-job button")).to_have_count(0)
    expect(publish).to_contain_text("07:30")
    tasks.update(standalone=True,jobs=[])
    refresh.click()
    expect(page.get_by_text("独立网关 · 离线规则")).to_be_visible()
    expect(page.locator(".lsm-job")).to_have_count(0)
    page.goto(origin+"/#logs")
    expect(page.get_by_text("暂时没有汇总日志")).to_be_visible()
    assert_layout(page)
    assert not errors and not writes,(errors,writes)
    print(f"{width}: review, offline, read-only, disabled and editable schedules, logs PASS")

def verify_live(page,origin,screenshots):
    plan=copy.deepcopy(PLAN)
    row=plan["policies"][2]
    # Use a fixed midday so a test at Beijing midnight cannot cross quota days.
    at=1798768800
    plan.update(server_time=at,last_sample=at,policies=[row])
    row["state"].update(day="2027-01-01",last_sample=at,last_charged=at-7,used=1083,session_used=1083)
    row["native"].update(last_sample=at)
    row["projection"]={"from":at-7,"until":at+7}
    row["traffic"]=dict(end=at,samples=[
        None if i==24 else [((i+4)%12)**3*1024, (i%7)**3*600] for i in range(60)])
    mutations=[]
    mock(page,mutations,plan)
    page.goto(origin+"/#overview")
    card=page.locator('[data-policy="native-0"]')
    expect(card.locator(".compact-time strong")).to_have_text("00:18:10")
    expect(card.locator(".compact-time")).to_contain_text("全天剩余 02:41:50")
    card.locator(".compact-metrics").click()
    chart=card.get_by_role("region",name="设备流量")
    expect(chart).to_contain_text("有效 59 秒")
    slider=chart.get_by_role("slider")
    slider.focus()
    slider.press("ArrowLeft")
    expect(chart.get_by_role("button",name="回到实时")).to_be_visible()
    assert_layout(page)
    if screenshots:
        chart.screenshot(path=str(pathlib.Path(screenshots)/"traffic-small.png"))
    chart.get_by_role("button",name="回到实时").click()
    plan.update(server_time=at+5,last_sample=at+5)
    row["native"].update(last_sample=at+5)
    row["state"].update(used=1202,session_used=1202,last_charged=at+5,last_sample=at+5)
    row["traffic"].update(end=at+5)
    row["traffic"]["samples"][-1]=[65536,32768]
    del row["projection"]
    expect(card.locator(".compact-time strong")).to_have_text("00:20:02")
    expect(card.locator(".compact-time")).to_contain_text("全天剩余 02:39:58")
    expect(chart).to_contain_text("下载 64 KiB/s")
    expect(chart).to_contain_text("上传 32 KiB/s")
    row["native"].update(online=False)
    expect(chart).to_have_count(0)
    assert not mutations
    print("live: projected counters, settlement, missing seconds, traffic inspection, offline PASS")

def verify_readings(page,origin):
    plan=copy.deepcopy(PLAN)
    missing,stale,zero,_=plan["policies"]
    del missing["state"]["used"]
    stale["state"]["day"]="2000-01-01"
    zero["state"].update(used=0,session_used=0,estimated_today=0,estimated_session=0)
    plan["time_plans"]=True
    stale["time_plan"]=dict(apps=stale["policy"]["apps"],version="a"*64,cap_seconds=3600,
        bonus_seconds=600,daily_seconds=11400,session_seconds=2100,restricted=False,boundary=0)
    mutations=[]
    mock(page,mutations,plan)
    page.goto(origin+"/#overview")
    page.get_by_role("button",name="用时对比").click()
    expect(page.locator(".usage-track")).to_have_count(1)
    expect(page.locator(".usage-row").first).to_contain_text("00:00:00")
    expect(page.locator(".usage-row").filter(has_text="待核对")).to_have_count(2)
    page.locator(".usage-row").first.click()
    expect(page.locator('[data-policy="native-0"]')).to_be_visible()
    expect(page.locator(".compact-policy")).to_have_count(1)
    page.goto(origin+"/#rewards?client=192.0.2.1&policy=scope-1")
    expect(page.get_by_role("button",name="手动加时")).to_have_count(0)
    expect(page.get_by_role("alert").filter(has_text="核对日期")).to_be_visible()
    expect(page.locator(".rw-balance")).to_have_count(0)
    expect(page.locator(".rw-goal")).to_have_count(0)
    assert not mutations, mutations
    print("missing, stale, conflict, measured zero and chart drill-down: PASS")

def verify_rule_actions(page,origin,width,screenshots):
    page.set_default_timeout(4500)
    plan=copy.deepcopy(PLAN)
    first=plan["policies"][2]
    second=copy.deepcopy(first)
    second["policy"]["id"]="native-1"
    second["native"]["rule_id"]=13
    first["native"]["session"]=dict(mode="enforce")
    plan["policies"]=[first, second]
    plan.update(meter="off",time_plans=True)
    changes=[];reads=[];reject_read=False
    mock(page,changes,plan)
    def domains(route):
        assert route.request.method=="GET"
        reads.append(parse_qs(urlparse(route.request.url).query)["client"])
        if reject_read:
            route.fulfill(status=503,json={"error":"暂时不可用"})
        else:
            route.fulfill(json={"supported":True,"blocks":[]})
    page.route("**/api/domain-blocks**",domains)
    page.goto(origin+"/#devices")
    page.get_by_role("button",name="学习手机 · 设备详情").click()
    page.get_by_role("link",name="应用规则").click()
    expect(page.get_by_role("heading",name="应用规则库")).to_be_visible()
    expect(page.locator(".device-target")).to_have_count(1)
    expect(page.get_by_role("button",name="选择规则")).to_have_count(2)
    expect(page.get_by_text("域名阻断",exact=True)).to_have_count(1)
    assert reads==[]
    assert_layout(page)
    if screenshots:page.screenshot(path=pathlib.Path(screenshots)/f"library-{width}.png")
    page.get_by_text("域名阻断",exact=True).click()
    domain=page.get_by_role("textbox",name="添加域名阻断")
    expect(domain).to_be_enabled()
    assert reads==[[IPS[1]]]
    expect(page.get_by_role("button",name="刷新域名阻断")).to_have_count(0)
    domain.fill("example.org")
    with page.expect_response(lambda r: urlparse(r.url).path=="/api/domain-blocks"):
        page.get_by_role("button",name="刷新状态").click()
    expect(domain).to_be_enabled()
    expect(domain).to_have_value("example.org")
    assert reads==[[IPS[1]],[IPS[1]]]
    reject_read=True
    page.get_by_role("button",name="刷新状态").click()
    expect(page.get_by_text("无法核对域名规则",exact=False)).to_be_visible()
    expect(page.get_by_role("button",name="添加阻断")).to_be_disabled()
    reject_read=False
    page.get_by_role("button",name="刷新状态").click()
    expect(domain).to_be_enabled()
    expect(domain).to_have_value("example.org")
    expect(page.get_by_text("无法核对域名规则",exact=False)).to_have_count(0)
    assert_layout(page)
    page.goto(origin+"/#quotas?client="+IPS[1]+"&policy=native-0")
    page.get_by_role("button",name="编辑时间").click()
    dialog=page.get_by_role("dialog")
    expect(dialog).to_contain_text("学习手机")
    expect(dialog).to_contain_text("爱快规则 #12")
    expect(dialog.locator(".lsq-timing[open]")).to_have_count(0)
    expect(dialog.get_by_role("spinbutton")).to_have_count(3)
    assert dialog.evaluate("d=>d.scrollWidth<=d.clientWidth+1")
    assert dialog.locator(".lsq-periods label").evaluate_all(
        "labels=>labels.every(l=>l.scrollWidth<=l.clientWidth+1 && l.clientHeight<=parseFloat(getComputedStyle(l).lineHeight)+1)")
    if screenshots:page.screenshot(path=pathlib.Path(screenshots)/f"edit-{width}.png")
    dialog.get_by_role("combobox",name="每日总额常用值").select_option("30")
    dialog.get_by_role("combobox",name="每段时长常用值").select_option("60")
    expect(dialog.get_by_role("spinbutton",name="每日总额")).to_have_value("30")
    expect(dialog.get_by_role("spinbutton",name="每段时长")).to_have_value("60")
    expect(dialog.get_by_role("alert")).to_contain_text("每段时长不能超过每日总额")
    dialog.get_by_role("spinbutton",name="每日总额").fill("120")
    expect(dialog.get_by_role("alert")).to_have_count(0)
    dialog.get_by_text("计时方式与阈值",exact=True).click()
    expect(dialog.get_by_role("spinbutton",name="计时阈值")).to_be_visible()
    dialog.get_by_role("button",name="取消").click()
    second["policy"]["id"]="native-0"
    page.reload()
    expect(page.get_by_role("alert")).to_contain_text("标识缺失或重复")
    expect(page.locator(".compact-policy")).to_have_count(0)
    page.goto(origin+"/#library?client="+IPS[1])
    expect(page.get_by_role("alert")).to_contain_text("编号缺失或重复")
    expect(page.get_by_role("button",name="选择规则")).to_have_count(0)
    expect(page.get_by_text("域名阻断",exact=True)).to_have_count(0)
    assert not changes,changes
    page.close()
    print(f"{width}: scoped rules, domain folding, time controls and ambiguous IDs PASS")

def verify_penalty(page, origin, width, screenshots):
    plan=copy.deepcopy(PLAN)
    plan["time_plans"]=True
    item=plan["policies"][2]
    day=item["state"]["day"]
    tomorrow=time.strftime("%Y-%m-%d",time.gmtime(NOW+32*3600))
    item.update(reason="daily",confirmed=True)
    item["native"]["enabled"]=True
    item["state"]["rewards"]=dict(penalties=[
        dict(day=day,id="penalty-today",at=NOW-10,title="未按时休息",seconds=10800),
        dict(day=tomorrow,id="penalty-next",at=NOW-5,title="晚睡",seconds=900)])
    item["time_plan"]=dict(version="c"*64,apps=APPS,cap_seconds=3600,bonus_seconds=0,
        daily_seconds=0,penalty_seconds=10800,tomorrow=tomorrow,tomorrow_daily_seconds=9900,
        session_seconds=2100,restricted=False,boundary=0)
    mutations=[]
    mock(page,mutations,plan)
    page.goto(origin+"/#overview")
    card=page.locator('[data-policy="native-0"]')
    expect(card).to_contain_text("全天剩余 00:00:00")
    card.get_by_role("link",name="今日扣时 180 分钟").click()
    expect(page.locator(".rw-balance")).to_contain_text("明日扣时 −15 分钟")
    page.get_by_role("button",name="手动加时").click()
    dialog=page.get_by_role("dialog")
    expect(dialog.get_by_role("button",name="核对设置")).to_be_enabled()
    dialog.get_by_role("button",name="取消").click()
    page.get_by_role("button",name="惩罚扣时").click()
    expect(dialog).to_contain_text("当天已无可扣分钟")
    dialog.get_by_role("button",name="明天 "+tomorrow[5:]).click()
    dialog.get_by_label("扣时原因").fill("未按时完成任务")
    amount=dialog.get_by_role("spinbutton")
    for invalid in ["0","1.5","166"]:
        amount.fill(invalid)
        expect(dialog.get_by_role("button",name="核对设置")).to_be_disabled()
    amount.fill("15")
    assert_layout(page)
    if screenshots:
        page.screenshot(path=str(pathlib.Path(screenshots)/f"penalty-{width}.png"))
    dialog.get_by_role("button",name="核对设置").click()
    expect(dialog).to_contain_text(tomorrow)
    expect(dialog).to_contain_text("02:30:00")
    dialog.get_by_role("button",name="返回修改").click()
    dialog.get_by_role("button",name="取消").click()
    page.get_by_role("button",name="记录",exact=True).click()
    expect(page.locator(".rw-entry").first).to_contain_text("明天生效")
    page.locator(".rw-entry").first.get_by_role("button",name="撤销").click()
    expect(dialog).to_contain_text(tomorrow)
    dialog.get_by_role("button",name="取消").click()
    assert_layout(page)
    assert not mutations, mutations
    print(f"{width}: zero allowance, reward, scheduled deduction amount, cancel and history PASS")

def verify_balances(page,origin,width,screenshots):
    plan=copy.deepcopy(PLAN)
    plan["time_plans"]=True
    item=plan["policies"][2]
    day=item["state"]["day"]
    tomorrow=time.strftime("%Y-%m-%d",time.gmtime(NOW+32*3600))
    grant=dict(day=day,at=NOW-5,title="已完成",seconds=600)
    item["state"].update(used=1200,rewards=dict(entries=[
        dict(grant,id="one",target="session"),dict(grant,id="two",target="both"),
        dict(grant,id="past",target="session",session_ended_at=NOW-3)]))
    item["time_plan"]=dict(version="e"*64,apps=APPS,cap_seconds=3600,bonus_seconds=1800,
        daily_seconds=10200,daily_remaining_seconds=9000,daily_bonus_seconds=600,penalty_seconds=1200,
        session_seconds=3300,session_bonus_seconds=1200,tomorrow=tomorrow,tomorrow_daily_seconds=9000,
        tomorrow_penalty_seconds=1800,restricted=False,boundary=0)
    mutations=[]
    mock(page,mutations,plan)
    page.goto(origin+"/#overview")
    card=page.locator('[data-policy="native-0"]')
    expect(card).to_contain_text("全天剩余 02:30:00")
    expect(card).to_contain_text("今日总额 02:50:00")
    card.locator(".compact-metrics").click()
    expect(card.locator('.lsq-bars')).to_contain_text('00:45:00')
    expect(card.locator('.lsq-bars')).to_contain_text('共 00:55:00')
    card.locator(".compact-earned").click()
    for tab in ["进度","记录"]:
        page.get_by_role("button",name=tab,exact=True).click()
        summary=page.locator(".rw-totals")
        for value in ["全天剩余","02:30:00","今日总额 02:50:00","全天加时 +10 分钟","今日扣时 −20 分钟",
                      "本段剩余 00:45:00","本段总额 00:55:00","本段加时 +20 分钟","明日扣时 −30 分钟","明日总额 02:30:00"]:
            expect(summary).to_contain_text(value)
        assert_layout(page)
        if screenshots:page.screenshot(path=pathlib.Path(screenshots)/f"balances-{width}-{tab}.png")
    assert not mutations,mutations
    print(f"{width}: combined, expired, session-only, today's and scheduled deductions PASS")

def verify_reward_search(page,origin):
    plan=copy.deepcopy(PLAN)
    plan["time_plans"]=True
    item=plan["policies"][2]
    item["state"].update(day=time.strftime("%Y-%m-%d",time.gmtime(NOW+8*3600)),estimated_today=0)
    item["native"]["session"]=dict(mode="enforce")
    apps=[f"受管应用-{i}" for i in range(606)]+["腾讯视频","Bilibili"]
    item["time_plan"]=dict(apps=apps,version="b"*64,cap_seconds=3600,bonus_seconds=900,
        daily_seconds=11700,session_seconds=2100,restricted=False,boundary=0)
    mutations=[]
    mock(page,mutations,plan)
    page.goto(origin+"/#overview")
    expect(page.locator("nav a")).to_have_text(["今日","设备","奖惩","管理"])
    card=page.locator('[data-policy="native-0"]')
    expect(card.get_by_role("link",name="今日加时 +15 分钟")).to_be_visible()
    reading=card.locator(".compact-metrics").bounding_box()
    status=card.locator(".compact-status").bounding_box()
    assert reading["x"]+reading["width"] <= status["x"], "Status and bonus wrapped below the usage reading"
    assert_layout(page)
    card.locator(".compact-more").click()
    expect(page.get_by_role("dialog").get_by_role("link",name="时段与奖惩")).to_have_count(0)
    page.get_by_role("dialog").get_by_role("button",name="关闭").click()
    card.get_by_role("link",name="今日加时 +15 分钟").click()
    expect(page.locator(".rw-selector")).to_contain_text("学习手机")
    expect(page.locator(".rw-selector select")).to_have_count(0)
    expect(page.get_by_role("button",name="设置计划")).to_have_count(0)
    expect(page.get_by_role("button",name="惩罚扣时")).to_have_count(0)
    for tab in ["时段","记录"]:
        page.get_by_role("button",name=tab,exact=True).click()
        expect(page.locator(".rw-balance")).to_have_count(0)
        expect(page.get_by_role("button",name="手动加时")).to_have_count(0)
        expect(page.get_by_role("button",name="设置时段")).to_have_count(int(tab=="时段"))
        assert_layout(page)
    page.get_by_role("button",name="进度",exact=True).click()
    page.get_by_role("button",name="设置自动奖励").click()
    dialog=page.get_by_role("dialog")
    dialog.get_by_role("button",name="添加奖励规则").click()
    search=dialog.get_by_role("searchbox",name="搜索视频应用")
    selection=dialog.get_by_role("combobox",name="视频应用")
    search.fill("受管应用-60")
    expect(selection.locator("option")).to_have_count(8)
    expect(selection).to_have_value("")
    search.fill("  bILi ")
    expect(dialog.get_by_role("button",name="核对设置")).to_be_disabled()
    dialog.get_by_role("button",name="Bilibili",exact=True).click()
    expect(search).to_have_value("")
    expect(selection).to_have_value("Bilibili")
    search.fill("没有这个应用")
    expect(dialog.get_by_text("没有匹配的受管应用",exact=False)).to_be_visible()
    expect(dialog.get_by_text("当前选择 · Bilibili")).to_be_visible()
    search.fill("视频")
    expect(dialog.get_by_text("当前选择 · Bilibili")).to_be_visible()
    assert_layout(page)
    dialog.get_by_role("button",name="腾讯视频",exact=True).click()
    dialog.get_by_role("button",name="核对设置").click()
    expect(dialog.get_by_text("腾讯视频",exact=False)).to_be_visible()
    assert not mutations, mutations
    print("reward search: 608 apps, exact selection, no accidental change or write PASS")

def verify_compact(page,origin,card,width,mutations,errors,screenshots):
    def capture(view):
        if screenshots:
            page.screenshot(path=str(pathlib.Path(screenshots)/f"{view}-{width}.png"))
    assert_layout(page)
    expect(page.get_by_role("navigation")).to_have_count(1)
    expect(page.locator("nav a")).to_have_text(["今日","设备","管理"])
    expect(page.locator("nav a[aria-current]")).to_have_text("今日")
    expect(page.get_by_role("heading",name="今日",exact=True)).to_have_count(1)
    expect(page.locator(".compact-policy-grid")).to_have_count(1)
    expect(page.locator('a[href^="#quotas"]')).to_have_count(0)
    assert card.bounding_box()["height"] <= (340 if width<600 else 315)
    assert "30 个应用" in card.inner_text()
    assert APPS[0] not in card.inner_text()
    assert "1/2" in card.inner_text()
    scope=card.get_by_role("button",name="共享配额 · 30 个应用")
    scope.click()
    dialog=page.get_by_role("dialog")
    assert dialog.get_by_role("list",name="应用清单").locator("li").count()==30
    dialog.get_by_role("searchbox",name="搜索应用或协议组").fill("YouTube")
    assert dialog.get_by_role("list",name="应用清单").locator("li").count()==1
    assert dialog.get_by_role("list").get_by_text("YouTube").count()==1
    dialog.get_by_role("button",name="关闭").click()
    card.get_by_role("button",name="客厅平板 · 查看计时详情").click()
    evidence=card.get_by_role("region",name="计时与策略详情")
    assert evidence.is_visible() and "最近 60 秒" not in evidence.inner_text()
    evidence.get_by_text("会话与采样",exact=True).click()
    assert "最近 60 秒" in evidence.inner_text()
    assert "192.0.2.1" in evidence.inner_text()
    card.get_by_role("button",name="收起详情").click()
    assert evidence.count()==0

    more=card.get_by_role("button",name="客厅平板 · 更多操作 1/2")
    more.focus(); more.press("Enter")
    dialog=page.get_by_role("dialog")
    assert dialog.is_visible()
    dialog.get_by_role("button",name="复制 IP 地址").click()
    assert page.evaluate("window.qaCopied")=="192.0.2.1"
    dialog.get_by_role("button",name="关闭").click()

    # Real pointer gestures: CDP touch hold on a non-control, or desktop right-click.
    evidence_anchor=card.locator(".compact-status > small").first
    evidence_anchor.scroll_into_view_if_needed()
    r=evidence_anchor.bounding_box()
    assert r
    xy=dict(x=r["x"]+r["width"]/2,y=r["y"]+r["height"]/2)
    if width<600:
        cdp=page.context.new_cdp_session(page)
        cdp.send("Input.dispatchTouchEvent",dict(type="touchStart",touchPoints=[xy]))
        page.wait_for_timeout(700)
        cdp.send("Input.dispatchTouchEvent",dict(type="touchEnd",touchPoints=[]))
    else:
        page.mouse.click(xy["x"],xy["y"],button="right")
    dialog=page.get_by_role("dialog")
    dialog.wait_for(state="visible")
    page.wait_for_timeout(180)
    assert dialog.get_by_role("button",name="复制 IP 地址").is_visible(), "release must not activate a menu row"
    expect(dialog.get_by_role("button",name="查看状态与时间线")).to_have_count(0)
    dialog.get_by_role("button",name="关闭").click()
    card.get_by_role("button",name="客厅平板 · 查看计时详情").click()
    evidence.get_by_text("会话与采样",exact=True).click()
    assert evidence.is_visible() and "最近 60 秒" in evidence.inner_text()
    card.get_by_role("button",name="收起详情").click()

    card.get_by_role("button",name="编辑配额").click()
    page.get_by_role("dialog").wait_for(state="visible")
    assert "客厅平板" in page.get_by_role("dialog").inner_text()
    page.get_by_role("dialog").get_by_role("button",name="关闭").click()
    more.click()
    page.get_by_role("dialog").locator('[data-action="delete"]').click()
    confirm=page.get_by_role("dialog")
    assert confirm.get_by_role("heading",name="确认删除配额？").is_visible()
    confirm.get_by_role("button",name="取消").click()
    assert not mutations, mutations

    native=page.locator('[data-policy="native-0"]')
    native.get_by_role("button",name="共享配额 · 已核对 40 项 · 1 组待核对").click()
    dialog=page.get_by_role("dialog")
    assert "尚未核对组" in dialog.inner_text()
    dialog.get_by_role("searchbox").fill("学习应用组")
    assert dialog.get_by_role("list",name="应用清单").locator("li").count()==30
    dialog.get_by_role("button",name="关闭").click()
    native.get_by_role("button",name="学习手机 · 更多操作").click()
    assert page.get_by_role("dialog").locator('[data-action="delete"]').count()==0
    page.get_by_role("dialog").get_by_role("button",name="关闭").click()
    conflict=page.locator('[data-policy="conflict-0"]')
    assert conflict.get_by_role("button",name="编辑配额").is_disabled()
    assert "地址归属冲突" in conflict.inner_text()
    assert_layout(page)

    page.goto(origin+"/#overview")
    page.locator('[data-policy="scope-1"]').wait_for()
    expect(page.locator(".compact-policy")).to_have_count(4)
    assert_layout(page)
    capture("overview")
    page.get_by_role("button",name="用时对比").click()
    expect(page.locator(".compact-policy")).to_have_count(0)
    rows=page.locator(".usage-row")
    expect(rows).to_have_count(4)
    expect(rows.nth(0)).to_contain_text("学习手机")
    expect(rows.nth(1)).to_contain_text("2/2")
    expect(rows.nth(2)).to_contain_text("1/2")
    expect(rows.nth(3)).to_contain_text("归属冲突")
    assert rows.nth(3).locator(".usage-track").count()==0
    for idx,seconds in enumerate((3120,1350,600)):
        ratio=rows.nth(idx).locator(".usage-track").evaluate("e=>e.firstChild.getBoundingClientRect().width/e.getBoundingClientRect().width")
        assert abs(ratio-seconds/3600)<0.001, ratio
    assert_layout(page)
    capture("compare")
    page.get_by_role("button",name="设备卡片").click()
    expect(page.locator(".usage-row")).to_have_count(0)
    second=page.locator('[data-policy="scope-1"]')
    second.get_by_role("button",name="编辑配额").click()
    expect(page.get_by_role("dialog")).to_contain_text("客厅平板")
    page.get_by_role("dialog").get_by_role("button",name="关闭").click()
    page.get_by_role("button",name="用时对比").click()
    page.locator(".usage-row").nth(1).click()
    page.locator('[data-policy="scope-1"]').wait_for()
    expect(page.locator(".compact-policy")).to_have_count(1)
    assert "scope-1" in page.url and "#overview?" in page.url
    page.get_by_role("link",name="清除筛选").click()
    expect(page.locator(".compact-policy")).to_have_count(4)
    page.goto(origin+"/#quotas?client=192.0.2.1&policy=scope-1")
    expect(page.locator(".compact-policy")).to_have_count(1)
    expect(second).to_be_visible()
    page.goto(origin+"/#quotas?client=192.0.2.2&policy=scope-0")
    page.get_by_role("alert").filter(has_text="该配额已不存在或与设备不匹配").wait_for()
    expect(page.locator(".compact-policy")).to_have_count(0)

    page.goto(origin+"/#overview")
    page.locator('[data-policy="scope-0"]').wait_for()
    page.get_by_role("combobox",name="查看设备").select_option(IPS[1])
    page.locator('[data-policy="native-0"]').wait_for()
    expect(page.locator(".compact-policy")).to_have_count(1)
    page.goto(origin+"/#devices")
    page.get_by_role("button",name="学习手机 · 设备详情").wait_for()
    expect(page.locator(".device-info")).to_have_count(0)
    capture("devices")
    page.get_by_role("button",name="客厅平板 · 设备详情").click()
    expect(page.locator(".device-info")).to_contain_text(DEVICES[0]["mac"])
    page.get_by_role("button",name="学习手机 · 设备详情").click()
    expect(page.locator(".device-info")).to_have_count(1)
    expect(page.locator(".device-info")).to_contain_text(DEVICES[1]["mac"])
    assert_layout(page)
    capture("device-open")
    expect(page.locator(".device-actions a")).to_have_text(["查看用时","应用规则"])
    expect(page.locator(".device-info .compact-policy")).to_have_count(0)
    page.get_by_role("link",name="查看用时").click()
    expect(page.locator(".compact-policy")).to_have_count(1)
    expect(native).to_be_visible()
    assert "client=192.0.2.2" in page.url
    page.get_by_role("link",name="管理",exact=True).click()
    expect(page.locator(".settings-list a")).to_have_count(4)
    expect(page.locator('a[href="#android"]')).to_have_count(1)
    version = page.get_by_role("region",name="运行版本")
    expect(version.locator("code")).to_have_text(["0123456789ab","abcdef012345"])
    expect(version).to_contain_text("计量正常")
    expect(version).to_contain_text("查询时距采样 1 秒")
    expect(version).to_contain_text("北京时间 16:00:00")
    assert_layout(page)
    capture("manage")
    version.get_by_role("button",name="复制版本信息").click()
    expected = f"网关版本 {VERSION['gateway_revision']}\n控制台版本 {VERSION['console_revision']}\n计量正常\n北京时间 2027-01-15 16:00:00\n查询时距采样 1 秒"
    page.wait_for_function("text => window.qaCopied === text",arg=expected)
    refresh = version.get_by_role("button", name="刷新运行版本")
    for state, label in [("unavailable","网关未连接"), ("unsupported","旧版网关")]:
        page.route("**/api/version",lambda route:route.fulfill(json=dict(VERSION,gateway_status=state)),times=1)
        refresh.click()
        expect(version).to_contain_text(label)
        expect(version.locator("code")).to_have_text(["abcdef012345"])
        expect(version).not_to_contain_text("距采样")
    page.route("**/api/version",lambda route:route.fulfill(json=dict(gateway_status="preview")),times=1)
    refresh.click()
    expect(version.locator("dd")).to_have_text(["未标记","未标记"])
    page.route("**/api/version",lambda route:route.fulfill(status=502,body="private"),times=1)
    refresh.click()
    expect(version).to_contain_text("暂时无法读取版本")
    expect(version).not_to_contain_text("private")
    expect(version.get_by_role("button",name="复制版本信息")).to_have_count(0)
    refresh.click()
    expect(version).to_contain_text("计量正常")
    print(f"{width}: gateway and console builds, copy, refresh, old gateway, unavailable, unmarked, recovery PASS")
    page.get_by_role("link",name="网络详情").click()
    expect(page.get_by_role("heading",name="转发路径")).to_be_visible()
    expect(page.locator(".compact-policy")).to_have_count(0)
    page.get_by_role("combobox",name="查看设备").select_option(IPS[1])
    expect(page.locator(".flowcard")).to_contain_text(IPS[1])
    expect(page.locator(".flowcard")).to_contain_text("实际下一跳")
    expect(page.get_by_text("原分流策略")).to_have_count(0)
    expect(page.locator(".network-meter")).to_have_count(0)
    assert_layout(page)
    page.goto(origin+"/#more")
    page.locator('.settings-list a[href="#android"]').click()
    # Web keeps its authenticated app distribution entrance.
    page.locator('a[href="/downloads/lan-steward.apk"]').wait_for(state="visible")
    assert_layout(page)
    assert not errors, errors
    assert not mutations, mutations
    print(f"{width}: scope search, touch/context/keyboard actions, copy, edit, cancel destructive, native groups, conflict, exact route, Web APK PASS")

if __name__=="__main__":
    parser=argparse.ArgumentParser()
    parser.add_argument("--baseline",action="store_true")
    parser.add_argument("--screenshots")
    run(parser.parse_args())
