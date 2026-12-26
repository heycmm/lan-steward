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
            "/api/quotas":plan, "/api/catalog":CATALOG,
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
            card.get_by_role("button",name="客厅平板 · 更多操作 1/2").click()
            assert page.get_by_role("dialog").get_by_text("提前休息").count()==0
            page.get_by_role("dialog").get_by_role("button",name="关闭").click()
            assert_layout(page)
            assert not mutations
            print("observe: PASS")
            verify_readings(context.new_page(),origin)
            context.close()
        browser.close()
    server.shutdown()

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
    expect(page.get_by_role("button",name="手动加时")).to_be_disabled()
    expect(page.locator(".rw-balance")).to_have_count(0)
    expect(page.locator(".rw-goal")).to_have_count(0)
    assert not mutations, mutations
    print("missing, stale, conflict, measured zero and chart drill-down: PASS")

def verify_reward_search(page,origin):
    plan=copy.deepcopy(PLAN)
    plan["time_plans"]=True
    item=plan["policies"][2]
    item["state"]["day"]=time.strftime("%Y-%m-%d",time.gmtime(NOW+8*3600))
    apps=[f"受管应用-{i}" for i in range(606)]+["腾讯视频","Bilibili"]
    item["time_plan"]=dict(apps=apps,version="b"*64,cap_seconds=3600,bonus_seconds=0,
        daily_seconds=10800,session_seconds=2100,restricted=False,boundary=0)
    mutations=[]
    mock(page,mutations,plan)
    page.goto(origin+"/#rewards?client=192.0.2.2&policy=native-0")
    page.get_by_role("button",name="设置计划").click()
    dialog=page.get_by_role("dialog")
    dialog.get_by_role("button",name="自动奖励 · 0").click()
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
    assert dialog.get_by_role("button",name="查看状态与时间线").is_visible(), "release must not activate a menu row"
    dialog.get_by_role("button",name="查看状态与时间线").click()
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
    page.locator('[data-policy="scope-1"]').get_by_role("link",name="管理此配额").click()
    page.locator('[data-policy="scope-1"]').wait_for()
    expect(page.locator(".compact-policy")).to_have_count(1)
    assert "scope-1" in page.url
    page.goto(origin+"/#quotas?client=192.0.2.2&policy=scope-0")
    page.get_by_role("alert").filter(has_text="该配额已不存在或与设备不匹配").wait_for()
    expect(page.locator(".compact-policy")).to_have_count(0)

    page.goto(origin+"/#overview")
    page.locator('[data-policy="scope-0"]').wait_for()
    page.get_by_role("combobox",name="查看设备").select_option(IPS[1])
    page.locator('[data-policy="native-0"]').wait_for()
    expect(page.locator(".compact-policy")).to_have_count(1)
    page.goto(origin+"/#devices")
    page.get_by_role("link",name="学习手机").wait_for()
    expect(page.locator(".device-info")).to_have_count(0)
    capture("devices")
    page.get_by_role("button",name="客厅平板 · 设备详情").click()
    expect(page.locator(".device-info")).to_contain_text(DEVICES[0]["mac"])
    page.get_by_role("button",name="学习手机 · 设备详情").click()
    expect(page.locator(".device-info")).to_have_count(1)
    expect(page.locator(".device-info")).to_contain_text(DEVICES[1]["mac"])
    assert_layout(page)
    capture("device-open")
    page.get_by_role("link",name="学习手机").click()
    assert "client=192.0.2.2" in page.url
    page.goto(origin+"/#android")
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
