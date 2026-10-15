"""Forget-mode script publication: committed state, callbacks, and no retries."""
import copy
import hashlib
import json
import threading
from datetime import datetime, timezone
from unittest.mock import AsyncMock, patch

from nats_fixture import responder


def run(seed, go_request, snapshot):
    import psycopg
    from psycopg import sql
    from accounts.models import Role, User
    from agents.models import Agent, AgentHistory
    from clients.models import Client, Site
    from django.conf import settings
    from django.core.cache import cache
    from django.db import connection
    from logs.models import AuditLog
    from rest_framework.authtoken.models import Token
    from rest_framework.test import APIClient
    from scripts.models import Script

    subject, other = "async-script-agent-000031", "async-script-agent-000032"
    token = hashlib.sha1(b"async-script-callback-fixture").hexdigest()
    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)
    command = {"script":31,"output":"forget","args":[],"env_vars":[],"timeout":10,"run_as_user":False}
    callback_value = {"stdout":"completed ü","stderr":"","retcode":0,"execution_time":0.125,"id":100}
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        schema = cursor.fetchone()[0]
    assert schema.startswith("go_contract_")
    options = connection.get_connection_params();options["connect_timeout"] = 2
    count = 0

    def setup(scope="all", shell="powershell", override=False):
        Token.objects.all().delete();Agent.objects.all().delete();Script.objects.filter(pk=31).delete();seed()
        Client.objects.bulk_create([Client(id=31,name="A"),Client(id=32,name="B")])
        Site.objects.bulk_create([Site(id=31,name="A",client_id=31),Site(id=32,name="B",client_id=32)])
        Agent.objects.bulk_create([Agent(id=31,agent_id=subject,hostname="Async ü",site_id=31),Agent(id=32,agent_id=other,hostname="Other",site_id=32)])
        Agent.objects.update(created_time=fixed,modified_time=fixed)
        Script.objects.bulk_create([Script(id=31,name="Async script",shell=shell,script_body="fixture code ü",run_as_user=override,args=["stored ignored"],env_vars=["STORED=ignored"])])
        Script.objects.filter(pk=31).update(created_time=fixed,modified_time=fixed)
        User.objects.bulk_create([User(id=31,username="async-callback",agent_id=31,date_joined=fixed)])
        User.objects.filter(pk=31).update(created_time=fixed,modified_time=fixed,date_joined=fixed)
        Token.objects.create(key=token,user_id=31)
        Token.objects.update(created=fixed)
        with connection.cursor() as cursor:cursor.execute("SELECT setval(pg_get_serial_sequence('agents_agenthistory','id'),100,false)")
        Role.objects.filter(pk=1).update(can_run_scripts=scope!="denied")
        role=Role.objects.get(pk=1);role.can_view_clients.clear();role.can_view_sites.clear()
        if scope=="client":role.can_view_clients.add(31)
        if scope=="site":role.can_view_sites.add(32)
        User.objects.filter(pk=6).update(role_id=1)
        cache.clear()

    def state(auth=True):
        histories=list(AgentHistory.objects.order_by("id").values())
        for row in histories:
            assert abs((row["time"]-datetime.now(timezone.utc)).total_seconds())<15
            row["time"]="<now>"
        return {"base":{key:value for key,value in snapshot().items() if auth or key!="tokens"},"history":histories}

    def compare(data=None, *, user=1, scope="all", target=subject, shell="powershell", override=False, callback=False, subscribe=True):
        nonlocal count
        data=copy.deepcopy(command if data is None else data)
        setup(scope,shell,override)
        calls=[];received=threading.Event()
        def receive(payload, go=False):
            assert payload=={"func":"runscript","timeout":int(data["timeout"])+3,"script_args":data["args"] or [],"payload":{"code":"fixture code ü","shell":shell},"run_as_user":override or data["run_as_user"],"env_vars":data["env_vars"] or [],"nushell_enable_config":settings.NUSHELL_ENABLE_CONFIG,"deno_default_permissions":settings.DENO_DEFAULT_PERMISSIONS,"id":100},payload
            with psycopg.connect(**options) as conn:
                with conn.cursor() as cursor:
                    cursor.execute(sql.SQL("SELECT agent_id,type,script_id,script_results FROM {}.agents_agenthistory WHERE id=100").format(sql.Identifier(schema)))
                    assert cursor.fetchone()==(31 if target==subject else 32,"script_run",31,None),"history not committed before publication"
                    cursor.execute(sql.SQL("SELECT count(*) FROM {}.logs_auditlog WHERE action='execute_script'").format(sql.Identifier(schema)))
                    assert cursor.fetchone()[0]==1,"audit not committed before publication"
                    if callback and not go:
                        cursor.execute(sql.SQL("UPDATE {}.agents_agenthistory SET script_results=%s::jsonb WHERE id=100").format(sql.Identifier(schema)),[json.dumps(callback_value)])
            if callback and go:
                callback_path=f"/api/v3/100/{target}/histresult/"
                for _ in range(2):
                    result=go_request("PATCH",callback_path,{"script_results":callback_value},headers={"Authorization":"Token "+token})
                    assert result==(200,"ok"),result
            received.set()
            return None # A plain publication has no reply subject or required ack payload.
        async def reference(*args,**kwargs):
            assert kwargs=={"wait":False},kwargs
            payload=copy.deepcopy(args[0]);calls.append(payload)
            receive(payload)
        client=APIClient();client.credentials(HTTP_AUTHORIZATION="Token "+hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        path=f"/agents/{target}/runscript/"
        with patch.object(Agent,"nats_cmd",new=AsyncMock(side_effect=reference)),patch("celery.app.task.Task.apply_async") as jobs:
            response=client.post(path,data,format="json")
        jobs.assert_not_called()
        expected=response.status_code,json.loads(response.content) if response.content else None
        expected_state=state()
        setup(scope,shell,override);received.clear()
        if subscribe:
            with responder(target,[lambda payload:receive(payload,go=True)]) as peer:
                actual=go_request("POST",path,data,user_id=user)
                # Broker flush may complete before the subscriber handles PUB;
                # keep it alive until callbacks finish, then compare DB state.
                if calls:assert received.wait(5),"subscriber/callback did not finish"
            assert peer.messages==calls,("unexpected publication/retry",peer.messages,calls)
        else:
            actual=go_request("POST",path,data,user_id=user)
        assert actual==expected,(data,user,scope,target,expected,actual)
        assert state()==expected_state,("async state mismatch",expected_state,state())
        if calls:
            assert AgentHistory.objects.count()==1 and AuditLog.objects.filter(action="execute_script").count()==1
            assert AgentHistory.objects.get(pk=100).script_results==(callback_value if callback else None)
        count+=1

    try:
        for user,scope in ((1,"all"),(2,"all"),(2,"client"),(2,"site"),(2,"denied"),(3,"all"),(4,"all"),(5,"client"),(6,"all")):
            for target in (subject,other,"async-script-missing-9999"):compare(user=user,scope=scope,target=target)
        for shell in ("powershell","cmd","bash","python","nu","deno"):
            compare({**command,"args":["--literal","ü"],"env_vars":["A=B","UNICODE=ü"]},shell=shell)
        for changes in ({"timeout":1},{"timeout":180},{"timeout":"10"},{"run_as_user":True},{"args":None,"env_vars":None}):compare({**command,**changes})
        compare(override=True)
        compare(callback=True)
        compare(subscribe=False) # HTTP success does not imply any agent received or completed the work.
        compare({**command,"script":999})
        for changes,status in [({"output":mode},501) for mode in ("email","unknown-mode")]+[({"run_on_server":True},501),({"timeout":0},400),({"timeout":181},400),({"run_as_user":"false"},400)]:
            setup();before=state(auth=False)
            with responder(subject,[None]) as peer:
                result=go_request("POST",f"/agents/{subject}/runscript/",{**command,**changes})
            assert result[0]==status and not peer.messages,(changes,result)
            assert state(auth=False)==before
            count+=1
        # Invalid literal subject is definitely unsent, but audit/history remain
        # committed to record the attempted execution. Never forge completion.
        setup();bad_subject="async-script-invalid..agent-31"
        Agent.objects.filter(pk=31).update(agent_id=bad_subject)
        from urllib.parse import quote
        result=go_request("POST",f"/agents/{quote(bad_subject,safe='')}/runscript/",command)
        assert result==(503,"Unable to publish the script execution request."),result
        assert AgentHistory.objects.count()==1 and AgentHistory.objects.get(pk=100).script_results is None
        assert AuditLog.objects.filter(action="execute_script").count()==1
        count+=1
        print(f"Asynchronous script execution contracts: {count} comparisons passed")
        return count
    finally:
        Token.objects.all().delete();Agent.objects.all().delete();Script.objects.filter(pk=31).delete();seed()


def run_email(seed, go_request, snapshot):
    """output="email": Django's Celery task vs. callback-completed SMTP queue.

    Requires QDT_EMAIL_DELIVERIES_ENABLED (--script-email-only). Both sides send
    to the same loopback SMTP capture; message, history and audit must match.
    """
    import queue as queues
    import time
    import psycopg
    from psycopg import sql
    from accounts.models import User
    from agents.models import Agent, AgentHistory
    from agents.tasks import run_script_email_results_task
    from clients.models import Client, Site
    from core.models import CoreSettings
    from django.db import connection
    from logs.models import DebugLog
    from rest_framework.authtoken.models import Token
    from rest_framework.test import APIClient
    from scripts.models import Script
    from smtp_fixture import smtp_inbox

    subject = "script-email-agent-000041"
    token = hashlib.sha1(b"script-email-callback-fixture").hexdigest()
    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)
    command = {"script":41,"output":"email","emailMode":"default","emails":[],"args":["ü"],"env_vars":["A=B"],"timeout":10,"run_as_user":False}
    result = {"stdout":"mail out ü","stderr":"warn","retcode":3,"execution_time":0.12345,"id":100}
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()");schema = cursor.fetchone()[0]
    assert schema.startswith("go_contract_")
    options = connection.get_connection_params();options["connect_timeout"] = 2
    count = 0

    def clear_rows():
        with connection.cursor() as cursor:cursor.execute("TRUNCATE qdt_script_email_delivery")

    def setup(port):
        Token.objects.all().delete();Agent.objects.all().delete();Script.objects.filter(pk=41).delete();seed()
        Client.objects.bulk_create([Client(id=41,name="Mail client ü")])
        Site.objects.bulk_create([Site(id=41,name="Mail site",client_id=41)])
        Agent.objects.bulk_create([Agent(id=41,agent_id=subject,hostname="Mail host",site_id=41)])
        Agent.objects.update(created_time=fixed,modified_time=fixed)
        Script.objects.bulk_create([Script(id=41,name="Mail script",shell="powershell",script_body="mail code")])
        Script.objects.filter(pk=41).update(created_time=fixed,modified_time=fixed)
        User.objects.bulk_create([User(id=41,username="script-email-agent",agent_id=41,date_joined=fixed)])
        User.objects.filter(pk=41).update(created_time=fixed,modified_time=fixed,date_joined=fixed)
        Token.objects.create(key=token,user_id=41);Token.objects.update(created=fixed)
        CoreSettings.objects.update(smtp_host="127.0.0.1",smtp_port=port,smtp_requires_auth=False,smtp_from_email="rmm@example.test",
                                    smtp_from_name="Ignored by script email",email_alert_recipients=["ops@example.test"],agent_debug_level="info")
        DebugLog.objects.all().delete()
        clear_rows()
        with connection.cursor() as cursor:cursor.execute("SELECT setval(pg_get_serial_sequence('agents_agenthistory','id'),100,false)")

    def state():
        histories = list(AgentHistory.objects.order_by("id").values())
        for row in histories:row["time"] = "<now>"
        logs = list(DebugLog.objects.order_by("id").values("agent_id","log_level","log_type","message"))
        return {"base":{k:v for k,v in snapshot().items() if k!="tokens"},"history":histories,"logs":logs}

    def row():
        with connection.cursor() as cursor:
            cursor.execute("SELECT state FROM qdt_script_email_delivery WHERE history_id=100")
            found = cursor.fetchone()
            return found and found[0]

    def mail(message):
        if message is None:return None
        return {"subject":message["Subject"],"from":[a.addr_spec for a in message["From"].addresses],
                "to":[a.addr_spec for a in message["To"].addresses],"body":message.get_content().replace("\r\n","\n").rstrip("\n")}

    def take(inbox, wait):
        try:return inbox.get(timeout=wait)
        except queues.Empty:return None

    def compare(data, *, reply=True):
        nonlocal count
        with smtp_inbox() as (port, inbox):
            setup(port)
            published = []
            async def reference(self, payload, timeout=30, wait=True):
                published.append((copy.deepcopy(payload), timeout, wait))
                if not reply:return "timeout"
                return copy.deepcopy(result)
            client = APIClient();client.credentials(HTTP_AUTHORIZATION="Token "+hashlib.sha256(b"contract-user-1").hexdigest())
            with patch.object(Agent,"nats_cmd",new=reference),patch.object(run_script_email_results_task,"delay",side_effect=lambda **k:run_script_email_results_task(**k)):
                response = client.post(f"/agents/{subject}/runscript/",data,format="json")
            if reply:AgentHistory.objects.filter(pk=100).update(script_results=result)  # the agent's history callback
            expected = response.status_code,json.loads(response.content) if response.content else None
            expected_state, expected_mail = state(), mail(take(inbox, 2))
            setup(port)
            done = threading.Event()
            def receive(payload):
                with psycopg.connect(**options) as conn,conn.cursor() as cursor:
                    cursor.execute(sql.SQL("SELECT state FROM {}.qdt_script_email_delivery WHERE history_id=100").format(sql.Identifier(schema)))
                    assert cursor.fetchone()==("awaiting_result",),"history, audit and email row must commit before publication"
                if reply:
                    for _ in range(2):  # duplicate callback must not duplicate the email
                        assert go_request("PATCH",f"/api/v3/100/{subject}/histresult/",{"script_results":result},headers={"Authorization":"Token "+token})==(200,"ok")
                done.set()
            with responder(subject,[receive]) as peer:
                actual = go_request("POST",f"/agents/{subject}/runscript/",data)
                assert done.wait(5),"publication not received"
            if not reply:
                with connection.cursor() as cursor:cursor.execute("UPDATE qdt_script_email_delivery SET expires_at=now()-interval '1 second' WHERE history_id=100")
                deadline = time.monotonic()+15
                while row()!="timed_out" and time.monotonic()<deadline:time.sleep(0.1)
            actual_state = state()  # before the SMTP waits: audit timestamps must stay recent
            actual_mail = mail(take(inbox, 15)) if reply else None
            assert actual==expected,(data,expected,actual)
            assert [(m,data["timeout"]+3,True) for m in peer.messages]==published,("payload mismatch",published,peer.messages)
            assert actual_mail==expected_mail,(expected_mail,actual_mail)
            assert take(inbox, 6) is None,"duplicate email"
            assert actual_state==expected_state,("email state mismatch",expected_state,actual_state)
            assert row()==("sent" if reply else "timed_out"),row()
        count+=1

    try:
        compare(command)
        compare({**command,"emailMode":"custom","emails":["a@example.test","b@example.test"]})
        compare(command,reply=False)  # Django logs the timeout and sends nothing
        for changes in ({"emailMode":None},{"emailMode":"custom","emails":[]},{"emailMode":"custom","emails":["not an address"]}):
            with smtp_inbox() as (port, inbox):
                setup(port);before=state()
                with responder(subject,[None]) as peer:
                    actual = go_request("POST",f"/agents/{subject}/runscript/",{**command,**changes})
                assert actual[0]==400 and not peer.messages and state()==before and row() is None,(changes,actual)
            count+=1
        with smtp_inbox() as (port, inbox):  # definitely unsent: closed, never emailed
            setup(port);bad = "script-email-agent..invalid"
            Agent.objects.filter(pk=41).update(agent_id=bad)
            from urllib.parse import quote
            assert go_request("POST",f"/agents/{quote(bad,safe='')}/runscript/",command)==(503,"Unable to publish the script execution request.")
            assert row()=="cancelled" and take(inbox, 6) is None
            count+=1
        print(f"Script email contracts: {count} comparisons passed")
        return count
    finally:
        clear_rows()
        Token.objects.all().delete();Agent.objects.all().delete();Script.objects.filter(pk=41).delete();seed()
