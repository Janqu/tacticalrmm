"""
Sends FCM push notifications to registered mobile-app devices (see
PushToken in agents/models.py and the /agents/push-token/ endpoint the
Flutter app registers itself against on login).

Safe to import and call before the Firebase project is actually set up:
every entry point here degrades to a logged no-op rather than raising,
same defensive posture as the client-side PushService in the Flutter
app, so this doesn't block a deploy that hasn't done the Firebase
console setup yet.
"""

import logging

from django.conf import settings

logger = logging.getLogger(__name__)

_app = None
_init_attempted = False


def _get_app():
    global _app, _init_attempted
    if _init_attempted:
        return _app
    _init_attempted = True

    cred_file = getattr(settings, "FIREBASE_CREDENTIALS_FILE", None)
    if not cred_file or not cred_file.exists():
        logger.info(
            "push: FIREBASE_CREDENTIALS_FILE not set/found — push "
            "notifications disabled (Firebase console setup not done yet)"
        )
        return None

    import firebase_admin
    from firebase_admin import credentials

    _app = firebase_admin.initialize_app(credentials.Certificate(str(cred_file)))
    return _app


def send_push_to_all(*, title: str, body: str) -> None:
    """
    Notifies every device currently registered by any mobile-app user.
    There's no per-user alert-visibility filtering here (unlike the web
    UI's site/client scoping) — this is meant for a small ops team where
    "new alert fired" is useful to everyone with the app installed, not
    a multi-tenant broadcast concern.
    """
    app = _get_app()
    if app is None:
        return

    from .models import PushToken

    tokens = list(PushToken.objects.values_list("token", flat=True))
    if not tokens:
        return

    from firebase_admin import messaging

    message = messaging.MulticastMessage(
        notification=messaging.Notification(title=title, body=body),
        tokens=tokens,
    )
    try:
        response = messaging.send_each_for_multicast(message, app=app)
    except Exception:
        logger.exception("push: send_each_for_multicast failed")
        return

    if response.failure_count:
        # Prune tokens FCM says are dead (uninstalled app, revoked, etc.)
        # rather than retrying them forever.
        dead = [
            tokens[i]
            for i, r in enumerate(response.responses)
            if not r.success
            and r.exception is not None
            and getattr(r.exception, "code", None)
            in ("NOT_FOUND", "UNREGISTERED")
        ]
        if dead:
            PushToken.objects.filter(token__in=dead).delete()
            logger.info("push: pruned %d dead token(s)", len(dead))
