"""Set up the polling side of a site without any hand holding.

Creating the first SNMP device at a site used to mean four manual steps: upload the
probe script, create an API key, store a site-specific key, and build an
automated task on one of the site's agents. All four are mechanical, so they happen
here instead - once when the first device is added, and again whenever someone asks
to repair or refresh the setup.
"""

import logging
import asyncio
from pathlib import Path

from django.db import transaction
from django.utils import timezone as djangotime
from django.utils.crypto import get_random_string

from accounts.models import APIKey, Role, User
from agents.models import Agent
from autotasks.models import AutomatedTask
from autotasks.tasks import create_win_task_schedule
from core.models import GlobalKVStore
from scripts.models import Script
from tacticalrmm.constants import AGENT_STATUS_ONLINE, ScriptShell, TaskType

logger = logging.getLogger("trmm")

# the task runs the same file the MCP discovery and the discover endpoint ship, so
# polling and discovery can never drift apart
PROBE_SCRIPT = Path(__file__).resolve().parent / "probe" / "snmp_probe.py"

SCRIPT_NAME = "QDT SNMP Poller"
SCRIPT_CATEGORY = "QDT"
TASK_NAME = "QDT SNMP Poller"
KEY_STORE_NAME = "snmp_api_key"
API_KEY_NAME = "snmp-probe"
SERVICE_USERNAME = "snmp-probe"
SERVICE_ROLE_NAME = "snmp-probe"

POLL_MINUTES = 5
TASK_TIMEOUT = 300


class NoProbeAgentError(Exception):
    """No online agent at the site to run the poller on."""


def pick_probe_agent(site_id: int, *, ignore_configured=False):
    """An online agent at the site; a server makes the steadier probe."""
    if not ignore_configured:
        task = AutomatedTask.objects.filter(name=TASK_NAME, agent__site_id=site_id).select_related("agent").first()
        if task:
            return task.agent if task.agent.status == AGENT_STATUS_ONLINE else None
    return next(
        (
            a
            for a in Agent.objects.filter(site_id=site_id).order_by(
                # "server" sorts before "workstation"
                "monitoring_type"
            )
            if a.status == AGENT_STATUS_ONLINE
        ),
        None,
    )


def ensure_script() -> Script:
    """Create the poller script, or refresh its body when the shipped file changed.

    The description says edits are overwritten because they are: the file in the
    repo is the source of truth, and a hand-edited copy going stale on the server
    is exactly the drift this provisioning exists to avoid.
    """
    script = Script.objects.filter(name=SCRIPT_NAME, category=SCRIPT_CATEGORY).first()
    body = PROBE_SCRIPT.read_text()

    if script is None:
        return Script.objects.create(
            name=SCRIPT_NAME,
            shell=ScriptShell.PYTHON,
            category=SCRIPT_CATEGORY,
            script_body=body,
            default_timeout=TASK_TIMEOUT,
            description=(
                "Polls the site's SNMP devices and posts the readings back. "
                "Managed by the qdt_snmp provisioning - edits are overwritten."
            ),
        )

    if script.script_body != body or script.shell != ScriptShell.PYTHON:
        script.script_body = body
        script.shell = ScriptShell.PYTHON
        script.default_timeout = TASK_TIMEOUT
        script.save(
            update_fields=["script_body", "shell", "default_timeout", "modified_time"]
        )
    return script


def _service_user(site):
    """One login-blocked identity per site; no fleet-wide probe credentials."""
    name = f"{SERVICE_USERNAME}-{site.pk}"
    role, _ = Role.objects.get_or_create(
        name=name, defaults={"can_list_sites": True}
    )
    # Reserved service roles must remain minimal even after manual changes.
    for field in Role._meta.fields:
        if field.get_internal_type() == "BooleanField":
            setattr(role, field.name, field.name == "can_list_sites")
    role.save()
    role.can_view_clients.clear()
    role.can_view_sites.set([site])
    user, _ = User.objects.get_or_create(username=name)
    user.role = role
    user.is_superuser = False
    user.is_active = True
    user.block_dashboard_login = True
    user.set_unusable_password()
    user.save()
    return user


def ensure_api_key(site) -> None:
    service = _service_user(site)
    api_key, _ = APIKey.objects.get_or_create(
        name=f"{API_KEY_NAME}-{site.pk}",
        defaults={"key": get_random_string(length=32).upper(), "user": service},
    )
    if api_key.user_id != service.pk:
        raise ValueError("Reserved SNMP API key belongs to another user")
    if api_key.expiration and api_key.expiration <= djangotime.now():
        api_key.key = get_random_string(length=32).upper()
        api_key.expiration = None
        api_key.save(update_fields=["key", "expiration"])
    GlobalKVStore.objects.update_or_create(
        name=f"{KEY_STORE_NAME}_{site.pk}", defaults={"value": api_key.key}
    )


def _task_actions(script: Script, api_url: str, site) -> list:
    return [
        {
            "type": "script",
            "script": script.pk,
            "name": script.name,
            "timeout": TASK_TIMEOUT,
            "script_args": [
                "--url",
                api_url,
                "--agent-id",
                "{{agent.agent_id}}",
                "--api-key",
                f"{{{{global.{KEY_STORE_NAME}_{site.pk}}}}}",
            ],
            "env_vars": [],
        }
    ]


def ensure_task(site, script: Script, api_url: str, agent=None, task_name=TASK_NAME) -> AutomatedTask:
    """One poller task per site, repaired rather than duplicated when it exists."""
    agent = agent or pick_probe_agent(site.pk, ignore_configured=True)
    if agent is None:
        raise NoProbeAgentError(
            f"no online agent at {site.name} to run the poller on"
        )

    actions = _task_actions(script, api_url, site)
    task = AutomatedTask.objects.filter(name=task_name, agent__site=site).first()

    if task is None:
        task = AutomatedTask.objects.create(
            agent=agent,
            name=task_name,
            actions=actions,
            task_type=TaskType.DAILY,
            daily_interval=1,
            run_time_date=djangotime.now(),
            task_repetition_interval=f"{POLL_MINUTES}M",
            task_repetition_duration="1D",
        )
    else:
        changed = set()
        if task.actions != actions:
            task.actions = actions
            changed.add("actions")
        if not task.enabled:
            task.enabled = True
            changed.add("enabled")
        # a poller on an agent that went away is a poller that does not run
        if task.agent_id != agent.pk:
            old_agent = task.agent
            task_name = task.win_task_name
            def remove_old_schedule():
                from autotasks.models import TaskResult
                if not old_agent.is_posix:
                    result = asyncio.run(old_agent.nats_cmd({
                        "func": "delschedtask", "schedtaskpayload": {"name": task_name}
                    }, timeout=10))
                    if result != "ok":
                        logger.warning("Old SNMP schedule could not be removed from agent %s", old_agent.pk)
                TaskResult.objects.filter(task=task, agent=old_agent).delete()
            transaction.on_commit(remove_old_schedule, robust=True)
            task.agent = agent
            changed.add("agent")
        if changed:
            task.save(update_fields=[*changed, "modified_time"])

    transaction.on_commit(lambda: create_win_task_schedule.delay(pk=task.pk))
    return task


def probe_task_exists(site) -> bool:
    return AutomatedTask.objects.filter(name=TASK_NAME, agent__site=site).exists()


def ensure_probe_for_site(*, site, api_url: str, agent=None) -> None:
    agent = agent or pick_probe_agent(site.pk) or pick_probe_agent(site.pk, ignore_configured=True)
    if agent is None or agent.site_id != site.pk or agent.status != AGENT_STATUS_ONLINE:
        raise NoProbeAgentError(f"no online agent at {site.name} to run the poller on")
    with transaction.atomic():
        # Serialize repairs for the same site and avoid duplicate task/KV rows.
        type(site).objects.select_for_update().get(pk=site.pk)
        ensure_api_key(site)
        ensure_task(site, ensure_script(), api_url.rstrip("/"), agent=agent)


def probe_status(site, device=None) -> dict:
    assigned = device.probe_agent if device and device.probe_agent_id else None
    task_name = (f"{TASK_NAME} - Agent {assigned.pk}" if assigned and not
                 AutomatedTask.objects.filter(name=TASK_NAME, agent=assigned).exists() else TASK_NAME)
    task = (
        AutomatedTask.objects.filter(name=task_name, agent__site=site)
        .select_related("agent")
        .first()
    )
    agent = assigned or pick_probe_agent(site.pk)
    script = Script.objects.filter(name=SCRIPT_NAME, category=SCRIPT_CATEGORY).first()
    key = APIKey.objects.filter(name=f"{API_KEY_NAME}-{site.pk}", user__is_active=True).first()
    key_ready = bool(key and GlobalKVStore.objects.filter(
        name=f"{KEY_STORE_NAME}_{site.pk}", value=key.key
    ).exists() and (not key.expiration or key.expiration > djangotime.now()))
    ready = bool(script and script.script_body == PROBE_SCRIPT.read_text()
                 and key_ready and task and task.enabled
                 and (not assigned or task.agent_id == assigned.pk)
                 and task.agent.status == AGENT_STATUS_ONLINE
                 and isinstance(task.actions, list) and len(task.actions) == 1
                 and isinstance(task.actions[0], dict)
                 and isinstance(task.actions[0].get("script_args"), list)
                 and f"{{{{global.{KEY_STORE_NAME}_{site.pk}}}}}" in task.actions[0].get("script_args", []))
    return {
        "agents": [{"id": a.pk, "hostname": a.hostname, "online": a.status == AGENT_STATUS_ONLINE}
                   for a in Agent.objects.filter(site=site).order_by("hostname")],
        "agent_id": task.agent_id if task else None,
        "script": script is not None,
        "api_key": key_ready,
        "needs_repair": not ready,
        "online_agent": agent.hostname if agent else None,
        "task": (
            {"enabled": task.enabled, "agent": task.agent.hostname} if task else None
        ),
    }


def ensure_device_probe(device, api_url):
    if device.probe_agent_id is None:
        return ensure_probe_for_site(site=device.site, api_url=api_url)
    agent = device.probe_agent
    if agent.site_id != device.site_id or agent.status != AGENT_STATUS_ONLINE:
        raise NoProbeAgentError("The selected device probe must be online at the same site.")
    with transaction.atomic():
        type(device.site).objects.select_for_update().get(pk=device.site_id)
        ensure_api_key(device.site)
        task_name = (TASK_NAME if AutomatedTask.objects.filter(name=TASK_NAME, agent=agent).exists()
                     else f"{TASK_NAME} - Agent {agent.pk}")
        ensure_task(device.site, ensure_script(), api_url.rstrip("/"), agent=agent, task_name=task_name)
