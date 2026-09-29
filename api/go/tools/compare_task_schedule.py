"""POSIX scheduled-task dispatch against Django and an isolated NATS broker."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from unittest.mock import AsyncMock, patch
from urllib.parse import urlparse
from zoneinfo import ZoneInfo

from nats_fixture import responder


def run(seed, binary, dsn, nats_url):
    from agents.models import Agent
    from automation.models import Policy
    from autotasks.models import AutomatedTask, TaskResult
    from core.models import CoreSettings
    from core.tasks import scheduled_task_runner
    from django.core.cache import cache
    from django.db import connection

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        schema=cursor.fetchone()[0]
        assert schema.startswith("go_contract_") and schema.replace("_", "").isalnum()
    subject="posix-schedule-contract-agent"
    fixed=datetime(2026,9,25,10,15,tzinfo=timezone.utc)
    count=0

    def cleanup():
        Agent.objects.all().delete()
        Policy.objects.all().delete()
        AutomatedTask.objects.all().delete()

    def setup(kind="daily",mode="normal",now=fixed):
        cleanup();seed()
        CoreSettings.objects.update(default_time_zone="Europe/Berlin")
        Policy.objects.bulk_create([Policy(id=31,name="POSIX schedule",active=True)])
        Agent.objects.bulk_create([Agent(id=31,agent_id=subject,hostname="Schedule",site_id=1,
            plat="linux",monitoring_type="server",time_zone="Europe/Berlin",policy_id=31,
            last_seen=now-timedelta(days=10),maintenance_mode=True)])
        wall=now.astimezone(ZoneInfo("Europe/Berlin")).replace(tzinfo=timezone.utc)
        AutomatedTask.objects.bulk_create([AutomatedTask(id=31,name="Scheduled",policy_id=31,
            task_type=kind,enabled=True,task_supported_platforms=["linux","darwin"],
            run_time_date=wall, daily_interval=9,weekly_interval=7,
            run_time_bit_weekdays=127,monthly_months_of_year=4095,monthly_days_of_month=4294967295,
            monthly_weeks_of_month=31)])
        TaskResult.objects.bulk_create([TaskResult(agent_id=31,task_id=31,sync_status="synced",stdout="keep",retcode=9,status="failing")])
        if mode=="disabled": AutomatedTask.objects.update(enabled=False)
        if mode=="windows": Agent.objects.update(plat="windows")
        if mode=="darwin": Agent.objects.update(plat="darwin")
        if mode=="fallback": Agent.objects.update(time_zone=None)
        if mode=="wrong-minute": AutomatedTask.objects.update(run_time_date=wall+timedelta(minutes=1))
        if mode=="spring-gap": AutomatedTask.objects.update(run_time_date=wall.replace(hour=2,minute=30))
        if mode=="wrong-date": AutomatedTask.objects.update(run_time_date=wall-timedelta(days=1))
        if mode=="weekdays-none": AutomatedTask.objects.update(run_time_bit_weekdays=0)
        if mode=="months-none": AutomatedTask.objects.update(monthly_months_of_year=0)
        if mode=="days-none": AutomatedTask.objects.update(monthly_days_of_month=0)
        if mode=="weeks-none": AutomatedTask.objects.update(monthly_weeks_of_month=0)
        if mode=="last-day": AutomatedTask.objects.update(monthly_days_of_month=0x80000000)
        if mode=="last-week": AutomatedTask.objects.update(monthly_weeks_of_month=16)
        if mode=="fourth-week": AutomatedTask.objects.update(monthly_weeks_of_month=8)
        if mode=="recent-lock": TaskResult.objects.update(locked_at=now-timedelta(seconds=54))
        if mode=="expired-lock": TaskResult.objects.update(locked_at=now-timedelta(seconds=55))
        if mode=="last-run": TaskResult.objects.update(last_run=now-timedelta(days=1))
        if mode=="running": TaskResult.objects.update(run_status="running")
        if mode=="completed": TaskResult.objects.update(run_status="completed")
        if mode=="missing-result": TaskResult.objects.all().delete()
        if mode=="excluded": Policy.objects.get(pk=31).excluded_agents.add(31)
        cache.clear()

    def state():
        return list(TaskResult.objects.order_by("task_id","agent_id").values("task_id","agent_id","sync_status","run_status","locked_at","last_run","stdout","retcode","status"))

    def command(now=fixed,dry=False):
        args=[str(binary),"--job","run-scheduled-tasks","--now",now.isoformat()]+(["--dry-run"] if dry else [])
        result=subprocess.run(args,env=os.environ|{"DATABASE_URL":dsn,"NATS_URL":nats_url,"NATS_USER":"tacticalrmm","NATS_PASSWORD":"trmm-test-only"},capture_output=True,text=True,timeout=40)
        return result.returncode,json.loads(result.stdout) if result.stdout else None,result.stderr

    cases=[(kind,"normal",fixed,True) for kind in ("daily","weekly","monthly","monthlydow","runonce","onboarding")]
    cases += [("daily",mode,fixed,due) for mode,due in [("disabled",False),("windows",False),("darwin",True),("fallback",True),
        ("wrong-minute",False),("recent-lock",False),("expired-lock",True),("last-run",True),("running",True),("completed",True),("missing-result",False)]]
    cases += [(kind,mode,fixed,False) for kind,mode in [("weekly","weekdays-none"),("monthly","months-none"),("monthly","days-none"),
        ("monthlydow","weekdays-none"),("monthlydow","months-none"),("monthlydow","weeks-none"),("runonce","wrong-date"),("runonce","last-run"),
        ("onboarding","last-run"),("onboarding","running"),("onboarding","completed"),("manual","normal"),("checkfailure","normal")]]
    cases += [(kind,mode,datetime(2026,2,28,11,15,tzinfo=timezone.utc),due) for kind,mode,due in [("monthly","last-day",True),("monthlydow","last-week",True),("monthlydow","fourth-week",False)]]
    cases += [("monthly","last-day",fixed,False),("monthlydow","last-week",fixed,False)]
    # Both actual autumn-fold instants match the same Python local schedule.
    cases += [("daily","normal",datetime(2026,10,25,hour,30,tzinfo=timezone.utc),True) for hour in (0,1)]
    cases += [("daily","spring-gap",datetime(2026,3,29,1,30,tzinfo=timezone.utc),False)]
    try:
        for kind,mode,now,due in cases:
            setup(kind,mode,now)
            with patch("django.utils.timezone.now",return_value=now),patch("core.tasks.abulk_nats_command",new_callable=AsyncMock):
                items=scheduled_task_runner()
            expected=state()
            assert len(items)==int(due),(kind,mode,items)
            setup(kind,mode,now)
            before=state()
            with responder(subject,[None]) as peer:
                code,stats,error=command(now,dry=True)
                assert code==0 and stats["eligible"]==len(items) and state()==before and not peer.messages,(kind,mode,stats,error)
                code,stats,error=command(now)
                assert code==0 and state()==expected and peer.messages==[payload for _,payload in items],(kind,mode,stats,error,expected,state(),items,peer.messages)
            count+=1

        setup(now=datetime(2026,10,25,0,30,tzinfo=timezone.utc))
        with responder(subject,[None]) as peer:
            assert command(datetime(2026,10,25,0,30,tzinfo=timezone.utc))[1]["published"]==1
            assert command(datetime(2026,10,25,1,30,tzinfo=timezone.utc))[1]["published"]==1
            assert len(peer.messages)==2
        count+=1

        setup()
        with responder(subject,[None]) as peer:
            with ThreadPoolExecutor(max_workers=2) as executor:
                results=list(executor.map(lambda _:command(),range(2)))
            assert all(result[0]==0 for result in results) and len(peer.messages)==1,(results,peer.messages)
            # Callback/reset/config edits cannot rearm an already claimed minute.
            TaskResult.objects.update(run_status="completed",locked_at=None,last_run=fixed)
            AutomatedTask.objects.update(name="Edited after publication")
            assert command()[1]["blocked"]==1 and len(peer.messages)==1
            # A new day's occurrence remains eligible for recurring tasks.
            assert command(fixed+timedelta(days=1))[1]["published"]==1 and len(peer.messages)==2
        count+=1

        for kind in ("onboarding","runonce"):
            setup(kind)
            with responder(subject,[None]) as peer:
                assert command()[1]["published"]==1
                TaskResult.objects.update(run_status=None,locked_at=None,last_run=None)
                next_day=fixed+timedelta(days=1)
                AutomatedTask.objects.update(run_time_date=next_day+timedelta(hours=2))
                assert command(next_day)[1]["blocked"]==1 and len(peer.messages)==1
            count+=1

        # Native extension: daily SNMP pollers repeat every five wall-clock
        # minutes; each publication retains its own restart-safe occurrence.
        setup()
        AutomatedTask.objects.update(task_repetition_interval="5M",task_repetition_duration="1D")
        with responder(subject,[None]) as peer:
            assert command()[1]["published"]==1
            TaskResult.objects.update(locked_at=None,run_status=None,last_run=None)
            assert command()[1]["blocked"]==1 and len(peer.messages)==1
            assert command(fixed+timedelta(minutes=1))[1]["eligible"]==0 and len(peer.messages)==1
            assert command(fixed+timedelta(minutes=5))[1]["published"]==1 and len(peer.messages)==2
            TaskResult.objects.update(locked_at=None,run_status=None,last_run=None)
            assert command(fixed+timedelta(minutes=5))[1]["blocked"]==1 and len(peer.messages)==2
        with connection.cursor() as cursor:
            cursor.execute("SELECT occurrence,state FROM qdt_scheduled_task_claim WHERE agent_id=31 AND task_id=31 ORDER BY occurrence")
            assert cursor.fetchall()==[(fixed.isoformat().replace("+00:00","Z"),"published"),((fixed+timedelta(minutes=5)).isoformat().replace("+00:00","Z"),"published")]
        count+=1

        setup(mode="excluded")
        before=state()
        with responder(subject,[None]) as peer:
            assert command()[1]["eligible"]==0 and not peer.messages and state()==before
        count+=1

        # A committed, abandoned claim remains blocked after restart and resets.
        setup()
        with connection.cursor() as cursor:
            cursor.execute("INSERT INTO qdt_scheduled_task_claim(agent_id,task_id,occurrence,claimed_at,state) VALUES(31,31,%s,%s,'claimed')",(fixed.isoformat().replace("+00:00","Z"),fixed))
        with responder(subject,[None]) as peer:
            assert command()[1]["blocked"]==1 and not peer.messages
        count+=1

        for phase in ("claim","completion"):
            setup("onboarding")
            expression="agent_id <> 31" if phase=="claim" else "state <> 'published'"
            with connection.cursor() as cursor:
                cursor.execute(f"ALTER TABLE qdt_scheduled_task_claim ADD CONSTRAINT reject_schedule_test CHECK ({expression}) NOT VALID")
            try:
                before=state()
                with responder(subject,[None]) as peer:
                    code,_,_=command()
                    assert code!=0 and len(peer.messages)==(0 if phase=="claim" else 1)
                    if phase=="claim": assert state()==before
                    else:
                        TaskResult.objects.update(run_status=None,locked_at=None)
                        assert command()[1]["blocked"]==1 and len(peer.messages)==1
            finally:
                with connection.cursor() as cursor:
                    cursor.execute("ALTER TABLE qdt_scheduled_task_claim DROP CONSTRAINT reject_schedule_test")
            count+=1
        setup()
        result=subprocess.run(["go","test","-race","./internal/httpapi","-run","^TestScheduledTaskClaims$","-count=1"],env=os.environ|{"TRMM_TASK_SCHEDULE_TEST_DSN":dsn},capture_output=True,text=True,timeout=90)
        assert result.returncode==0,(result.stdout,result.stderr)
        count+=1
        print(f"POSIX task schedule: {count} Django/NATS/claim contracts passed")
        return count
    finally:
        cleanup();seed()
