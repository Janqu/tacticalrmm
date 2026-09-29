"""Native callback -> committed SMTP claim -> captured message, no real mail."""
import hashlib
import socket
import time
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import patch

from smtp_fixture import smtp_inbox


def run(seed, go_request):
    from accounts.models import User
    from agents.models import Agent
    from alerts.models import Alert, AlertTemplate
    from autotasks.models import AutomatedTask, TaskResult
    from checks.models import Check, CheckResult
    from clients.models import Client, Site
    from core.models import CoreSettings
    from django.db import connection
    from rest_framework.authtoken.models import Token
    from scripts.models import Script

    def sql(query, *params):
        with connection.cursor() as cursor:
            cursor.execute(query, params)
            return cursor.fetchall() if cursor.description else None

    def cleanup():
        Agent.objects.all().delete()
        Script.objects.filter(name="SMTP contract script").delete()
        AlertTemplate.objects.all().delete()
        seed()

    cleanup()
    try:
        with smtp_inbox() as (port, inbox):
            CoreSettings.objects.update(smtp_host="127.0.0.1", smtp_port=port, smtp_requires_auth=False,
                                        smtp_from_email="sender@example.com", email_alert_recipients=["default@example.com"],
                                        notify_on_warning_alerts=True, notify_on_info_alerts=True)
            AlertTemplate.objects.bulk_create([AlertTemplate(id=51, name="Mail", is_active=True,
                check_email_on_resolved=True, task_email_on_resolved=True,
                email_from="template@example.com", email_recipients=["template-recipient@example.com"])])
            CoreSettings.objects.update(alert_template_id=51)
            Client.objects.bulk_create([Client(id=51, name="SMTP contract client")])
            Site.objects.bulk_create([Site(id=51, client_id=51, name="Site")])
            agent_id = "email-contract-agent-000000051"
            Agent.objects.bulk_create([Agent(id=51, agent_id=agent_id, hostname="host", site_id=51,
                                             plat="windows", alert_template_id=51, disks=[{"device":"C:","percent":95}])])
            User.objects.bulk_create([User(id=51, username="mail-agent", agent_id=51, is_active=True)])
            token = hashlib.sha1(b"email-contract-agent").hexdigest()
            Token.objects.bulk_create([Token(key=token, user_id=51)])
            headers = {"Authorization": "Token " + token}
            Script.objects.bulk_create([Script(id=51,name="SMTP contract script",shell="powershell",script_body="exit 1")])

            def queue_state(alert, recovery=False):
                return sql("SELECT state FROM qdt_email_delivery_queue WHERE alert_id=%s AND recovery=%s", alert.pk, recovery)

            def wait_state(alert, state, recovery=False):
                until = time.monotonic()+15
                while time.monotonic()<until:
                    if queue_state(alert,recovery)==[(state,)]:
                        return
                    time.sleep(.05)
                raise AssertionError((alert.pk,state,recovery,queue_state(alert,recovery)))

            def expected_message(result, recovery=False):
                target = "checks.models.get_core_settings" if isinstance(result,CheckResult) else "autotasks.models.get_core_settings"
                with patch(target) as core:
                    (result.send_resolved_email if recovery else result.send_email)()
                    args = core.return_value.send_mail.call_args.args
                    return args[0],args[1]

            def verify(alert, result, recovery=False):
                expected = expected_message(result,recovery)
                received = inbox.get(timeout=15)
                assert str(received["Subject"])==expected[0], (received["Subject"],expected)
                assert received.get_content().replace("\r\n","\n")==expected[1]+("" if expected[1].endswith("\n") else "\n"), (received.get_content(),expected)
                assert "template@example.com" in str(received["From"])
                assert "template-recipient@example.com" in str(received["To"])
                wait_state(alert,"sent",recovery)
                alert.refresh_from_db()
                assert (alert.resolved_email_sent if recovery else alert.email_sent) is not None

            count = 0
            # Real callback evaluation supplies the result consumed by the worker.
            for pk, kind, payload in [
                (51,"memory",{"percent":95}), (52,"cpuload",{"percent":95}),
                (53,"ping",{"status":"failing","output":"ping failed"}),
                (54,"winsvc",{"status":"failing","more_info":"stopped"}),
                (55,"diskspace",{"exists":True,"percent_used":95,"more_info":"low disk"}),
                (56,"script",{"retcode":1,"stdout":"script out","stderr":"script err","runtime":1.0}),
                (57,"eventlog",{"log":[{"message":"event one"},{"message":"event two"}]}),
            ]:
                Check.objects.bulk_create([Check(id=pk,agent_id=51,name=kind,check_type=kind,email_alert=True,
                    dashboard_alert=True,warning_threshold=80,error_threshold=90,alert_severity="error",fails_b4_alert=1,
                    disk="C:",script_id=51 if kind=="script" else None,fail_when="contains",number_of_events_b4_alert=1,
                    event_id=42,log_name="Application",event_source="test",event_message="event")])
                body={"id":pk,"agent_id":agent_id,**payload}
                response=go_request("PATCH","/api/v3/checkrunner/",body,headers=headers)
                assert response[0]==200,(kind,response)
                alert=Alert.objects.get(assigned_check_id=pk,resolved=False)
                result=CheckResult.objects.get(agent_id=51,assigned_check_id=pk)
                verify(alert,result)
                # A repeat failure is not another delivery without an interval.
                assert go_request("PATCH","/api/v3/checkrunner/",body,headers=headers)[0]==200
                assert queue_state(alert)==[("sent",)]
                count+=1

            # Periodic callbacks can requeue a previously successful failure.
            AlertTemplate.objects.filter(pk=51).update(check_periodic_alert_days=1)
            alert=Alert.objects.get(assigned_check_id=51,resolved=False)
            sql("UPDATE alerts_alert SET email_sent=now()-interval '2 days' WHERE id=%s",alert.pk)
            assert go_request("PATCH","/api/v3/checkrunner/",{"id":51,"agent_id":agent_id,"percent":95},headers=headers)[0]==200
            verify(alert,CheckResult.objects.get(agent_id=51,assigned_check_id=51));count+=1

            # Recovery is sent once and has a separate success timestamp.
            assert go_request("PATCH","/api/v3/checkrunner/",{"id":53,"agent_id":agent_id,"status":"passing","output":"ok"},headers=headers)[0]==200
            alert=Alert.objects.get(assigned_check_id=53)
            verify(alert,CheckResult.objects.get(agent_id=51,assigned_check_id=53),True);count+=1

            # Task callback uses the same queue and template override rules.
            AutomatedTask.objects.bulk_create([AutomatedTask(id=51,agent_id=51,name="Backup",enabled=True,email_alert=True,dashboard_alert=True,alert_severity="error")])
            path=f"/api/v3/51/{agent_id}/taskrunner/"
            body={"retcode":1,"stdout":"out","stderr":"err","execution_time":1.0}
            response=go_request("PATCH",path,body,headers=headers)
            assert response[0]==200,response
            alert=Alert.objects.get(assigned_task_id=51,resolved=False)
            verify(alert,TaskResult.objects.get(agent_id=51,task_id=51));count+=1
            response=go_request("PATCH",path,{**body,"retcode":0},headers=headers)
            assert response[0]==200,response
            verify(alert,TaskResult.objects.get(agent_id=51,task_id=51),True);count+=1

            # An expired pending claim is cancelled without SMTP or a sent stamp.
            alert=Alert.objects.get(assigned_check_id=54)
            sql("UPDATE alerts_alert SET email_sent=NULL WHERE id=%s",alert.pk)
            sql("UPDATE qdt_email_delivery_queue SET state='pending',expires_at=now()-interval '1 second' WHERE alert_id=%s",alert.pk)
            wait_state(alert,"cancelled")
            alert.refresh_from_db();assert alert.email_sent is None

            # Concurrent callbacks coalesce into one delivery.
            concurrent_alert=Alert.objects.get(assigned_check_id=52)
            sql("UPDATE alerts_alert SET email_sent=now()-interval '2 days' WHERE id=%s",concurrent_alert.pk)
            def repeat(_):
                return go_request("PATCH","/api/v3/checkrunner/",{"id":52,"agent_id":agent_id,"percent":95},headers=headers)
            with ThreadPoolExecutor(max_workers=8) as pool:
                responses=list(pool.map(repeat,range(8)))
            assert all(response[0]==200 for response in responses),responses
            verify(concurrent_alert,CheckResult.objects.get(agent_id=51,assigned_check_id=52))

            # A connection failure is not marked delivered, nor automatically
            # retried by the next callback, even after SMTP becomes available.
            with socket.socket() as refused:
                refused.bind(("127.0.0.1",0))  # reserved port, deliberately not listening
                CoreSettings.objects.update(smtp_port=refused.getsockname()[1])
                failure={"id":54,"agent_id":agent_id,"status":"failing","more_info":"stopped"}
                assert go_request("PATCH","/api/v3/checkrunner/",failure,headers=headers)[0]==200
                wait_state(alert,"failed")
            CoreSettings.objects.update(smtp_port=port)
            assert go_request("PATCH","/api/v3/checkrunner/",failure,headers=headers)[0]==200
            assert queue_state(alert)==[("failed",)]
            alert.refresh_from_db();assert alert.email_sent is None
            # An abandoned committed claim also survives further callbacks.
            sql("UPDATE qdt_email_delivery_queue SET state='sending' WHERE alert_id=%s",alert.pk)
            assert go_request("PATCH","/api/v3/checkrunner/",failure,headers=headers)[0]==200
            assert queue_state(alert)==[("sending",)]

            # Queue persistence failure rolls the alert and result back together.
            Check.objects.bulk_create([Check(id=61,agent_id=51,name="rollback",check_type="memory",email_alert=True,
                                             warning_threshold=80,error_threshold=90,fails_b4_alert=1)])
            sql("CREATE FUNCTION reject_email_enqueue() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected queue failure'; END $$")
            sql("CREATE TRIGGER reject_email_enqueue BEFORE INSERT ON qdt_email_delivery_queue FOR EACH ROW EXECUTE FUNCTION reject_email_enqueue()")
            assert go_request("PATCH","/api/v3/checkrunner/",{"id":61,"agent_id":agent_id,"percent":95},headers=headers)[0]==500
            assert not Alert.objects.filter(assigned_check_id=61).exists()
            assert not CheckResult.objects.filter(assigned_check_id=61).exists()
            sql("DROP TRIGGER reject_email_enqueue ON qdt_email_delivery_queue")
            sql("DROP FUNCTION reject_email_enqueue()")
            assert inbox.empty(),"unexpected extra delivery"
            print(f"Alert SMTP contracts: {count+1} Django message comparisons; concurrency, interval, recovery, expiry, no-retry and rollback checks passed")
    finally:
        cleanup()
